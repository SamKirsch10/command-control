package worker

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/executor/ssh"
	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// ansiblePlaybook finds ansible-playbook for tests: $COMMAND_CONTROL_TEST_ANSIBLE
// (a path to ansible-playbook) or PATH. Tests skip without it.
func ansiblePlaybook(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("COMMAND_CONTROL_TEST_ANSIBLE"); p != "" {
		return p
	}
	p, err := exec.LookPath("ansible-playbook")
	if err != nil {
		t.Skip("ansible-playbook not installed (set COMMAND_CONTROL_TEST_ANSIBLE to its path)")
	}
	return p
}

// ansiblePlan is plan() with nodes that the local Python can manage over
// the test SSH server (which runs commands on this machine).
func ansiblePlan(t *testing.T, s *sshtest.Server, bin string, spec jobs.Spec, nodes ...string) workerapi.Plan {
	p := plan(s, spec, nodes...)
	py := filepath.Join(filepath.Dir(bin), "python3")
	if _, err := os.Stat(py); err != nil {
		py = "auto_silent"
	}
	for i := range p.Nodes {
		p.Nodes[i].Attributes = map[string]string{"env": "prod", "ansible_python_interpreter": py}
	}
	return p
}

// project writes a playbook directory with an ansible.cfg and returns the
// playbook's path.
func project(t *testing.T, playbook string) string {
	t.Helper()
	dir := t.TempDir()
	// Pipelining sends modules over the exec channel the test server supports.
	cfg := "[defaults]\ngathering = explicit\n[connection]\npipelining = True\n"
	if err := os.WriteFile(filepath.Join(dir, "ansible.cfg"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	pb := filepath.Join(dir, "site.yml")
	if err := os.WriteFile(pb, []byte(playbook), 0o600); err != nil {
		t.Fatal(err)
	}
	return pb
}

func runAnsible(t *testing.T, bin string, p workerapi.Plan, cancel <-chan struct{}) *recorder {
	t.Helper()
	rec := newRecorder()
	r := &Runner{
		Executor: &ssh.Executor{KillGrace: time.Second}, Logger: slog.New(slog.DiscardHandler),
		Ansible: ansibleSettings{
			Ansible: config.Ansible{ContainerRuntime: "auto"}, WorkDir: t.TempDir(),
			LookPath: func(name string) (string, error) {
				if name == "ansible-playbook" {
					return bin, nil
				}
				return "", exec.ErrNotFound
			},
		},
	}
	done := make(chan struct{})
	go func() { r.Run(context.Background(), workerapi.Assignment{Plan: p, Cancel: cancel}, rec); close(done) }()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		t.Fatal("execution did not finish")
	}
	return rec
}

func TestAnsiblePlaybook(t *testing.T) {
	bin := ansiblePlaybook(t)
	s := sshtest.Start(t)
	pb := project(t, `
- hosts: web
  tasks:
    - ansible.builtin.ping:
    - ansible.builtin.debug:
        msg: "hi {{ inventory_hostname }} env={{ env }} version={{ version }} by={{ command_control.user }}"
    - ansible.builtin.fail:
        msg: n2 is broken
      when: inventory_hostname == "n2"
    - ansible.builtin.set_stats:
        data: {deployed: "{{ version }}", hosts: ["{{ inventory_hostname }}"]}
`)
	p := ansiblePlan(t, s, bin, jobs.Spec{
		Options:  []jobs.Option{{Name: "version"}},
		Targets:  jobs.Targets{Inventory: "x"},
		Strategy: jobs.Strategy{NodeFailure: jobs.NodeFailureContinue},
		Steps: []jobs.Step{
			{ID: "deploy", Ansible: &jobs.Ansible{Playbook: pb, Runtime: jobs.RuntimeHost, ExtraVars: map[string]string{"version": "${option.version}"}}},
			{ID: "after", Command: "echo after=${steps.deploy.outputs.deployed}"},
		},
	}, "n1", "n2")
	p.Options = map[string]string{"version": "1.2.3"}
	rec := runAnsible(t, bin, p, nil)
	out := rec.output("")

	if rec.status != store.ExecFailed || rec.nodes["n1"] != store.ResultSucceeded || rec.nodes["n2"] != store.ResultFailed {
		t.Fatalf("status = %s (%s), nodes = %v\n%s", rec.status, rec.msg, rec.nodes, out)
	}
	for _, want := range []string{"hi n1 env=prod version=1.2.3 by=alice", "n2 is broken", "PLAY RECAP", "after=1.2.3"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if n1 := rec.output("n1"); !strings.Contains(n1, "hi n1") || strings.Contains(n1, "n2 is broken") {
		t.Errorf("n1's output (node filter):\n%s", n1)
	}
	if r := rec.step(0, "n2"); r.Status != store.ResultFailed || r.Error != "1 task(s) failed" {
		t.Errorf("n2 step = %+v", r)
	}
	if r := rec.step(0, "n1"); r.Outputs["deployed"] != "1.2.3" {
		t.Errorf("n1 outputs = %+v", r.Outputs)
	}
	// The failed node doesn't run later steps (node_failure: continue).
	if r := rec.step(1, "n2"); r.Status != store.ResultSkipped {
		t.Errorf("n2 step 2 = %+v", r)
	}
	// Both nodes share the test server's address: one key learned.
	if len(rec.hostKeys) != 1 || rec.hostKeys[0] != s.HostKey {
		t.Errorf("host keys = %v, want [%s]", rec.hostKeys, s.HostKey)
	}
}

func TestAnsibleStrictHostKeyAndVault(t *testing.T) {
	bin := ansiblePlaybook(t)
	vault := filepath.Join(filepath.Dir(bin), "ansible-vault")
	s := sshtest.Start(t)

	pwFile := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pwFile, []byte("vault-pass"), 0o600); err != nil {
		t.Fatal(err)
	}
	enc, err := exec.Command(vault, "encrypt_string", "--vault-password-file", pwFile, "--name", "secret", "hunter2").Output()
	if err != nil {
		t.Skipf("ansible-vault: %v", err)
	}
	pb := project(t, "- hosts: all\n  vars:\n"+indent(string(enc), "    ")+"\n  tasks:\n    - ansible.builtin.assert:\n        that: secret == \"hunter2\"\n    - ansible.builtin.command: echo token={{ token }}\n      register: r\n    - ansible.builtin.debug:\n        var: r.stdout\n")

	spec := jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"},
		Options: []jobs.Option{{Name: "token", Type: jobs.OptionSecret}},
		Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: pb, VaultCredentials: []string{"vault"},
			ExtraVars: map[string]string{"token": "${option.token}"}}}},
	}
	p := ansiblePlan(t, s, bin, spec, "n1")
	p.Credentials = map[string]*workerapi.Credential{
		"vault": {Name: "vault", Type: store.CredentialAnsibleVault, Secrets: map[string]string{"vault_password": "vault-pass"}},
	}
	p.Options = map[string]string{"token": "s3cr3t-token"}
	p.Masks = []string{"vault-pass", "s3cr3t-token"}

	// Strict without a known key refuses to connect.
	p.Nodes[0].HostKeyPolicy = store.HostKeyStrict
	rec := runAnsible(t, bin, p, nil)
	if rec.status != store.ExecFailed || rec.step(0, "n1").Error != "unreachable" || len(rec.hostKeys) != 0 {
		t.Fatalf("strict, unknown key: %s %+v keys=%v\n%s", rec.status, rec.step(0, "n1"), rec.hostKeys, rec.output(""))
	}

	// With the key known it connects; the vault decrypts and secrets are masked.
	p.Nodes[0].HostKeys = []string{s.HostKey}
	rec = runAnsible(t, bin, p, nil)
	out := rec.output("")
	if rec.status != store.ExecSucceeded {
		t.Fatalf("strict, known key: %s (%s)\n%s", rec.status, rec.msg, out)
	}
	if !strings.Contains(out, "token=****") || strings.Contains(out, "s3cr3t") || strings.Contains(out, "hunter2") {
		t.Errorf("secrets not masked:\n%s", out)
	}
}

// OpenSSH rejects keys with CRLF line endings or no final newline, which
// pasting into a browser textarea produces; Go's parser accepts them.
func TestPlainKeyNormalizesLineEndings(t *testing.T) {
	s := sshtest.Start(t)
	pasted := strings.ReplaceAll(strings.TrimSpace(s.ClientKey), "\n", "\r\n")
	key, err := plainKey(&workerapi.Credential{Name: "k", Secrets: map[string]string{"private_key": pasted}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(key), "\r") || !strings.HasSuffix(string(key), "-----\n") {
		t.Fatalf("key not normalized: %q", key)
	}
	if kg, err := exec.LookPath("ssh-keygen"); err == nil {
		f := filepath.Join(t.TempDir(), "key")
		if err := os.WriteFile(f, key, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(kg, "-y", "-f", f).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen rejects the key: %s", out)
		}
	}
}

func TestHostAttributor(t *testing.T) {
	attr := newHostAttributor([]workerapi.Node{{Name: "web-01"}, {Name: "web-02"}})
	lines := []struct{ line, node string }{
		{"PLAY [web] *****", ""},
		{"", ""},
		{"TASK [ansible.builtin.debug] *****", ""},
		{"ok: [web-01] => {", "web-01"},
		{`    "msg": "hello"`, "web-01"},
		{"}", "web-01"},
		{"changed: [web-02 -> localhost]", "web-02"},
		{"[ERROR]: Task failed: Action failed: broken", ""},
		{"Origin: /srv/site.yml:7:7", ""},
		{`fatal: [web-02]: FAILED! => {"changed": false, "msg": "broken"}`, "web-02"},
		{"...ignoring", "web-02"},
		{"skipping: [other-host]", ""},
		{"included: /srv/tasks.yml for web-01, web-02", ""},
		{"", ""},
		{"PLAY RECAP *****", ""},
		{"web-01                     : ok=3    changed=0    unreachable=0    failed=0", "web-01"},
		{"web-02                     : ok=2    changed=1    unreachable=0    failed=1", "web-02"},
	}
	for _, l := range lines {
		if got := attr(l.line); got != l.node {
			t.Errorf("%q -> %q, want %q", l.line, got, l.node)
		}
	}
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func TestAnsibleCancelAndRetry(t *testing.T) {
	bin := ansiblePlaybook(t)
	s := sshtest.Start(t)

	// A marker file makes the first attempt fail and the retry succeed.
	marker := filepath.Join(t.TempDir(), "tried")
	pb := project(t, `
- hosts: all
  tasks:
    - ansible.builtin.shell: 'if [ -e `+marker+` ]; then echo second; else touch `+marker+`; exit 1; fi'
`)
	p := ansiblePlan(t, s, bin, jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"},
		Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: pb}, OnError: jobs.OnErrorRetry,
			Retry: &jobs.Retry{Attempts: 1, Delay: jobs.Duration(10 * time.Millisecond)}}},
	}, "n1")
	rec := runAnsible(t, bin, p, nil)
	if rec.status != store.ExecSucceeded || rec.step(0, "n1").Attempts != 2 {
		t.Fatalf("retry: %s %+v\n%s", rec.status, rec.step(0, "n1"), rec.output(""))
	}

	pb = project(t, "- hosts: all\n  tasks:\n    - ansible.builtin.command: sleep 60\n")
	p = ansiblePlan(t, s, bin, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: pb}}}}, "n1")
	cancel := make(chan struct{})
	time.AfterFunc(3*time.Second, func() { close(cancel) })
	start := time.Now()
	rec = runAnsible(t, bin, p, cancel)
	if rec.status != store.ExecCanceled || rec.step(0, "n1").Status != store.ResultCanceled {
		t.Fatalf("cancel: %s %+v", rec.status, rec.step(0, "n1"))
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("cancel took %s", d)
	}
}

func TestAnsibleWithoutRuntime(t *testing.T) {
	s := sshtest.Start(t)
	pb := project(t, "- hosts: all\n  tasks: []\n")
	p := plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: pb}}}}, "n1")
	rec := newRecorder()
	r := &Runner{Logger: slog.New(slog.DiscardHandler), Ansible: ansibleSettings{
		WorkDir: t.TempDir(), LookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	}}
	r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec)
	if rec.status != store.ExecFailed || !strings.Contains(rec.output(""), "can't run Ansible") {
		t.Fatalf("%s\n%s", rec.status, rec.output(""))
	}

	// playbook_roots confines playbooks.
	r.Ansible.PlaybookRoots = []string{"/srv/ansible"}
	r.Ansible.LookPath = func(string) (string, error) { return "/bin/true", nil }
	rec = newRecorder()
	r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec)
	if !strings.Contains(rec.output(""), "outside this worker's ansible.playbook_roots") {
		t.Fatalf("roots: %s", rec.output(""))
	}
}

// TestAnsibleContainerCommand checks the container invocation with a fake
// docker CLI that records its arguments.
func TestAnsibleContainerCommand(t *testing.T) {
	s := sshtest.Start(t)
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := filepath.Join(dir, "docker")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\necho DOCKER_CONFIG=$DOCKER_CONFIG >> " + argsFile + "\ncat \"$DOCKER_CONFIG/config.json\" >> " + argsFile + "\necho pulled and ran\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	pb := project(t, "- hosts: all\n  tasks: []\n")
	p := plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{Ansible: &jobs.Ansible{
		Playbook: pb, Runtime: jobs.RuntimeContainer, Image: "registry.example.com/ee:1", Pull: jobs.PullAlways,
		RegistryCredential: "reg", Tags: []string{"web", "db"}, Check: true,
	}}}}, "n1")
	p.Credentials = map[string]*workerapi.Credential{"reg": {Name: "reg", Type: store.CredentialRegistry,
		Fields: map[string]string{"host": "registry.example.com", "username": "bot"}, Secrets: map[string]string{"password": "tok"}}}

	// A relative data_dir (the default is ./data) must still mount by path.
	t.Chdir(t.TempDir())
	rec := newRecorder()
	r := &Runner{Logger: slog.New(slog.DiscardHandler), Ansible: ansibleSettings{
		Ansible: config.Ansible{ContainerRuntime: "docker", ContainerNetwork: "host"}, WorkDir: "data/worker/runs",
		LookPath: func(name string) (string, error) {
			if name == "docker" {
				return fake, nil
			}
			return "", exec.ErrNotFound
		},
	}}
	r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec)
	if rec.status != store.ExecSucceeded || !strings.Contains(rec.output(""), "pulled and ran") {
		t.Fatalf("%s (%s)\n%s", rec.status, rec.msg, rec.output(""))
	}
	b, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := string(b)
	if strings.Contains(args, "\n-v\ndata/") {
		t.Errorf("relative workspace mount:\n%s", args)
	}
	for _, want := range []string{
		"run\n--rm\n--name\ncommand-control-01testexec-0-1\n--pull\nalways\n--network\nhost\n--user\n",
		"-v\n" + filepath.Dir(pb) + ":/runner/project:ro\n",
		"/data/worker/runs/01TESTEXEC/step0-try1:/runner\n",
		"-e\nANSIBLE_CALLBACKS_ENABLED=command_control\n",
		"registry.example.com/ee:1\nansible-playbook\n-i\n/runner/inventory.json\n-e\n@/runner/extra-vars.json\n",
		"--check\n--tags\nweb,db\n/runner/project/site.yml\n",
		`"registry.example.com":{"auth":"Ym90OnRvaw=="}`,
	} {
		if !strings.Contains(args, want) {
			t.Errorf("docker args lack %q:\n%s", want, args)
		}
	}
}

// TestAnsibleExecutionEnvironment runs a playbook in a real container. Set
// COMMAND_CONTROL_TEST_EE_IMAGE to an image (make ee builds
// command-control-ee:dev) and have docker or podman available.
func TestAnsibleExecutionEnvironment(t *testing.T) {
	image := os.Getenv("COMMAND_CONTROL_TEST_EE_IMAGE")
	if image == "" {
		t.Skip("set COMMAND_CONTROL_TEST_EE_IMAGE to test execution environments")
	}
	s := sshtest.Start(t)
	pb := project(t, `
- hosts: all
  tasks:
    - ansible.builtin.command: echo "from {{ inventory_hostname }}"
      register: r
    - ansible.builtin.debug:
        var: r.stdout
    - ansible.builtin.set_stats:
        data: {ran_in: "{{ lookup('env', 'HOME') }}"}
`)
	p := plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{ID: "ee", Ansible: &jobs.Ansible{
		Playbook: pb, Runtime: jobs.RuntimeContainer, Image: image, Pull: jobs.PullNever,
	}}}}, "n1")
	// The container reaches the test server on this machine; modules run
	// with this machine's Python.
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
	}
	p.Nodes[0].Attributes = map[string]string{"ansible_python_interpreter": py}
	settings := config.Ansible{ContainerRuntime: "auto"}
	if runtime.GOOS == "linux" {
		settings.ContainerNetwork = "host" // the test server listens on 127.0.0.1
	} else {
		p.Nodes[0].Hostname = "host.docker.internal" // Docker Desktop's route to this machine
	}

	rec := newRecorder()
	r := &Runner{Logger: slog.New(slog.DiscardHandler), Ansible: ansibleSettings{Ansible: settings, WorkDir: t.TempDir()}}
	done := make(chan struct{})
	go func() { r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Minute):
		t.Fatal("execution did not finish")
	}
	out := rec.output("")
	if rec.status != store.ExecSucceeded || !strings.Contains(out, "from n1") {
		t.Fatalf("%s (%s)\n%s", rec.status, rec.msg, out)
	}
	if got := rec.step(0, "n1").Outputs["ran_in"]; got != "/runner/home" {
		t.Errorf("ran_in = %q, want /runner/home (inside the container)", got)
	}
	if len(rec.hostKeys) != 1 {
		t.Errorf("host keys learned = %v", rec.hostKeys)
	}

	// Cancelling stops the container.
	p.Spec.Steps[0].Ansible.Playbook = project(t, "- hosts: all\n  tasks:\n    - ansible.builtin.command: sleep 120\n")
	p.ExecutionID = "01TESTCANCEL"
	cancel := make(chan struct{})
	time.AfterFunc(4*time.Second, func() { close(cancel) })
	rec = newRecorder()
	start := time.Now()
	r.Run(context.Background(), workerapi.Assignment{Plan: p, Cancel: cancel}, rec)
	if rec.status != store.ExecCanceled || time.Since(start) > 30*time.Second {
		t.Fatalf("cancel: %s after %s\n%s", rec.status, time.Since(start), rec.output(""))
	}
	_, bin, _, _ := r.Ansible.runtime(p.Spec.Steps[0].Ansible)
	if out, _ := exec.Command(bin, "ps", "-a", "-q", "--filter", "name="+containerName(p.ExecutionID, 0, 1)).Output(); len(strings.TrimSpace(string(out))) > 0 {
		t.Errorf("container still exists after cancel: %s", out)
	}
}

// TestInventorySyncInContainer parses an inventory with ansible-inventory in
// the execution environment image (COMMAND_CONTROL_TEST_EE_IMAGE).
func TestInventorySyncInContainer(t *testing.T) {
	image := os.Getenv("COMMAND_CONTROL_TEST_EE_IMAGE")
	if image == "" {
		t.Skip("set COMMAND_CONTROL_TEST_EE_IMAGE to test execution environments")
	}
	snaps := &fakeSnapshots{files: map[string]string{"inventory/hosts.ini": "[db]\ndb-01 ansible_host=10.9.9.9\n"}}
	r := &Runner{Logger: slog.New(slog.DiscardHandler), Ansible: ansibleSettings{Ansible: config.Ansible{ContainerRuntime: "auto"}, WorkDir: t.TempDir()}}
	r.SetRepoCache(t.TempDir())
	rec := newRecorder()
	p := workerapi.Plan{ExecutionID: "01INVCONTAINER", Kind: store.KindSystem,
		Spec: jobs.Spec{InventorySync: &jobs.InventorySync{InventoryID: "i", Kind: store.InventoryAnsibleFile, Repository: "infra",
			Path: "inventory/hosts.ini", Runtime: jobs.RuntimeContainer, Image: image, Pull: jobs.PullNever, EnvCredentials: []string{"c"}}},
		Repositories: map[string]workerapi.Repository{"infra": {ID: "r", Commit: "abc"}},
		Credentials:  map[string]*workerapi.Credential{"c": {Name: "c", Type: store.CredentialGeneric, Secrets: map[string]string{"SOME_TOKEN": "s3cret"}}}}
	r.Run(context.Background(), workerapi.Assignment{Plan: p, Snapshots: snaps}, rec)
	if rec.status != store.ExecSucceeded || !strings.Contains(string(rec.inventory), "10.9.9.9") {
		t.Fatalf("%s (%s)\n%s\n%s", rec.status, rec.msg, rec.output(""), rec.inventory)
	}
	// A plugin missing from the image fails with a hint naming the image.
	p.ExecutionID = "01INVCONTAINER2"
	p.Spec.InventorySync = &jobs.InventorySync{InventoryID: "i", Kind: store.InventoryAnsiblePlugin, Plugin: "acme.missing.thing",
		Config: "plugin: acme.missing.thing\n", Runtime: jobs.RuntimeContainer, Image: image, Pull: jobs.PullNever}
	rec = newRecorder()
	r.Run(context.Background(), workerapi.Assignment{Plan: p, Snapshots: snaps}, rec)
	if out := rec.output(""); rec.status != store.ExecFailed || !strings.Contains(out, "isn't available in the image "+image) {
		t.Fatalf("missing plugin in image: %s\n%s", rec.status, out)
	}
}

// Ansible gets only ports set on nodes; otherwise its own settings choose
// (D-114).
func TestInventoryPortsByConnection(t *testing.T) {
	ws := workspace{dir: t.TempDir()}
	nodes := []workerapi.Node{
		{Name: "linux", Hostname: "10.0.0.1", Port: 22},
		{Name: "win", Hostname: "10.0.0.2", Port: 22, Attributes: map[string]string{"ansible_connection": "winrm"}},
		{Name: "win-https", Hostname: "10.0.0.3", Port: 5986, OwnPort: true, Attributes: map[string]string{"ansible_connection": "ansible.windows.winrm"}},
		{Name: "fq-ssh", Hostname: "10.0.0.4", Port: 2222, Attributes: map[string]string{"ansible_connection": "ansible.builtin.ssh"}},
	}
	if _, err := (&execution{}).writeInventory(ws, 0, jobs.Step{}, nodes); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(ws.host("inventory.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inv struct {
		All struct {
			Hosts map[string]map[string]any `json:"hosts"`
		} `json:"all"`
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		t.Fatal(err)
	}
	ports := map[string]any{}
	for name, hv := range inv.All.Hosts {
		ports[name] = hv["ansible_port"]
	}
	want := map[string]any{"linux": nil, "win": nil, "win-https": float64(5986), "fq-ssh": nil}
	if !reflect.DeepEqual(ports, want) {
		t.Fatalf("ports = %v, want %v\n%s", ports, want, b)
	}
}

func TestHostEnvScrubsCommandControlVars(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_SECRETS_MASTER_KEY", "top-secret")
	t.Setenv("KEEP_ME", "ok")
	env := hostEnv()
	var kept bool
	for _, e := range env {
		if strings.HasPrefix(e, "COMMAND_CONTROL_") {
			t.Fatalf("hostEnv leaked %q", e)
		}
		if e == "KEEP_ME=ok" {
			kept = true
		}
	}
	if !kept {
		t.Fatal("hostEnv dropped KEEP_ME")
	}
}

func TestContainerCommandSecurity(t *testing.T) {
	ws := workspace{dir: t.TempDir(), container: true}
	x := &execution{
		r: &Runner{},
		plan: &workerapi.Plan{
			Credentials: map[string]*workerapi.Credential{
				"reg": {
					Name:    "reg",
					Type:    store.CredentialRegistry,
					Fields:  map[string]string{"host": "registry.example.com", "username": "bot"},
					Secrets: map[string]string{"password": "tok"},
				},
			},
		},
	}

	if _, _, err := x.containerCommand(ws, containerRun{cli: "docker", bin: "/bin/true", image: "--env-file=/etc/passwd", pull: jobs.PullMissing, program: "ansible-playbook"}); err == nil {
		t.Fatal("containerCommand accepted flag-like image")
	}

	cmd, cleanup, err := x.containerCommand(ws, containerRun{
		cli: "docker", bin: "/bin/true", image: "registry.example.com/ee:1", pull: jobs.PullMissing,
		program: "ansible-playbook", registryCredential: "reg",
	})
	if err != nil {
		t.Fatal(err)
	}
	var regDir string
	for _, e := range cmd.Env {
		if v, ok := strings.CutPrefix(e, "DOCKER_CONFIG="); ok {
			regDir = v
		}
	}
	if regDir == "" {
		t.Fatal("DOCKER_CONFIG not set")
	}
	if strings.HasPrefix(regDir, ws.dir) {
		t.Fatalf("registry config %q is inside ws.dir %q", regDir, ws.dir)
	}
	if _, err := os.Stat(filepath.Join(ws.dir, "registry")); !os.IsNotExist(err) {
		t.Fatalf("ws.dir/registry exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(regDir, "config.json")); err != nil {
		t.Fatalf("registry config missing: %v", err)
	}
	cleanup()
	if _, err := os.Stat(regDir); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove %q: %v", regDir, err)
	}
}

func TestCheckPlaybookRejectsSymlinkOutsideRoot(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "evil.yml")
	if err := os.WriteFile(outsideFile, []byte("- hosts: all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "link.yml")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	inRoot := filepath.Join(root, "ok.yml")
	if err := os.WriteFile(inRoot, []byte("- hosts: all\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	set := ansibleSettings{Ansible: config.Ansible{PlaybookRoots: []string{root}}}
	if err := set.checkPlaybook(inRoot); err != nil {
		t.Fatalf("in-root playbook rejected: %v", err)
	}
	err := set.checkPlaybook(linkPath)
	if err == nil || !strings.Contains(err.Error(), "outside this worker's ansible.playbook_roots") {
		t.Fatalf("symlink outside root = %v, want outside playbook_roots error", err)
	}
}

func TestWriteInventoryOwnPortAndKeyCache(t *testing.T) {
	s := sshtest.Start(t)
	ws := workspace{dir: t.TempDir()}
	cred := &workerapi.Credential{
		Name:    "shared",
		Type:    store.CredentialSSHKey,
		Secrets: map[string]string{"private_key": s.ClientKey},
	}
	nodes := []workerapi.Node{
		{Name: "n1", Hostname: "10.0.0.1", Port: 2222, OwnPort: false, HostKeyPolicy: store.HostKeyStrict, HostKeys: []string{"ssh-ed25519 AAAA1"}, Credential: cred},
		{Name: "n2", Hostname: "10.0.0.2", Port: 2222, OwnPort: true, HostKeyPolicy: store.HostKeyStrict, HostKeys: []string{"ssh-ed25519 AAAA2"}, Credential: cred},
	}
	written, err := (&execution{}).writeInventory(ws, 0, jobs.Step{}, nodes)
	if err != nil {
		t.Fatal(err)
	}
	if !written["10.0.0.1 ssh-ed25519 AAAA1"] {
		t.Fatalf("OwnPort=false should write port-22 known_hosts entry, got %v", written)
	}
	if !written["[10.0.0.2]:2222 ssh-ed25519 AAAA2"] {
		t.Fatalf("OwnPort=true should write [host]:2222 known_hosts entry, got %v", written)
	}
	keyEntries, err := os.ReadDir(ws.host("keys"))
	if err != nil {
		t.Fatal(err)
	}
	if len(keyEntries) != 1 {
		t.Fatalf("wrote %d key files for shared credential, want 1", len(keyEntries))
	}
}
