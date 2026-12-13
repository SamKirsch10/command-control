package worker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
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

// fakeSnapshots serves repository content from memory.
type fakeSnapshots struct {
	files   map[string]string // path -> content ("#!" first line makes it executable)
	fetches int
}

func (f *fakeSnapshots) Snapshot(_ context.Context, _, _, commit string) (io.ReadCloser, error) {
	f.fetches++
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range f.files {
		mode := int64(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg})
		tw.Write([]byte(content))
	}
	tw.Close()
	gz.Close()
	return io.NopCloser(&buf), nil
}

func TestRepositoryPlaybookAndScript(t *testing.T) {
	bin := ansiblePlaybook(t)
	s := sshtest.Start(t)
	snaps := &fakeSnapshots{files: map[string]string{
		"ansible.cfg":        "[defaults]\ngathering = explicit\n[connection]\npipelining = True\n",
		"playbooks/site.yml": "- hosts: all\n  tasks:\n    - ansible.builtin.debug:\n        msg: \"from the repo on {{ inventory_hostname }}\"\n",
		"scripts/check.sh":   "#!/bin/sh\necho script-from-repo $1\n",
	}}
	p := ansiblePlan(t, s, bin, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{
		{Ansible: &jobs.Ansible{Playbook: "playbooks/site.yml"}},
		{Script: &jobs.Script{Path: "scripts/check.sh", Repository: "infra", Args: []string{"${node.name}"}}},
	}}, "n1")
	p.Repositories = map[string]workerapi.Repository{"": {ID: "r1", Commit: "abc"}, "infra": {ID: "r1", Commit: "abc"}}

	rec := newRecorder()
	r := &Runner{
		Executor: &ssh.Executor{KillGrace: time.Second}, Logger: slog.New(slog.DiscardHandler),
		Ansible: ansibleSettings{Ansible: config.Ansible{ContainerRuntime: "auto"}, WorkDir: t.TempDir(),
			LookPath: func(name string) (string, error) { return filepath.Join(filepath.Dir(bin), name), nil }},
	}
	r.SetRepoCache(t.TempDir())
	r.Run(context.Background(), workerapi.Assignment{Plan: p, Snapshots: snaps}, rec)
	out := rec.output("")
	if rec.status != store.ExecSucceeded || !strings.Contains(out, "from the repo on n1") || !strings.Contains(out, "script-from-repo n1") {
		t.Fatalf("%s (%s)\n%s", rec.status, rec.msg, out)
	}
	if snaps.fetches != 1 {
		t.Errorf("fetched the commit %d times, want 1 (cached)", snaps.fetches)
	}
}

func TestInventorySync(t *testing.T) {
	bin := ansiblePlaybook(t)
	if _, err := os.Stat(filepath.Join(filepath.Dir(bin), "ansible-inventory")); err != nil {
		t.Skip("ansible-inventory not next to ansible-playbook")
	}
	newRunner := func() *Runner {
		r := &Runner{Logger: slog.New(slog.DiscardHandler), Ansible: ansibleSettings{
			Ansible: config.Ansible{ContainerRuntime: "auto"}, WorkDir: t.TempDir(),
			LookPath: func(name string) (string, error) { return filepath.Join(filepath.Dir(bin), name), nil },
		}}
		r.SetRepoCache(t.TempDir())
		return r
	}
	run := func(task *jobs.InventorySync, snaps workerapi.Snapshots, creds map[string]*workerapi.Credential) *recorder {
		rec := newRecorder()
		p := workerapi.Plan{ExecutionID: "01INVSYNC", Kind: store.KindSystem, Spec: jobs.Spec{InventorySync: task},
			Repositories: map[string]workerapi.Repository{"infra": {ID: "r1", Commit: "abc"}}, Credentials: creds}
		newRunner().Run(context.Background(), workerapi.Assignment{Plan: p, Snapshots: snaps}, rec)
		return rec
	}

	// An INI file with groups, children and variables from the repository.
	snaps := &fakeSnapshots{files: map[string]string{
		"inventory/hosts.ini": "[web]\nweb-01 ansible_host=10.0.0.1 ansible_port=2222\nweb-02\n\n[db]\ndb-01 ansible_user=postgres\n\n[prod:children]\nweb\ndb\n\n[prod:vars]\nenv=prod\n",
	}}
	rec := run(&jobs.InventorySync{InventoryID: "i1", Kind: store.InventoryAnsibleFile, Repository: "infra", Path: "inventory/hosts.ini", Runtime: jobs.RuntimeHost}, snaps, nil)
	if rec.status != store.ExecSucceeded {
		t.Fatalf("file sync: %s (%s)\n%s", rec.status, rec.msg, rec.output(""))
	}
	var inv map[string]any
	if err := json.Unmarshal(rec.inventory, &inv); err != nil {
		t.Fatalf("inventory JSON: %v\n%s", err, rec.inventory)
	}
	hv := inv["_meta"].(map[string]any)["hostvars"].(map[string]any)
	if hv["web-01"].(map[string]any)["ansible_host"] != "10.0.0.1" || hv["db-01"].(map[string]any)["env"] != "prod" {
		t.Fatalf("hostvars = %v", hv)
	}

	// A directory, with group_vars and host_vars (and files that aren't inventories).
	snaps = &fakeSnapshots{files: map[string]string{
		"inventory/prod/hosts":                "[web]\nweb-01\nweb-02\n",
		"inventory/prod/group_vars/web.yml":   "env: prod\n",
		"inventory/prod/host_vars/web-01.yml": "ansible_host: 10.0.0.5\n",
		"inventory/prod/README.md":            "# notes\n",
	}}
	rec = run(&jobs.InventorySync{InventoryID: "i4", Kind: store.InventoryAnsibleFile, Repository: "infra", Path: "inventory/prod", Runtime: jobs.RuntimeHost}, snaps, nil)
	if rec.status != store.ExecSucceeded {
		t.Fatalf("directory sync: %s (%s)\n%s", rec.status, rec.msg, rec.output(""))
	}
	inv = nil
	json.Unmarshal(rec.inventory, &inv)
	hv = inv["_meta"].(map[string]any)["hostvars"].(map[string]any)
	if hv["web-01"].(map[string]any)["ansible_host"] != "10.0.0.5" || hv["web-02"].(map[string]any)["env"] != "prod" {
		t.Fatalf("directory hostvars = %v", hv)
	}

	// A plugin config in an ansible-file directory is skipped, with a hint.
	snaps = &fakeSnapshots{files: map[string]string{
		"inventory/hosts":                 "[web]\nweb-01\n",
		"inventory/inventory.proxmox.yml": "plugin: community.proxmox.proxmox\nurl: https://pve.invalid:8006\n",
	}}
	rec = run(&jobs.InventorySync{InventoryID: "i5", Kind: store.InventoryAnsibleFile, Repository: "infra", Path: "inventory", Runtime: jobs.RuntimeHost}, snaps, nil)
	if out := rec.output(""); rec.status != store.ExecSucceeded ||
		!strings.Contains(out, "skipped inventory/inventory.proxmox.yml: it configures the inventory plugin community.proxmox.proxmox") ||
		!strings.Contains(out, "make this an ansible-plugin inventory with plugin community.proxmox.proxmox") {
		t.Fatalf("plugin config hint: %s\n%s", rec.status, out)
	}

	// A plugin whose collection isn't installed fails with a hint.
	rec = run(&jobs.InventorySync{InventoryID: "i6", Kind: store.InventoryAnsiblePlugin, Plugin: "acme.missing.thing",
		Config: "plugin: acme.missing.thing\n", Runtime: jobs.RuntimeHost}, nil, nil)
	if out := rec.output(""); rec.status != store.ExecFailed ||
		!strings.Contains(out, "the inventory plugin acme.missing.thing isn't available on this worker: install the acme.missing collection") {
		t.Fatalf("missing plugin hint: %s\n%s", rec.status, out)
	}

	// A plugin configured inline (the built-in generator needs no collection).
	cfg := "plugin: ansible.builtin.generator\nhosts:\n  name: \"{{ app }}-{{ env }}\"\nlayers:\n  app: [api]\n  env: [dev, prod]\n"
	rec = run(&jobs.InventorySync{InventoryID: "i2", Kind: store.InventoryAnsiblePlugin, Plugin: "ansible.builtin.generator", Config: cfg,
		Runtime: jobs.RuntimeHost, EnvCredentials: []string{"cloud"}}, nil,
		map[string]*workerapi.Credential{"cloud": {Name: "cloud", Type: store.CredentialGeneric, Secrets: map[string]string{"CLOUD_TOKEN": "t0k"}}})
	if rec.status != store.ExecSucceeded || !strings.Contains(string(rec.inventory), "api-prod") {
		t.Fatalf("plugin sync: %s (%s)\n%s\n%s", rec.status, rec.msg, rec.output(""), rec.inventory)
	}

	// A broken file fails the sync with Ansible's message.
	snaps = &fakeSnapshots{files: map[string]string{"bad.yml": "all: [not, an, inventory\n"}}
	rec = run(&jobs.InventorySync{InventoryID: "i3", Kind: store.InventoryAnsibleFile, Repository: "infra", Path: "bad.yml", Runtime: jobs.RuntimeHost}, snaps, nil)
	if rec.status != store.ExecFailed || rec.inventory != nil {
		t.Fatalf("broken file: %s %q", rec.status, rec.inventory)
	}
	_ = exec.ErrNotFound
}

func TestRepoCachePruneSkipsInUse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	r := &Runner{}
	r.SetRepoCache(t.TempDir())

	// Populate keepSnapshots stale entries plus the one we hold open.
	base := time.Now().Add(-24 * time.Hour)
	for i := range keepSnapshots {
		name := fmt.Sprintf("repo-stale-%02d", i)
		d := filepath.Join(r.repos.dir, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ".command-control-complete"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(i+1) * time.Minute)
		_ = os.Chtimes(d, mt, mt)
	}

	heldDir := filepath.Join(r.repos.dir, "repo-held")
	if err := os.MkdirAll(heldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(heldDir, ".command-control-complete"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out := newSink(ctx, newRecorder(), &masker{})
	defer out.close()

	x := &execution{
		r:         r,
		out:       out,
		snapshots: &fakeSnapshots{files: map[string]string{"site.yml": "- hosts: all\n"}},
		plan: &workerapi.Plan{
			ExecutionID: "01REPOHOLD",
			Repositories: map[string]workerapi.Repository{
				"held": {ID: "repo", Commit: "held"},
				"new":  {ID: "repo", Commit: "new"},
			},
		},
	}

	gotHeld, releaseHeld, err := x.repoDir(ctx, "held")
	if err != nil {
		t.Fatal(err)
	}
	// Make heldDir the oldest entry so prune would target it if not ref-counted.
	_ = os.Chtimes(gotHeld, base, base)

	_, releaseNew, err := x.repoDir(ctx, "new")
	if err != nil {
		t.Fatal(err)
	}
	defer releaseNew()

	if _, err := os.Stat(gotHeld); err != nil {
		t.Fatalf("in-use snapshot %q was pruned: %v", gotHeld, err)
	}

	releaseHeld()
	r.repos.prune("repo-new")
	if _, err := os.Stat(gotHeld); !os.IsNotExist(err) {
		t.Fatalf("released oldest snapshot %q still exists: %v", gotHeld, err)
	}

	r.repos.mu.Lock()
	locks := len(r.repos.locks)
	r.repos.mu.Unlock()
	if locks != 0 {
		t.Fatalf("repoCache.locks len = %d, want 0", locks)
	}
}
