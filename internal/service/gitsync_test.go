package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
)

// gitSource is a working repository to sync from.
type gitSource struct {
	t    *testing.T
	dir  string
	repo *git.Repository
}

func newGitSource(t *testing.T) *gitSource {
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	return &gitSource{t: t, dir: dir, repo: repo}
}

func (g *gitSource) write(name, content string) {
	p := filepath.Join(g.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gitSource) remove(name string) {
	if err := os.Remove(filepath.Join(g.dir, name)); err != nil {
		g.t.Fatal(err)
	}
}

func (g *gitSource) commit(msg string) string {
	wt, _ := g.repo.Worktree()
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		g.t.Fatal(err)
	}
	h, err := wt.Commit(msg, &git.CommitOptions{All: true, Author: &object.Signature{Name: "alice", When: time.Now()}})
	if err != nil {
		g.t.Fatal(err)
	}
	return h.String()
}

const deployJob = `apiVersion: command-control/v1
kind: Job
metadata:
  name: deploy
  description: Deploy the app
spec:
  targets: {inventory: lab}
  steps:
    - ansible: {playbook: playbooks/site.yml}
    - script: {path: scripts/check.sh}
`

const inventories = `apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab}
spec:
  nodes:
    - {name: lab-01, hostname: 10.0.0.1, tags: [lab]}
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  kind: ansible-file
  repository: infra
  path: inventory/hosts.ini
`

func TestRepositorySync(t *testing.T) {
	f := newFixture(t)
	d := f.withExecution(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})

	src := newGitSource(t)
	src.write(".command-control/jobs/deploy.yaml", deployJob)
	src.write(".command-control/inventories.yaml", inventories)
	src.write("playbooks/site.yml", "- hosts: all\n")
	src.write("scripts/check.sh", "#!/bin/sh\n")
	src.write("inventory/hosts.ini", "[web]\nweb-01\n")
	first := src.commit("first")

	_, _, err = f.svc.CreateRepository(editor, "web", RepositoryInput{Name: "infra", URL: src.dir})
	wantKind(t, err, KindForbidden)
	_, _, err = f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: "file:///etc"})
	if err != nil {
		t.Fatalf("local URLs are allowed in tests: %v", err)
	}
	if err := f.svc.DeleteRepository(pa, "web", "infra"); err != nil {
		t.Fatal(err)
	}
	repo, secret, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir})
	if err != nil || secret == "" || repo.Ref != "main" || repo.ResourceDir != ".command-control" || repo.SyncInterval != DefaultSyncInterval {
		t.Fatalf("CreateRepository = %+v, %q, %v", repo, secret, err)
	}

	// Jobs that use the repository can't run before it synced.
	_, err = f.svc.SyncRepository(viewer, "web", "infra")
	wantKind(t, err, KindForbidden)
	rec, err := f.svc.SyncRepository(editor, "web", "infra")
	if err != nil || rec.Status != store.SyncSucceeded || rec.Commit != first || rec.Author != "alice" {
		t.Fatalf("first sync = %+v, %v", rec, err)
	}
	if strings.Join(rec.Summary.Created, ",") != "Inventory/lab,Inventory/prod,Job/deploy" {
		t.Errorf("created = %v", rec.Summary.Created)
	}
	job, err := f.svc.GetJob(viewer, "web", "deploy")
	if err != nil || !job.Origin.FromGit() || job.Origin.Path != ".command-control/jobs/deploy.yaml" || job.Origin.Commit != first {
		t.Fatalf("job = %+v, %v", job, err)
	}
	if nodes, _ := f.svc.ListNodes(viewer, "web", "lab", ""); len(nodes) != 1 || nodes[0].Tags[0] != "lab" {
		t.Fatalf("lab nodes = %+v", nodes)
	}

	// Git resources are read-only (D-018).
	desc := "x"
	_, err = f.svc.UpdateJob(editor, "web", "deploy", JobUpdate{Description: &desc})
	wantKind(t, err, KindConflict)
	wantKind(t, f.svc.DeleteInventory(editor, "web", "lab"), KindConflict)
	_, err = f.svc.CreateNode(editor, "web", "lab", NodeInput{Name: "x", Hostname: "x"})
	wantKind(t, err, KindConflict)

	// The ansible-file inventory was queued for a sync on a worker.
	prod, _ := f.svc.GetInventory(viewer, "web", "prod")
	if prod.SyncStatus != store.InventorySyncQueued || prod.SyncExecutionID == "" || d.notified == 0 {
		t.Fatalf("prod sync = %+v", prod.Inventory)
	}
	sysEx, _ := f.store.GetExecution(context.Background(), prod.SyncExecutionID)
	if sysEx.Kind != store.KindSystem || sysEx.Repositories["infra"].Commit != first {
		t.Fatalf("system execution = %+v", sysEx)
	}
	// Its result becomes nodes.
	notes := f.svc.InventoryResult(context.Background(), sysEx, []byte(`{
		"_meta": {"hostvars": {
			"web-01": {"ansible_host": "10.0.1.1", "ansible_port": 2222, "env": "prod", "ports": [80, 443], "secret": {"__ansible_vault": "$ANSIBLE_VAULT;1.1"}},
			"bad host!": {}
		}},
		"all": {"children": ["ungrouped", "prod"]},
		"prod": {"children": ["web"]},
		"web": {"hosts": ["web-01", "bad host!"]}
	}`))
	nodes, _ := f.svc.ListNodes(viewer, "web", "prod", "")
	if len(nodes) != 1 || nodes[0].Hostname != "10.0.1.1" || *nodes[0].Port != 2222 || strings.Join(nodes[0].Tags, ",") != "prod,web" ||
		nodes[0].Attributes["env"] != "prod" || nodes[0].Attributes["ports"] != "[80,443]" || nodes[0].Attributes["secret"] != "" {
		t.Fatalf("mapped nodes = %+v", nodes)
	}
	if !strings.Contains(strings.Join(notes, "\n"), "skipped 1 hosts") {
		t.Errorf("notes = %v", notes)
	}
	if prod, _ = f.svc.GetInventory(viewer, "web", "prod"); prod.SyncStatus != store.InventorySyncSucceeded || prod.SyncedCommit != first {
		t.Fatalf("after result = %+v", prod.Inventory)
	}

	// Inventories made in the UI may read a directory; the path must exist.
	if _, err := f.svc.CreateInventory(editor, "web", InventoryInput{Name: "dir", Kind: store.InventoryAnsibleFile,
		Source: inventory.Source{Repository: "infra", Path: "./inventory/"}}); err != nil {
		t.Fatalf("directory source: %v", err)
	}
	if dir, _ := f.svc.GetInventory(viewer, "web", "dir"); dir.Source.Path != "inventory" {
		t.Errorf("stored path = %q", dir.Source.Path)
	}
	if err := f.svc.DeleteInventory(editor, "web", "dir"); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.CreateInventory(editor, "web", InventoryInput{Name: "nope", Kind: store.InventoryAnsibleFile,
		Source: inventory.Source{Repository: "infra", Path: "inventory/missing"}})
	if e := AsError(err); e.Kind != KindValidation || !hasDetail(e, "no file or directory inventory/missing") {
		t.Fatalf("missing path: %v", err)
	}

	// Running the job pins the repository commit (GIT-3).
	ex, err := f.svc.RunJob(editor, "web", "deploy", RunInput{})
	if err != nil || ex.Repositories[""].Commit != first || ex.Repositories["infra"].Commit != first {
		t.Fatalf("run = %+v, %v", ex.Repositories, err)
	}

	// A broken file fails the whole sync, and nothing changes (GIT-6).
	src.write(".command-control/jobs/deploy.yaml", strings.Replace(deployJob, "Deploy the app", "Deploy v2", 1))
	src.write(".command-control/broken.yaml", "apiVersion: command-control/v1\nkind: Job\nmetadata: {name: broken}\nspec:\n  stepz: []\n")
	second := src.commit("second")
	rec, err = f.svc.SyncRepository(editor, "web", "infra")
	if err != nil || rec.Status != store.SyncFailed || !strings.Contains(rec.Error, ".command-control/broken.yaml:5: field stepz not found") {
		t.Fatalf("broken sync = %+v, %v", rec, err)
	}
	if job, _ = f.svc.GetJob(viewer, "web", "deploy"); job.Description != "Deploy the app" {
		t.Fatal("a failed sync changed a job")
	}
	if r, _ := f.svc.GetRepository(viewer, "web", "infra"); r.LastCommit != first || r.LastSyncStatus != store.SyncFailed {
		t.Fatalf("after failure = %+v", r.Repository)
	}

	// Fixed: updated and deleted.
	src.remove(".command-control/broken.yaml")
	src.write(".command-control/inventories.yaml", strings.SplitN(inventories, "---", 2)[0])
	third := src.commit("third")
	rec, err = f.svc.SyncRepository(editor, "web", "infra")
	if err != nil || rec.Status != store.SyncSucceeded || rec.Commit != third || strings.Join(rec.Summary.Updated, ",") != "Job/deploy" ||
		strings.Join(rec.Summary.Deleted, ",") != "Inventory/prod" {
		t.Fatalf("third sync = %+v, %v", rec, err)
	}
	_ = second
	if job, _ = f.svc.GetJob(viewer, "web", "deploy"); job.Description != "Deploy v2" || job.Version != 2 {
		t.Fatalf("updated job = %+v", job.Job)
	}

	// A local resource with the same name is a conflict (GIT-12); so is a
	// detached one whose file is still there (GIT-11).
	if _, err := f.svc.DetachJob(editor, "web", "deploy"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateJob(editor, "web", "deploy", JobUpdate{Description: &desc}); err != nil {
		t.Fatalf("detached job is editable: %v", err)
	}
	src.write("README.md", "touch\n")
	src.commit("fourth")
	rec, _ = f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncFailed || !strings.Contains(rec.Error, "job deploy already exists locally") {
		t.Fatalf("conflict sync = %+v", rec)
	}
	if syncs, _ := f.svc.ListRepositorySyncs(viewer, "web", "infra", 10); len(syncs) != 4 {
		t.Fatalf("history = %d syncs", len(syncs))
	}

	// The repository is in use by its ansible inventories' jobs? Deleting it
	// removes what it defines.
	if err := f.svc.DeleteRepository(pa, "web", "infra"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetInventory(viewer, "web", "lab"); err == nil {
		t.Fatal("the repository's inventory survived it")
	}
	if _, err := f.svc.GetJob(viewer, "web", "deploy"); err != nil {
		t.Fatal("the detached job was deleted with the repository")
	}
}

func TestRepositoryValidation(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, editor, _, _ := f.projectWithRoles()
	mirrors, _ := gitsync.New(t.TempDir())
	f.svc.UseGit(mirrors, GitOptions{})
	_, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "x", URL: "/etc", Ref: "../main", SyncInterval: time.Second})
	e := AsError(err)
	if e.Kind != KindValidation || len(e.Details) != 3 {
		t.Fatalf("err = %+v", e)
	}
	// A local job must name the repository of a relative path.
	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "j", Spec: jobs.Spec{Targets: jobs.Targets{Inventory: "x"},
		Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: "site.yml"}}}}})
	if e := AsError(err); e.Kind != KindValidation || !strings.Contains(e.Error(), "name the repository") && !hasDetail(e, "name the repository") {
		t.Fatalf("err = %+v", e)
	}
}

func hasDetail(e *Error, substr string) bool {
	for _, d := range e.Details {
		if strings.Contains(d.Message, substr) {
			return true
		}
	}
	return false
}

func TestRepositoryWebhook(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, _, _, _ := f.projectWithRoles()
	mirrors, _ := gitsync.New(t.TempDir())
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})
	src := newGitSource(t)
	src.write(".command-control/jobs/deploy.yaml", strings.Replace(deployJob, "inventory: lab", "inventory: lab", 1))
	src.write(".command-control/inventories.yaml", strings.SplitN(inventories, "---", 2)[0])
	src.write("playbooks/site.yml", "- hosts: all\n")
	src.write("scripts/check.sh", "#!/bin/sh\n")
	src.commit("first")
	repo, secret, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir})
	if err != nil {
		t.Fatal(err)
	}
	old := webhookDebounce
	webhookDebounce = 50 * time.Millisecond
	t.Cleanup(func() { webhookDebounce = old })

	body := []byte(`{"ref":"refs/heads/main"}`)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))
	ctx := context.Background()
	for _, c := range []struct {
		name string
		h    http.Header
		body []byte
		want int
	}{
		{"no signature", http.Header{}, body, http.StatusUnauthorized},
		{"bad signature", http.Header{"X-Hub-Signature-256": {"sha256=00"}}, body, http.StatusUnauthorized},
		{"gitlab token", http.Header{"X-Gitlab-Token": {secret}}, []byte(`{"ref":"refs/heads/other"}`), http.StatusAccepted},
		{"gitea", http.Header{"X-Gitea-Signature": {sig}}, body, http.StatusAccepted},
		{"github", http.Header{"X-Hub-Signature-256": {"sha256=" + sig}}, body, http.StatusAccepted},
	} {
		if res := f.svc.RepositoryWebhook(ctx, repo.ID, c.h, c.body); res.Status != c.want {
			t.Errorf("%s: %d %s", c.name, res.Status, res.Message)
		}
	}
	if res := f.svc.RepositoryWebhook(ctx, "nope", nil, body); res.Status != http.StatusNotFound {
		t.Errorf("unknown repository: %d", res.Status)
	}
	// The two accepted pushes become one sync.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if syncs, _ := f.store.ListRepositorySyncs(ctx, repo.ID, 10); len(syncs) > 0 {
			time.Sleep(200 * time.Millisecond)
			syncs, _ = f.store.ListRepositorySyncs(ctx, repo.ID, 10)
			if len(syncs) != 1 || syncs[0].Trigger != SyncWebhook || syncs[0].Status != store.SyncSucceeded {
				t.Fatalf("syncs = %+v", syncs)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("the webhook didn't sync")
}

// Inventory plugins mark API values unsafe; ansible-inventory wraps them.
func TestMapAnsibleInventoryUnwrapsUnsafe(t *testing.T) {
	nodes, _, err := mapAnsibleInventory([]byte(`{
		"_meta": {"hostvars": {
			"lb-1": {"ansible_host": {"__ansible_unsafe": "192.168.1.20"}, "proxmox_status": {"__ansible_unsafe": "running"},
				"proxmox_tags_parsed": [{"__ansible_unsafe": "lb"}], "proxmox_net0": {"bridge": {"__ansible_unsafe": "vmbr0"}}, "proxmox_vmid": 103},
			"odd": {"ansible_host": ["10.0.0.1", "10.0.0.2"]}
		}},
		"all": {"children": ["proxmox_nodes"]},
		"proxmox_nodes": {"hosts": ["lb-1", "odd"]}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]store.NewNode{}
	for _, n := range nodes {
		byName[n.Name] = n
	}
	lb := byName["lb-1"]
	if lb.Hostname != "192.168.1.20" || lb.Attributes["proxmox_status"] != "running" || lb.Attributes["proxmox_tags_parsed"] != `["lb"]` ||
		lb.Attributes["proxmox_net0"] != `{"bridge":"vmbr0"}` || lb.Attributes["proxmox_vmid"] != "103" {
		t.Fatalf("lb-1 = %+v", lb)
	}
	// A host address that isn't a plain value is ignored, not turned into text.
	if odd := byName["odd"]; odd.Hostname != "odd" {
		t.Fatalf("odd hostname = %q", odd.Hostname)
	}
}

const gitTriggerJobs = `apiVersion: command-control/v1
kind: Job
metadata: {name: build}
spec:
  targets: {inventory: lab}
  steps: [{id: build, command: "echo ::set-output version=1"}]
  outputs: {version: "${steps.build.outputs.version}"}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: ship}
spec:
  options: [{name: version, required: true}]
  targets: {inventory: lab}
  steps: [{command: "echo ${option.version}"}]
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab}
spec:
  nodes: [{name: lab-01, hostname: 10.0.0.1}]
`

const triggerDocs = `apiVersion: command-control/v1
kind: Schedule
metadata: {name: nightly}
spec: {job: build, cron: "0 3 * * *", timezone: Europe/Berlin}
---
apiVersion: command-control/v1
kind: Webhook
metadata: {name: on-push}
spec:
  job: ship
  auth: {type: hmac-sha256, credential: hook-secret}
  options: {version: "${payload.after}"}
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: build-then-ship}
spec: {from: build, to: ship, options: {version: "${parent.outputs.version}"}}
`

func TestRepositorySyncTriggers(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})
	src := newGitSource(t)
	src.write(".command-control/jobs.yaml", gitTriggerJobs)
	src.write(".command-control/triggers.yaml", strings.Replace(triggerDocs, "to: ship", "to: nope", 1))
	src.commit("first")

	if _, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir}); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncFailed || !strings.Contains(rec.Error, "no credential named hook-secret") || !strings.Contains(rec.Error, "spec.to: no job named nope") {
		t.Fatalf("sync = %+v", rec)
	}

	if _, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "hook-secret", Type: store.CredentialGeneric, Secrets: map[string]string{"SECRET": "s3"}}); err != nil {
		t.Fatal(err)
	}
	src.write(".command-control/triggers.yaml", triggerDocs)
	src.commit("fix")
	rec, _ = f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncSucceeded || len(rec.Summary.Created) != 6 {
		t.Fatalf("sync = %+v", rec)
	}
	trig, err := f.svc.ListJobTriggers(viewer, "web", "build")
	if err != nil || len(trig.Schedules) != 1 || len(trig.ChainsFrom) != 1 || trig.Schedules[0].OriginRepository != "infra" {
		t.Fatalf("build triggers = %+v %v", trig, err)
	}
	wv, err := f.svc.GetWebhook(viewer, "web", "on-push")
	if err != nil || wv.Spec.Auth.Credential != "hook-secret" || wv.OriginRepository != "infra" {
		t.Fatalf("webhook = %+v %v", wv, err)
	}
	if _, err := f.svc.UpdateSchedule(editor, "web", "nightly", ScheduleInput{}); AsError(err).Code != "read_only" {
		t.Fatalf("update a Git schedule: %v", err)
	}

	// The webhook works with the credential's secret, and keeps its URL
	// across syncs.
	body := `{"after":"v9"}`
	mac := hmac.New(sha256.New, []byte("s3"))
	mac.Write([]byte(body))
	token := strings.TrimPrefix(wv.Path, "/api/v1/hooks/")
	res := f.svc.HandleHook(context.Background(), token, http.Header{"X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(mac.Sum(nil))}}, nil, []byte(body))
	if res.Status != http.StatusAccepted {
		t.Fatalf("hook = %+v", res)
	}

	src.write(".command-control/triggers.yaml", strings.Replace(triggerDocs, `"0 3 * * *"`, `"0 4 * * *"`, 1))
	src.commit("later")
	rec, _ = f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncSucceeded || len(rec.Summary.Updated) != 1 || rec.Summary.Updated[0] != "Schedule/nightly" {
		t.Fatalf("update sync = %+v", rec)
	}
	if again, _ := f.svc.GetWebhook(viewer, "web", "on-push"); again.Path != wv.Path {
		t.Fatal("the webhook's URL changed")
	}

	// A chain rule that would close a cycle, and a removed file.
	src.write(".command-control/back.yaml", `apiVersion: command-control/v1
kind: ChainRule
metadata: {name: zz-back}
spec: {from: ship, to: build}
`)
	src.commit("cycle")
	rec, _ = f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncFailed || !strings.Contains(rec.Error, "cycle: ship → build → ship") {
		t.Fatalf("cycle sync = %+v", rec)
	}
	src.remove(".command-control/back.yaml")
	src.remove(".command-control/triggers.yaml")
	src.commit("remove")
	rec, _ = f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncSucceeded || len(rec.Summary.Deleted) != 3 {
		t.Fatalf("remove sync = %+v", rec)
	}
}

const readableDocs = `apiVersion: command-control/v1
kind: Job
metadata: {name: Build app}
spec:
  targets: {inventory: Lab (EU)}
  steps: [{id: build, command: "echo ::set-output version=1"}]
  outputs: {version: "${steps.build.outputs.version}"}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: Ship it}
spec:
  options: [{name: version, required: true}]
  targets: {inventory: Lab (EU)}
  steps: [{command: "echo ${option.version}"}]
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: Lab (EU)}
spec:
  nodes: [{name: lab-01, hostname: 10.0.0.1}]
---
apiVersion: command-control/v1
kind: Schedule
metadata: {name: Nightly build}
spec: {job: Build app, cron: "0 3 * * *"}
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: Build then ship}
spec: {from: Build app, to: Ship it, options: {version: "${parent.outputs.version}"}}
`

// Readable names work in repositories, and a name whose case changed
// renames the resource instead of replacing it (D-104).
func TestRepositorySyncReadableNames(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})
	src := newGitSource(t)
	src.write(".command-control/all.yaml", readableDocs)
	src.commit("first")
	if _, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "Infra repo", URL: src.dir}); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.svc.SyncRepository(editor, "web", "Infra repo")
	if rec.Status != store.SyncSucceeded || len(rec.Summary.Created) != 5 {
		t.Fatalf("sync = %+v", rec)
	}
	job, _ := f.svc.GetJob(viewer, "web", "Build app")
	sch, _ := f.svc.GetSchedule(viewer, "web", "Nightly build")

	renamed := strings.NewReplacer("Build app", "build app", "Nightly build", "nightly build", "Lab (EU)", "lab (eu)").Replace(readableDocs)
	src.write(".command-control/all.yaml", renamed)
	src.commit("lowercase")
	rec, _ = f.svc.SyncRepository(editor, "web", "Infra repo")
	if rec.Status != store.SyncSucceeded || len(rec.Summary.Created) != 0 || len(rec.Summary.Deleted) != 0 || len(rec.Summary.Updated) < 3 {
		t.Fatalf("rename sync = %+v", rec)
	}
	if j, err := f.svc.GetJob(viewer, "web", "build app"); err != nil || j.ID != job.ID || j.Name != "build app" {
		t.Fatalf("renamed job = %s %q (%v), want id %s", j.ID, j.Name, err, job.ID)
	}
	if s, err := f.svc.GetSchedule(viewer, "web", "nightly build"); err != nil || s.ID != sch.ID || s.Name != "nightly build" {
		t.Fatalf("renamed schedule = %+v (%v)", s, err)
	}

	// Two names that differ only in case are the same name.
	src.write(".command-control/more.yaml", strings.Replace(strings.SplitN(renamed, "---", 2)[0], "build app", "BUILD APP", 1))
	src.commit("duplicate")
	rec, _ = f.svc.SyncRepository(editor, "web", "Infra repo")
	if rec.Status != store.SyncFailed || !strings.Contains(rec.Error, "also defined") {
		t.Fatalf("duplicate sync = %+v", rec)
	}
}

// Syncs without a user (interval, webhook, a job's sync step) resolve the
// credentials an inventory references: the repository was authorized
// when it was added, not on each sync.
func TestRepositorySyncWithoutUserResolvesCredentials(t *testing.T) {
	f := newFixture(t)
	_, pa, _, _, _ := f.projectWithRoles()
	mirrors, _ := gitsync.New(t.TempDir())
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})
	key, _ := sshKey(t, "")
	for _, name := range []string{"deploy", "root"} {
		in := CredentialInput{Name: name, Type: store.CredentialSSHKey, Fields: map[string]string{"username": name}, Secrets: map[string]string{"private_key": key}}
		if _, err := f.svc.CreateCredential(pa, "web", in); err != nil {
			t.Fatal(err)
		}
	}
	src := newGitSource(t)
	src.write(".command-control/inventory.yaml", `apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab}
spec:
  default_credential: deploy
  nodes:
    - {name: lab-01, hostname: 10.0.0.1, credential: root}
`)
	src.commit("first")
	repo, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir, SyncInterval: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f.svc.SyncDueRepositories(ctx, map[string]time.Time{})
	syncs, err := f.store.ListRepositorySyncs(ctx, repo.ID, 10)
	if err != nil || len(syncs) != 1 || syncs[0].Status != store.SyncSucceeded {
		t.Fatalf("syncs = %+v %v", syncs, err)
	}
	inv, err := f.svc.GetInventory(pa, "web", "lab")
	if err != nil || inv.DefaultCredential != "deploy" {
		t.Fatalf("inventory = %+v %v", inv, err)
	}
}

func TestRepositoryRejectsPlaintextHTTP(t *testing.T) {
	f := newFixture(t)
	_, pa, _, _, _ := f.projectWithRoles()
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{})
	_, _, err = f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "plain", URL: "http://example.com/repo.git"})
	wantKind(t, err, KindValidation)
}

func TestGitSyncFailuresMetric(t *testing.T) {
	f := newFixture(t)
	reg := prometheus.NewRegistry()
	f.svc.UseMetrics(reg)
	_, pa, editor, _, _ := f.projectWithRoles()
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})
	if _, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "broken", URL: filepath.Join(t.TempDir(), "does-not-exist")}); err != nil {
		t.Fatal(err)
	}
	rec, err := f.svc.SyncRepository(editor, "web", "broken")
	if err != nil || rec.Status != store.SyncFailed {
		t.Fatalf("sync = %+v, %v", rec, err)
	}
	if v := testutil.ToFloat64(f.svc.gitSyncFailures); v != 1 {
		t.Fatalf("git_sync_failures_total = %v, want 1", v)
	}
}

func TestHAMirrorCatchUpStaleSyncGuardAndProjectCleanup(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	admin, pa, editor, _, _ := f.projectWithRoles()
	ctx := context.Background()

	src := newGitSource(t)
	src.write(".command-control/inv.yaml", `apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab}
spec:
  kind: ansible-file
  repository: infra
  path: hosts
`)
	src.write("hosts", "[web]\nweb-01 ansible_host=10.0.0.1\n")
	commit := src.commit("init")

	mirrorsA, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrorsA, GitOptions{AllowLocalURLs: true})
	repo, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := f.svc.SyncRepository(editor, "web", "infra")
	if err != nil || rec.Status != store.SyncSucceeded {
		t.Fatalf("sync = %+v, %v", rec, err)
	}

	// Simulate a second HA server with an empty local mirror directory fetching on miss.
	mirrorsB, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrorsB, GitOptions{AllowLocalURLs: true})
	snapPath, err := f.svc.SnapshotRepository(ctx, repo.ID, commit)
	if err != nil {
		t.Fatalf("SnapshotRepository on cold replica: %v", err)
	}
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("snapshot missing: %v", err)
	}

	// Stale InventoryResult (SyncExecutionID superseded) must be ignored.
	inv, err := f.svc.GetInventory(pa, "web", "lab")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.store.UpdateInventorySync(ctx, inv.ID, store.InventorySync{
		Status: store.InventorySyncQueued, At: store.Now(), ExecutionID: "01NEWERSYNC000000000000000",
	})
	rawSpec, _ := json.Marshal(jobs.Spec{InventorySync: &jobs.InventorySync{InventoryID: inv.ID, Kind: store.InventoryAnsibleFile}})
	notes := f.svc.InventoryResult(ctx, store.Execution{ID: "01OLDERSYNC000000000000000", Spec: rawSpec}, []byte(`{"all":{"hosts":["stale-host"]}}`))
	if len(notes) == 0 || !strings.Contains(notes[0], "ignoring stale sync result") {
		t.Fatalf("stale InventoryResult notes = %v", notes)
	}
	if got, _ := f.store.ListNodes(ctx, inv.ID); len(got) != 0 {
		t.Fatalf("stale sync wrote nodes: %+v", got)
	}

	// DeleteProject removes both execution logs (via Shared logstore) and git mirrors.
	sharedLogs := logstore.NewShared(f.store, nil, "")
	f.svc.UseExecution(&fakeDispatcher{}, sharedLogs, logstore.NewHub())
	proj, _ := f.store.GetProjectByName(ctx, "web")
	ex, err := f.store.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: proj.ID, Kind: store.KindAdhoc, JobName: "ad-hoc", Spec: []byte(`{}`), Trigger: "adhoc",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.store.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", store.Now())
	if err := sharedLogs.Append(ctx, ex.ID, []logstore.Chunk{{Seq: 1, Time: store.Now(), Stream: logstore.Stdout, Data: "hi\n"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteProject(admin, "web"); err != nil {
		t.Fatal(err)
	}
	if chunks, err := f.store.ReadLogChunks(ctx, ex.ID, 0, 10); err != nil || len(chunks) != 0 {
		t.Fatalf("project log chunks survived DeleteProject: %+v, %v", chunks, err)
	}
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("project mirror snapshot survived DeleteProject: %v", err)
	}
}
