package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/samkirsch10/command-control/pkg/client"
)

func gitRepo(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	wt, _ := repo.Worktree()
	wt.AddWithOptions(&git.AddOptions{All: true})
	if _, err := wt.Commit("init", &git.CommitOptions{Author: &object.Signature{Name: "a", When: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRepositoriesAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	if r, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectRequest{Name: "web"}); r.StatusCode() != http.StatusCreated {
		t.Fatalf("project: %d", r.StatusCode())
	}
	dir := gitRepo(t, map[string]string{
		".command-control/inventory.yaml": "apiVersion: command-control/v1\nkind: Inventory\nmetadata: {name: lab}\nspec:\n  nodes: [{name: lab-01, hostname: 10.0.0.1}]\n",
		".command-control/job.yaml": "apiVersion: command-control/v1\nkind: Job\nmetadata: {name: ping}\nspec:\n  targets: {inventory: lab}\n" +
			"  worker_selector: {zone: lab}\n  steps:\n    - command: uptime\n",
		"inventory/hosts.ini": "[web]\nweb-01\n",
	})
	interval := "0"
	created, err := admin.CreateRepositoryWithResponse(ctx, "web", client.CreateRepositoryRequest{Name: "infra", Url: dir, SyncInterval: &interval})
	if err != nil || created.StatusCode() != http.StatusCreated || created.JSON201.WebhookSecret == "" ||
		!strings.HasSuffix(*created.JSON201.Repository.WebhookUrl, "/repositories/"+created.JSON201.Repository.Id+"/sync-hook") {
		t.Fatalf("create: %v %d %s", err, created.StatusCode(), created.Body)
	}
	if created.JSON201.Repository.SyncInterval != "0s" {
		t.Errorf("sync_interval = %q, want 0s (off)", created.JSON201.Repository.SyncInterval)
	}
	sync, _ := admin.SyncRepositoryWithResponse(ctx, "web", "infra", nil)
	if sync.StatusCode() != http.StatusOK || sync.JSON200.Status != "succeeded" || len(*sync.JSON200.Created) != 2 {
		t.Fatalf("sync: %d %s", sync.StatusCode(), sync.Body)
	}
	job, _ := admin.GetJobWithResponse(ctx, "web", "ping")
	if job.JSON200 == nil || job.JSON200.Origin == nil || job.JSON200.Origin.Repository != "infra" || job.JSON200.Origin.Path != ".command-control/job.yaml" ||
		job.JSON200.Spec.WorkerSelector == nil || (*job.JSON200.Spec.WorkerSelector)["zone"] != "lab" {
		t.Fatalf("job: %s", job.Body)
	}
	desc := "x"
	if r, _ := admin.UpdateJobWithResponse(ctx, "web", "ping", client.UpdateJobRequest{Description: &desc}); r.StatusCode() != http.StatusConflict ||
		!strings.Contains(string(r.Body), "read_only") {
		t.Fatalf("update a git job: %d %s", r.StatusCode(), r.Body)
	}
	if r, _ := admin.DetachJobWithResponse(ctx, "web", "ping"); r.StatusCode() != http.StatusOK || r.JSON200.Origin != nil {
		t.Fatalf("detach: %d %s", r.StatusCode(), r.Body)
	}

	// An ansible-file inventory created through the API, refreshed on demand.
	kind := client.InventoryKind("ansible-file")
	repoName, path := "infra", "inventory/hosts.ini"
	inv, _ := admin.CreateInventoryWithResponse(ctx, "web", client.CreateInventoryRequest{Name: "prod", Kind: &kind,
		Source: &client.InventorySource{Repository: &repoName, Path: &path}})
	if inv.StatusCode() != http.StatusCreated || inv.JSON201.Kind != "ansible-file" || inv.JSON201.Source == nil ||
		inv.JSON201.Source.Runtime == nil || *inv.JSON201.Source.Runtime != "auto" {
		t.Fatalf("create inventory: %d %s", inv.StatusCode(), inv.Body)
	}
	refresh, _ := admin.RefreshInventoryWithResponse(ctx, "web", "prod")
	if refresh.StatusCode() != http.StatusAccepted || refresh.JSON202.Kind != "system" || *refresh.JSON202.Job != "inventory/prod" {
		t.Fatalf("refresh: %d %s", refresh.StatusCode(), refresh.Body)
	}
	// The embedded worker may already have picked it up.
	if got, _ := admin.GetInventoryWithResponse(ctx, "web", "prod"); got.JSON200.Sync == nil || got.JSON200.Sync.Execution == nil || *got.JSON200.Sync.Execution != refresh.JSON202.Id {
		t.Fatalf("sync state: %s", got.Body)
	}
	if r, _ := admin.ListRepositorySyncsWithResponse(ctx, "web", "infra", nil); r.StatusCode() != http.StatusOK || len(r.JSON200.Items) != 1 {
		t.Fatalf("syncs: %d %s", r.StatusCode(), r.Body)
	}
	if r, _ := admin.RotateWebhookSecretWithResponse(ctx, "web", "infra"); r.StatusCode() != http.StatusOK || r.JSON200.WebhookSecret == created.JSON201.WebhookSecret {
		t.Fatalf("rotate: %d", r.StatusCode())
	}
	if r, _ := admin.DeleteRepositoryWithResponse(ctx, "web", "infra"); r.StatusCode() != http.StatusConflict || !strings.Contains(string(r.Body), "inventory prod") {
		t.Fatalf("delete a repository in use: %d %s", r.StatusCode(), r.Body)
	}
}
