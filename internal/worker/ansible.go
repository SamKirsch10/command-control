package worker

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

//go:embed ansible/command_control.py
var callbackPlugin []byte

// ansibleSettings is how this worker runs Ansible.
type ansibleSettings struct {
	config.Ansible
	// WorkDir holds per-execution workspaces.
	WorkDir string
	// LookPath finds executables (exec.LookPath; replaceable in tests).
	LookPath func(string) (string, error)
}

// ansibleOutcome is one node's result of one ansible-playbook run.
type ansibleOutcome struct {
	status  string
	errMsg  string
	outputs map[string]string
}

// containerCLIs are tried for container_runtime: auto, in order.
var containerCLIs = []string{"podman", "docker"}

// wellKnownCLIPaths finds container CLIs that aren't on PATH, such as
// Docker Desktop's on macOS when the worker starts from a non-login shell.
var wellKnownCLIPaths = map[string][]string{
	"docker": {"/usr/local/bin/docker", "~/.docker/bin/docker", "/Applications/Docker.app/Contents/Resources/bin/docker"},
}

func (a ansibleSettings) lookPath(name string) (string, error) {
	look := a.LookPath
	if look == nil {
		look = exec.LookPath
	}
	if p, err := look(name); err == nil {
		return p, nil
	}
	if a.LookPath != nil {
		return "", exec.ErrNotFound // tests control the search
	}
	home, _ := os.UserHomeDir()
	for _, p := range wellKnownCLIPaths[name] {
		p = strings.Replace(p, "~", home, 1)
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// runtime resolves a step's runtime to host or container (D-028) and the
// executable to run.
func (a ansibleSettings) runtime(step *jobs.Ansible) (kind, bin, cli string, err error) {
	host := func() (string, string, string, error) {
		p, err := a.lookPath("ansible-playbook")
		if err != nil {
			return "", "", "", errors.New("ansible-playbook is not installed on this worker (install ansible-core, or use runtime: container)")
		}
		return jobs.RuntimeHost, p, "", nil
	}
	container := func() (string, string, string, error) {
		names := containerCLIs
		if a.ContainerRuntime != "" && a.ContainerRuntime != "auto" {
			names = []string{a.ContainerRuntime}
		}
		for _, n := range names {
			if p, err := a.lookPath(n); err == nil {
				return jobs.RuntimeContainer, p, n, nil
			}
		}
		return "", "", "", fmt.Errorf("no container runtime found (looked for %s)", strings.Join(names, ", "))
	}
	switch step.Runtime {
	case jobs.RuntimeHost:
		return host()
	case jobs.RuntimeContainer:
		return container()
	default:
		if k, b, c, err := host(); err == nil {
			return k, b, c, nil
		}
		if k, b, c, err := container(); err == nil {
			return k, b, c, nil
		}
		return "", "", "", errors.New("this worker can't run Ansible: install ansible-core, or docker/podman for execution environments")
	}
}

// checkPlaybook verifies the playbook exists and is inside playbook_roots.
func (a ansibleSettings) checkPlaybook(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		if u := errors.Unwrap(err); u != nil {
			err = u
		}
		return fmt.Errorf("playbook %s: %w", path, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("playbook %s is a directory", path)
	}
	if len(a.PlaybookRoots) > 0 {
		realPath, err := filepath.EvalSymlinks(path)
		if err != nil {
			if u := errors.Unwrap(err); u != nil {
				err = u
			}
			return fmt.Errorf("playbook %s: %w", path, err)
		}
		allowed := slices.ContainsFunc(a.PlaybookRoots, func(root string) bool {
			realRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				return false
			}
			rel, err := filepath.Rel(realRoot, realPath)
			return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
		})
		if !allowed {
			return fmt.Errorf("playbook %s is outside this worker's ansible.playbook_roots", path)
		}
	}
	return nil
}

// workspace is a private directory for one ansible-playbook run. In a
// container it is mounted at /runner, so files have two paths.
type workspace struct {
	dir       string
	container bool
}

func (w workspace) host(rel string) string { return filepath.Join(w.dir, rel) }

func (w workspace) inner(rel string) string {
	if w.container {
		return "/runner/" + filepath.ToSlash(rel)
	}
	return w.host(rel)
}

func (w workspace) write(rel string, data []byte) error {
	p := w.host(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

var groupUnsafe = regexp.MustCompile(`[^A-Za-z0-9_]`)

// groupName turns a tag into a valid Ansible group name.
func groupName(tag string) string {
	g := groupUnsafe.ReplaceAllString(tag, "_")
	if g != "" && g[0] >= '0' && g[0] <= '9' {
		g = "_" + g
	}
	return g
}

func knownHostsPattern(host string, port int) string {
	if port == 22 {
		return host
	}
	return "[" + host + "]:" + strconv.Itoa(port)
}

func ansibleSSHPort(n workerapi.Node) int {
	if n.OwnPort && n.Port > 0 {
		return n.Port
	}
	return 22
}

// runAnsible runs ansible-playbook once for nodes.
func (x *execution) runAnsible(ctx, sctx context.Context, si int, nodes []workerapi.Node, attempt int) (map[string]ansibleOutcome, error) {
	st := x.plan.Spec.Steps[si]
	a := st.Ansible
	set := x.r.Ansible
	kind, bin, cli, err := set.runtime(a)
	if err != nil {
		return nil, err
	}
	// The project directory and the playbook in it: a repository at the
	// pinned commit, or the playbook's directory on the worker (D-081).
	var pbDir, pbFile string
	if strings.HasPrefix(a.Playbook, "/") {
		if err := set.checkPlaybook(a.Playbook); err != nil {
			return nil, err
		}
		pbDir, pbFile = filepath.Split(a.Playbook)
	} else {
		var releaseRepo func()
		if pbDir, releaseRepo, err = x.repoDir(ctx, a.Repository); err != nil {
			return nil, err
		}
		defer releaseRepo()
		pbFile = a.Playbook
		if fi, err := os.Stat(filepath.Join(pbDir, pbFile)); err != nil || fi.IsDir() {
			return nil, fmt.Errorf("the repository has no playbook %s", pbFile)
		}
	}
	image := a.Image
	if kind == jobs.RuntimeContainer {
		if image == "" {
			image = set.DefaultImage
		}
		if image == "" {
			return nil, errors.New("no execution environment image: set image on the step or ansible.default_image on the worker")
		}
		x.out.system(si, "", "running ansible-playbook in %s (%s)", image, cli)
	}

	// Absolute, because container CLIs read a relative -v source as a volume
	// name (the default data_dir is ./data).
	wsDir, err := filepath.Abs(filepath.Join(set.WorkDir, x.plan.ExecutionID, fmt.Sprintf("step%d-try%d", si, attempt)))
	if err != nil {
		return nil, fmt.Errorf("workspace path: %w", err)
	}
	ws := workspace{dir: wsDir, container: kind == jobs.RuntimeContainer}
	if err := os.MkdirAll(ws.dir, 0o700); err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(ws.dir)
		_ = os.Remove(filepath.Join(set.WorkDir, x.plan.ExecutionID))
	}()
	for _, d := range []string{"tmp", "home"} {
		if err := os.MkdirAll(ws.host(d), 0o700); err != nil {
			return nil, err
		}
	}
	if err := ws.write("plugins/command_control.py", callbackPlugin); err != nil {
		return nil, err
	}
	if err := ws.write("events.jsonl", nil); err != nil {
		return nil, err
	}

	x.mu.Lock()
	current := make([]workerapi.Node, len(nodes))
	for i, n := range nodes {
		current[i] = x.nodes[n.Name].node
	}
	x.mu.Unlock()
	knownHosts, err := x.writeInventory(ws, si, st, current)
	if err != nil {
		return nil, err
	}

	// Extra vars go through a JSON file, never a shell (TPL-8).
	env := stepEnv{plan: x.plan, outputs: x.stepOutputs}
	if len(nodes) == 1 {
		env.node = nodes[0]
	}
	extra := map[string]any{
		"command_control": map[string]string{
			"execution_id": x.plan.ExecutionID, "job": x.plan.JobName, "project": x.plan.Project,
			"trigger": x.plan.Trigger, "user": x.plan.TriggeredBy,
		},
	}
	for k, v := range a.ExtraVars {
		val, err := subst.Expand(v, false, env.resolve)
		if err != nil {
			return nil, fmt.Errorf("extra_vars.%s: %w", k, err)
		}
		extra[k] = val
	}
	b, _ := json.Marshal(extra)
	if err := ws.write("extra-vars.json", b); err != nil {
		return nil, err
	}

	args := []string{"-i", ws.inner("inventory.json"), "-e", "@" + ws.inner("extra-vars.json"),
		"-f", strconv.Itoa(max(1, min(x.parallelism(), len(nodes))))}
	if become, user := x.plan.Spec.BecomeFor(st); become {
		args = append(args, "--become", "--become-user", user)
	}
	if a.Check {
		args = append(args, "--check")
	}
	if a.Diff {
		args = append(args, "--diff")
	}
	if a.Verbosity > 0 {
		args = append(args, "-"+strings.Repeat("v", a.Verbosity))
	}
	if len(a.Tags) > 0 {
		args = append(args, "--tags", strings.Join(a.Tags, ","))
	}
	if len(a.SkipTags) > 0 {
		args = append(args, "--skip-tags", strings.Join(a.SkipTags, ","))
	}
	defaultVault := ""
	for i, name := range a.VaultCredentials {
		c := x.plan.Credentials[name]
		if c == nil {
			return nil, fmt.Errorf("vault credential %s is not available", name)
		}
		rel := fmt.Sprintf("vault/%d", i)
		if err := ws.write(rel, []byte(c.Secrets["vault_password"])); err != nil {
			return nil, err
		}
		if id := c.Fields["vault_id"]; id != "" {
			args = append(args, "--vault-id", id+"@"+ws.inner(rel))
		} else {
			args = append(args, "--vault-password-file", ws.inner(rel))
		}
		if defaultVault == "" {
			defaultVault = ws.inner(rel)
		}
	}

	vars := map[string]string{
		"ANSIBLE_CALLBACKS_ENABLED":   "command_control",
		"ANSIBLE_CALLBACK_PLUGINS":    ws.inner("plugins"),
		"COMMAND_CONTROL_EVENTS":      ws.inner("events.jsonl"),
		"ANSIBLE_NOCOLOR":             "1",
		"ANSIBLE_FORCE_COLOR":         "0",
		"ANSIBLE_RETRY_FILES_ENABLED": "0",
		"ANSIBLE_HOST_KEY_CHECKING":   "True",
		"ANSIBLE_LOCAL_TEMP":          ws.inner("tmp"),
		"PYTHONUNBUFFERED":            "1",
	}
	if defaultVault != "" {
		// Overrides a vault_password_file in the repository's ansible.cfg,
		// which usually names a file that isn't committed.
		vars["ANSIBLE_VAULT_PASSWORD_FILE"] = defaultVault
	}

	var cmd *exec.Cmd
	cleanup := func() {}
	if kind == jobs.RuntimeHost {
		cp, err := controlDir()
		if err != nil {
			return nil, err
		}
		defer closeControlMasters(cp)
		vars["ANSIBLE_SSH_CONTROL_PATH_DIR"] = cp
		cmd = exec.Command(bin, append(args, filepath.Join(pbDir, pbFile))...)
		cmd.Dir = pbDir
		cmd.Env = hostEnv()
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	} else {
		// Control sockets live in the container, not the bind mount (sockets
		// can't be created on some, such as Docker Desktop's), and die with it.
		vars["ANSIBLE_SSH_CONTROL_PATH_DIR"] = "/tmp/command-control-cp"
		cmd, cleanup, err = x.containerCommand(ws, containerRun{
			cli: cli, bin: bin, image: image, pull: a.Pull, name: containerName(x.plan.ExecutionID, si, attempt),
			projectDir: pbDir, program: "ansible-playbook", args: append(args, "/runner/project/"+filepath.ToSlash(pbFile)),
			vars: vars, registryCredential: a.RegistryCredential,
		})
		if err != nil {
			return nil, err
		}
	}
	defer cleanup()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second // don't hang on pipes a stray grandchild holds
	// A run for one node is all that node's; otherwise attribute lines by host.
	only := ""
	if len(nodes) == 1 {
		only = nodes[0].Name
	}
	stdout := newLineWriter(x.out, si, only, logstore.Stdout)
	if only == "" {
		stdout.nodeOf = newHostAttributor(nodes)
	}
	stderr := newLineWriter(x.out, si, only, logstore.Stderr)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	exit, runErr := x.runProcess(sctx, cmd, kind, cli, bin, containerName(x.plan.ExecutionID, si, attempt))
	stdout.Close()
	stderr.Close()

	x.reportLearnedKeys(ws, knownHosts, nodes)
	return x.ansibleOutcomes(ctx, sctx, ws, nodes, exit, runErr), nil
}

// writeInventory writes inventory.json, known_hosts and key files. It
// returns the known_hosts lines written, to detect keys learned on first use.
func (x *execution) writeInventory(ws workspace, si int, st jobs.Step, nodes []workerapi.Node) (map[string]bool, error) {
	known := map[string]bool{}
	var kh strings.Builder
	hosts := map[string]any{}
	groups := map[string]map[string]any{}
	type keyCacheKey struct {
		priv string
		pass string
	}
	keyFiles := map[keyCacheKey]string{}
	for _, n := range nodes {
		hv := map[string]any{}
		for k, v := range n.Attributes {
			hv[k] = v
		}
		hv["ansible_host"] = n.Hostname
		// Only a node's own port: the inventory's default is for command and
		// script steps, and Ansible's settings (group_vars, ansible.cfg, the
		// connection's default) choose otherwise (D-114).
		if n.OwnPort {
			hv["ansible_port"] = n.Port
		}
		if n.Username != "" {
			hv["ansible_user"] = n.Username
		}
		hv["command_control_tags"] = n.Tags
		if hv["command_control_tags"] == nil {
			hv["command_control_tags"] = []string{}
		}

		// Host key policy (D-020), applied through OpenSSH options.
		sshArgs := []string{"-F", "/dev/null", "-o", "HashKnownHosts=no"}
		switch n.HostKeyPolicy {
		case store.HostKeyInsecure:
			if x.out != nil {
				warn := true
				if ns := x.nodes[n.Name]; ns != nil {
					ns.connMu.Lock()
					warn = !ns.insecureWarned
					ns.insecureWarned = true
					ns.connMu.Unlock()
				}
				if warn {
					x.out.system(si, n.Name, "warning: host key verification is disabled for %s", n.Name)
				}
			}
			hv["ansible_host_key_checking"] = false
			sshArgs = append(sshArgs, "-o", "UserKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=no")
		case store.HostKeyStrict:
			sshArgs = append(sshArgs, "-o", "UserKnownHostsFile="+ws.inner("known_hosts"), "-o", "StrictHostKeyChecking=yes")
		default:
			sshArgs = append(sshArgs, "-o", "UserKnownHostsFile="+ws.inner("known_hosts"), "-o", "StrictHostKeyChecking=accept-new")
		}
		sshPort := ansibleSSHPort(n)
		for _, k := range n.HostKeys {
			line := knownHostsPattern(n.Hostname, sshPort) + " " + strings.TrimSpace(k)
			if !known[line] {
				known[line] = true
				kh.WriteString(line + "\n")
			}
		}

		if c := n.Credential; c != nil {
			switch c.Type {
			case store.CredentialSSHKey:
				kk := keyCacheKey{priv: c.Secrets["private_key"], pass: c.Secrets["passphrase"]}
				rel, cached := keyFiles[kk]
				if !cached {
					keyPEM, err := plainKey(c)
					if err != nil {
						return nil, err
					}
					if c.Secrets["passphrase"] != "" && x.out != nil && x.out.masker != nil {
						x.out.masker.add(string(keyPEM))
					}
					rel = fmt.Sprintf("keys/%d", len(keyFiles))
					if err := ws.write(rel, keyPEM); err != nil {
						return nil, err
					}
					keyFiles[kk] = rel
				}
				hv["ansible_ssh_private_key_file"] = ws.inner(rel)
				sshArgs = append(sshArgs, "-o", "IdentitiesOnly=yes")
			case store.CredentialSSHPassword:
				hv["ansible_password"] = c.Secrets["password"] // needs sshpass on the controller
				sshArgs = append(sshArgs, "-o", "PubkeyAuthentication=no")
			}
			if m := c.Fields["become_method"]; m != "" {
				hv["ansible_become_method"] = m
			}
			if p := c.Secrets["become_password"]; p != "" {
				hv["ansible_become_password"] = p
			}
		}
		quoted := make([]string, len(sshArgs))
		for i, a := range sshArgs {
			quoted[i] = subst.ShellQuote(a)
		}
		hv["ansible_ssh_common_args"] = strings.Join(quoted, " ")
		hosts[n.Name] = hv

		for _, t := range n.Tags {
			g := groupName(t)
			if g == "" || g == "all" || g == "ungrouped" {
				continue
			}
			if groups[g] == nil {
				groups[g] = map[string]any{"hosts": map[string]any{}}
			}
			groups[g]["hosts"].(map[string]any)[n.Name] = map[string]any{}
		}
	}
	inv := map[string]any{"all": map[string]any{"hosts": hosts, "children": groups}}
	b, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := ws.write("inventory.json", b); err != nil {
		return nil, err
	}
	return known, ws.write("known_hosts", []byte(kh.String()))
}

// plainKey returns the credential's private key unencrypted, so ssh never
// prompts for a passphrase. It only ever lives in the 0600 workspace.
func plainKey(c *workerapi.Credential) ([]byte, error) {
	// OpenSSH, unlike Go's parser, rejects CRLF line endings and a missing
	// final newline; credentials saved before normalization may have them.
	key := []byte(strings.TrimSpace(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(c.Secrets["private_key"])) + "\n")
	pass := c.Secrets["passphrase"]
	if pass == "" {
		return key, nil
	}
	raw, err := ssh.ParseRawPrivateKeyWithPassphrase(key, []byte(pass))
	if err != nil {
		return nil, fmt.Errorf("credential %s: %w", c.Name, err)
	}
	block, err := ssh.MarshalPrivateKey(raw, "")
	if err != nil {
		return nil, fmt.Errorf("credential %s: %w", c.Name, err)
	}
	return pem.EncodeToMemory(block), nil
}

var (
	// "ok: [web-01]", "fatal: [web-02]: FAILED! => ...", "changed: [db -> localhost]"
	hostResultRe = regexp.MustCompile(`^(?:ok|changed|fatal|failed|skipping|unreachable|ignored|rescued): \[([^\]\s]+)(?: -> [^\]]*)?\]`)
	// "web-01   : ok=3    changed=0 ..." in the PLAY RECAP
	recapRe = regexp.MustCompile(`^(\S+)\s+: ok=\d+`)
)

// newHostAttributor attributes ansible-playbook's default output to nodes,
// for the output's node filter: a host result line and the lines that
// continue it (multi-line results) belong to that host, as does its recap
// row. Headers, warnings, errors and blank lines belong to no node.
func newHostAttributor(nodes []workerapi.Node) func(string) string {
	known := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		known[n.Name] = true
	}
	current := ""
	return func(line string) string {
		if m := hostResultRe.FindStringSubmatch(line); m != nil && known[m[1]] {
			current = m[1]
			return current
		}
		if m := recapRe.FindStringSubmatch(line); m != nil && known[m[1]] {
			current = ""
			return m[1]
		}
		switch {
		case strings.TrimSpace(line) == "", line[0] != ' ' && line[0] != '\t' && line[0] != '}' && line[0] != ']' && !strings.HasPrefix(line, "...ignoring"):
			// A blank line or a new top-level line (PLAY, TASK, [WARNING],
			// [ERROR], included: ...) ends the current host's result.
			current = ""
			return ""
		}
		return current
	}
}

// controlDir makes a directory for OpenSSH control sockets. It is short
// because socket paths are limited to about 100 bytes, which a path under
// the data directory can easily exceed.
func controlDir() (string, error) {
	base := "/tmp"
	if fi, err := os.Stat(base); err != nil || !fi.IsDir() {
		base = os.TempDir()
	}
	d, err := os.MkdirTemp(base, "ccssh-")
	if err != nil {
		return "", fmt.Errorf("create ssh control directory: %w", err)
	}
	return d, nil
}

// closeControlMasters stops the persistent SSH connections ansible-playbook
// left (ControlPersist), then removes their directory.
func closeControlMasters(dir string) {
	defer os.RemoveAll(dir)
	socks, _ := filepath.Glob(filepath.Join(dir, "*"))
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		return
	}
	for _, s := range socks {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = exec.CommandContext(ctx, sshBin, "-o", "ControlPath="+s, "-O", "exit", "command-control").Run()
		cancel()
	}
}

func containerName(execID string, si, attempt int) string {
	return strings.ToLower(fmt.Sprintf("command-control-%s-%d-%d", execID, si, attempt))
}

// containerRun describes one ansible-* command in an execution environment.
type containerRun struct {
	cli, bin, image, pull, name string
	// projectDir is mounted read-only at /runner/project ("" for none).
	projectDir string
	program    string
	args       []string
	vars       map[string]string
	// envFile is a workspace file of secret NAME=value lines, passed with
	// --env-file so the values never appear in a process list.
	envFile            string
	registryCredential string
}

// hostEnv returns os.Environ() without COMMAND_CONTROL_* variables, so
// host-runtime Ansible steps and inventory syncs cannot read server or worker
// configuration secrets (such as COMMAND_CONTROL_SECRETS_MASTER_KEY).
func hostEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, e := range env {
		if k, _, ok := strings.Cut(e, "="); ok && strings.HasPrefix(k, "COMMAND_CONTROL_") {
			continue
		}
		out = append(out, e)
	}
	return out
}

// containerCommand builds `<cli> run ... <image> <program> ...` (D-023),
// returning a cleanup function for any temporary credential files created outside ws.dir.
func (x *execution) containerCommand(ws workspace, c containerRun) (*exec.Cmd, func(), error) {
	if !jobs.ValidImage(c.image) {
		return nil, nil, fmt.Errorf("invalid execution environment image %q", c.image)
	}
	// On SELinux hosts, writable workspaces get a private label (:Z) while
	// read-only project mounts use a shared label (:ro,z) so concurrent
	// containers can mount the same cached repository.
	rw, ro := "", ":ro"
	if _, err := os.Stat("/sys/fs/selinux"); err == nil {
		rw, ro = ":Z", ":ro,z"
	}
	run := []string{"run", "--rm", "--name", c.name, "--pull", c.pull}
	if n := x.r.Ansible.ContainerNetwork; n != "" {
		run = append(run, "--network", n)
	}
	if c.cli != "podman" {
		// Run as the worker's UID so the 0600 workspace files are readable,
		// with group 0 so the image can add a passwd entry for it.
		// (Rootless Podman already maps the user to root in the container.)
		run = append(run, "--user", fmt.Sprintf("%d:0", os.Getuid()))
	}
	run = append(run, "-v", ws.dir+":/runner"+rw)
	workdir := "/runner"
	if c.projectDir != "" {
		run = append(run, "-v", filepath.Clean(c.projectDir)+":/runner/project"+ro)
		workdir = "/runner/project"
	}
	run = append(run, "-w", workdir, "-e", "HOME=/runner/home")
	if c.envFile != "" {
		run = append(run, "--env-file", ws.host(c.envFile))
	}
	for _, k := range slices.Sorted(maps.Keys(c.vars)) {
		run = append(run, "-e", k+"="+c.vars[k])
	}
	run = append(run, c.image, c.program)
	run = append(run, c.args...)

	cmd := exec.Command(c.bin, run...)
	cmd.Env = hostEnv()
	cleanup := func() {}
	// Registry credentials apply to this run only, never a global login, and live
	// outside ws.dir so container tasks cannot read them under /runner.
	if c.registryCredential != "" {
		cred := x.plan.Credentials[c.registryCredential]
		if cred == nil {
			return nil, nil, fmt.Errorf("registry credential %s is not available", c.registryCredential)
		}
		auth := base64.StdEncoding.EncodeToString([]byte(cred.Fields["username"] + ":" + cred.Secrets["password"]))
		cfg, _ := json.Marshal(map[string]any{"auths": map[string]any{cred.Fields["host"]: map[string]string{"auth": auth}}})
		regDir, err := os.MkdirTemp("", "cc-registry-*")
		if err != nil {
			return nil, nil, err
		}
		cleanup = func() { _ = os.RemoveAll(regDir) }
		if err := os.Chmod(regDir, 0o700); err != nil {
			cleanup()
			return nil, nil, err
		}
		regFile := filepath.Join(regDir, "config.json")
		if err := os.WriteFile(regFile, cfg, 0o600); err != nil {
			cleanup()
			return nil, nil, err
		}
		if c.cli == "podman" {
			cmd.Env = append(cmd.Env, "REGISTRY_AUTH_FILE="+regFile)
		} else {
			cmd.Env = append(cmd.Env, "DOCKER_CONFIG="+regDir)
		}
	}
	return cmd, cleanup, nil
}

// runProcess runs cmd until it exits or ctx ends, then stops it: SIGTERM to
// the process group (or `<cli> stop` for containers), SIGKILL after a grace.
func (x *execution) runProcess(ctx context.Context, cmd *exec.Cmd, kind, cli, bin, name string) (int, error) {
	if err := cmd.Start(); err != nil {
		return -1, fmt.Errorf("start %s: %w", filepath.Base(cmd.Path), err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return processExit(err)
	case <-ctx.Done():
	}
	const grace = 10 * time.Second
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	var stopDone chan struct{}
	var stopCancel context.CancelFunc
	if kind == jobs.RuntimeContainer {
		var stopCtx context.Context
		stopCtx, stopCancel = context.WithTimeout(context.Background(), grace)
		stopDone = make(chan struct{})
		go func() {
			defer close(stopDone)
			_ = exec.CommandContext(stopCtx, bin, "stop", "-t", strconv.Itoa(int(grace.Seconds())), name).Run()
		}()
	}
	select {
	case err := <-done:
		if stopCancel != nil {
			stopCancel()
			<-stopDone
		}
		code, _ := processExit(err)
		return code, ctx.Err()
	case <-time.After(grace):
		if stopCancel != nil {
			stopCancel()
			<-stopDone
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if kind == jobs.RuntimeContainer {
			rmCtx, rmCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = exec.CommandContext(rmCtx, bin, "rm", "-f", name).Run()
			rmCancel()
		}
		<-done
		return -1, ctx.Err()
	}
}

func processExit(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return -1, err
}

type recap struct {
	Event  string                    `json:"event"`
	Hosts  map[string]map[string]int `json:"hosts"`
	Custom map[string]map[string]any `json:"custom"`
}

// ansibleOutcomes turns the play recap into per-node results.
func (x *execution) ansibleOutcomes(ctx, sctx context.Context, ws workspace, nodes []workerapi.Node, exit int, runErr error) map[string]ansibleOutcome {
	var stats *recap
	if f, err := os.Open(ws.host("events.jsonl")); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			var r recap
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.Event == "stats" {
				stats = &r
			}
		}
		f.Close()
	}
	stepTimedOut := errors.Is(context.Cause(sctx), errTimedOut) && ctx.Err() == nil
	out := map[string]ansibleOutcome{}
	for _, n := range nodes {
		o := ansibleOutcome{status: store.ResultSucceeded}
		var hs map[string]int
		if stats != nil {
			hs = stats.Hosts[n.Name]
		}
		switch {
		case stepTimedOut:
			o = ansibleOutcome{status: store.ResultTimedOut, errMsg: "step timed out"}
		case errors.Is(context.Cause(ctx), errTimedOut):
			o = ansibleOutcome{status: store.ResultTimedOut, errMsg: "job timed out"}
		case ctx.Err() != nil:
			o = ansibleOutcome{status: store.ResultCanceled, errMsg: "canceled"}
		case runErr != nil:
			o = ansibleOutcome{status: store.ResultFailed, errMsg: runErr.Error()}
		case hs != nil && hs["unreachable"] > 0:
			o = ansibleOutcome{status: store.ResultFailed, errMsg: "unreachable"}
		case hs != nil && hs["failures"] > 0:
			o = ansibleOutcome{status: store.ResultFailed, errMsg: fmt.Sprintf("%d task(s) failed", hs["failures"])}
		case hs == nil && exit != 0:
			o = ansibleOutcome{status: store.ResultFailed, errMsg: fmt.Sprintf("ansible-playbook exited with status %d", exit)}
		}
		if stats != nil {
			// set_stats data becomes step outputs (OUT-5): aggregated
			// values for every node, per-host values for that node.
			o.outputs = map[string]string{}
			for _, src := range []map[string]any{stats.Custom["_run"], stats.Custom[n.Name]} {
				for k, v := range src {
					if !outputKeyRe.MatchString(k) {
						continue
					}
					s, ok := v.(string)
					if !ok {
						b, _ := json.Marshal(v)
						s = string(b)
					}
					o.outputs[k] = x.out.masker.mask(s)
				}
			}
		}
		out[n.Name] = o
	}
	return out
}

// reportLearnedKeys reports host keys OpenSSH accepted on first use.
func (x *execution) reportLearnedKeys(ws workspace, written map[string]bool, nodes []workerapi.Node) {
	f, err := os.Open(ws.host("known_hosts"))
	if err != nil {
		return
	}
	defer f.Close()
	type target struct {
		host string
		port int
	}
	byPattern := map[string]target{}
	for _, n := range nodes {
		if n.HostKeyPolicy == store.HostKeyTOFU || n.HostKeyPolicy == "" {
			port := ansibleSSHPort(n)
			byPattern[knownHostsPattern(n.Hostname, port)] = target{n.Hostname, port}
		}
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || written[line] {
			continue
		}
		pattern, key, ok := strings.Cut(line, " ")
		t, known := byPattern[pattern]
		if !ok || !known {
			continue
		}
		written[line] = true
		x.out.system(-1, "", "trusting host key for %s on first use: %s", pattern, key)
		x.learnKey(t.host, t.port, key)
	}
}

// runAnsibleStep runs an Ansible step for nodes, retrying the nodes that
// failed. It returns the nodes that failed (D-043 applies to them).
func (x *execution) runAnsibleStep(ctx context.Context, si int, nodes []workerapi.Node) []string {
	st := x.plan.Spec.Steps[si]
	start := time.Now().UTC()
	x.mu.Lock()
	var first []string
	for _, n := range nodes {
		if ns := x.nodes[n.Name]; !ns.started {
			ns.started = true
			first = append(first, n.Name)
		}
	}
	x.mu.Unlock()
	for _, n := range first {
		_ = x.rep.NodeStatus(x.rctx, n, store.ResultRunning, "")
	}
	report := func(n string, o ansibleOutcome, attempt int, end *time.Time) {
		_ = x.rep.StepResult(x.rctx, workerapi.StepResult{
			StepIndex: si, StepID: st.ID, Node: n, Status: o.status, Attempts: attempt, Outputs: o.outputs,
			Error: o.errMsg, StartedAt: &start, FinishedAt: end,
		})
	}

	attempts := 1
	if st.OnError == jobs.OnErrorRetry && st.Retry != nil {
		attempts = 1 + st.Retry.Attempts
	}
	final := map[string]ansibleOutcome{}
	used := map[string]int{}
	pending := nodes
	for attempt := 1; attempt <= attempts && len(pending) > 0; attempt++ {
		for _, n := range pending {
			report(n.Name, ansibleOutcome{status: store.ResultRunning}, attempt, nil)
		}
		sctx := ctx
		var cancel context.CancelFunc = func() {}
		if d := time.Duration(st.Timeout); d > 0 {
			sctx, cancel = context.WithTimeoutCause(ctx, d, errTimedOut)
		}
		outcomes, err := x.runAnsible(ctx, sctx, si, pending, attempt)
		cancel()
		if err != nil {
			x.out.system(si, "", "%v", err)
			outcomes = map[string]ansibleOutcome{}
			for _, n := range pending {
				outcomes[n.Name] = ansibleOutcome{status: store.ResultFailed, errMsg: err.Error()}
			}
		}
		var retry []workerapi.Node
		for _, n := range pending {
			final[n.Name], used[n.Name] = outcomes[n.Name], attempt
			if outcomes[n.Name].status == store.ResultFailed && attempt < attempts && ctx.Err() == nil && err == nil {
				retry = append(retry, n)
			}
		}
		if len(retry) > 0 {
			delay := time.Duration(0)
			if st.Retry != nil {
				delay = time.Duration(st.Retry.Delay)
			}
			x.out.system(si, "", "attempt %d of %d failed on %d node(s); retrying them in %s", attempt, attempts, len(retry), delay)
			select {
			case <-time.After(delay):
			case <-ctx.Done():
			}
		}
		pending = retry
	}

	end := time.Now().UTC()
	var failed []string
	x.mu.Lock()
	if x.outputs[st.ID] == nil {
		x.outputs[st.ID] = map[string]map[string]string{}
	}
	if x.results[si] == nil {
		x.results[si] = map[string]string{}
	}
	for _, n := range nodes {
		o := final[n.Name]
		x.outputs[st.ID][n.Name] = o.outputs
		x.results[si][n.Name] = o.status
	}
	x.mu.Unlock()
	for _, n := range nodes {
		o := final[n.Name]
		report(n.Name, o, used[n.Name], &end)
		switch {
		case o.status == store.ResultSucceeded:
		case ctx.Err() != nil:
			failed = append(failed, n.Name) // cancelled: stop, but don't blame the node
		case o.status == store.ResultFailed && st.OnError == jobs.OnErrorContinue:
			x.out.system(si, n.Name, "step failed; continuing (on_error: continue)")
		default:
			x.mu.Lock()
			x.nodes[n.Name].failed = true
			x.mu.Unlock()
			failed = append(failed, n.Name)
		}
	}
	return failed
}

// DetectCapabilities reports what this machine's worker can run: SSH and
// job, sync and refresh steps always, Ansible on the host when
// ansible-playbook is installed, and in containers when a container CLI is
// found.
func DetectCapabilities(a config.Ansible) []string {
	caps := []string{jobs.CapabilitySSH, jobs.CapabilityActions}
	set := ansibleSettings{Ansible: a}
	if _, _, _, err := set.runtime(&jobs.Ansible{Runtime: jobs.RuntimeHost}); err == nil {
		caps = append(caps, jobs.CapabilityAnsibleHost)
	}
	if _, _, _, err := set.runtime(&jobs.Ansible{Runtime: jobs.RuntimeContainer}); err == nil {
		caps = append(caps, jobs.CapabilityAnsibleContainer)
	}
	return caps
}
