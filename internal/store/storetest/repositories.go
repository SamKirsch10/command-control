package storetest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testRepositories(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	cred, err := s.CreateCredential(ctx, store.NewCredential{ID: store.NewID(), ProjectID: p.ID, Name: "git", Type: store.CredentialGit, SecretData: "x"})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.CreateRepository(ctx, store.NewRepository{
		ID: store.NewID(), ProjectID: p.ID, Name: "infra", URL: "https://git.example.com/infra.git", Ref: "main",
		CredentialID: &cred.ID, ResourceDir: ".command-control", SyncInterval: 5 * time.Minute, WebhookSecret: "sealed",
	})
	if err != nil || r.SyncInterval != 5*time.Minute || r.LastSyncAt != nil || r.LastCommit != "" {
		t.Fatalf("CreateRepository = %+v, %v", r, err)
	}
	_, err = s.CreateRepository(ctx, store.NewRepository{ID: store.NewID(), ProjectID: p.ID, Name: "infra", URL: "x", Ref: "main"})
	wantErr(t, err, store.ErrConflict, "duplicate repository name")
	if n, _ := s.CountCredentialReferences(ctx, cred.ID); n != 1 {
		t.Errorf("credential references = %d, want 1 (the repository)", n)
	}

	r.Ref, r.SyncInterval = "release", time.Hour
	if r, err = s.UpdateRepository(ctx, r); err != nil || r.Ref != "release" || r.SyncInterval != time.Hour {
		t.Fatalf("UpdateRepository = %+v, %v", r, err)
	}

	at := store.Now()
	ok := store.RepositorySync{RepositoryID: r.ID, Trigger: "manual", Status: store.SyncSucceeded, Commit: "abc123", Author: "alice",
		Summary: store.SyncSummary{Created: []string{"Job/deploy"}}, StartedAt: at, FinishedAt: at}
	if err := s.RecordRepositorySync(ctx, ok); err != nil {
		t.Fatal(err)
	}
	failed := store.RepositorySync{RepositoryID: r.ID, Trigger: "interval", Status: store.SyncFailed, Commit: "def456", PreviousCommit: "abc123",
		Error: "jobs/x.yaml:3: unknown field", StartedAt: at.Add(time.Second), FinishedAt: at.Add(time.Second)}
	if err := s.RecordRepositorySync(ctx, failed); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetRepositoryByName(ctx, p.ID, "infra")
	if got.LastCommit != "abc123" || got.LastSyncStatus != store.SyncFailed || got.LastSyncError == "" || got.LastSyncAt == nil {
		t.Fatalf("after syncs = %+v (a failed sync keeps the last good commit)", got)
	}
	syncs, err := s.ListRepositorySyncs(ctx, r.ID, 10)
	if err != nil || len(syncs) != 2 || syncs[0].Status != store.SyncFailed || syncs[1].Summary.Created[0] != "Job/deploy" {
		t.Fatalf("ListRepositorySyncs = %+v, %v", syncs, err)
	}
	if all, _ := s.ListAllRepositories(ctx); len(all) != 1 {
		t.Fatalf("ListAllRepositories = %d", len(all))
	}

	// Resources defined in the repository.
	origin := store.Origin{RepositoryID: &r.ID, Path: ".command-control/jobs/deploy.yaml", Commit: "abc123"}
	j, err := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Spec: json.RawMessage(`{}`), Origin: origin})
	if err != nil || !j.Origin.FromGit() || j.Origin.Path != origin.Path {
		t.Fatalf("CreateJob with origin = %+v, %v", j, err)
	}
	j.Origin.Commit = "def456"
	if j, _ = s.UpdateJob(ctx, j); j.Origin.Commit != "def456" {
		t.Fatalf("UpdateJob origin = %+v", j.Origin)
	}
	if _, err := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "local", Spec: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if js, _ := s.ListJobsByOrigin(ctx, r.ID); len(js) != 1 || js[0].Name != "deploy" {
		t.Fatalf("ListJobsByOrigin = %+v", js)
	}
	src := json.RawMessage(`{"repository":"infra","path":"inventory/hosts.ini"}`)
	inv, err := s.CreateInventory(ctx, store.NewInventory{ProjectID: p.ID, Name: "prod", Kind: store.InventoryAnsibleFile,
		HostKeyPolicy: store.HostKeyTOFU, DefaultPort: 22, Origin: origin, Source: src})
	if err != nil || inv.Kind != store.InventoryAnsibleFile || !inv.Origin.FromGit() {
		t.Fatalf("CreateInventory = %+v, %v", inv, err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(inv.Source, &decoded); err != nil || decoded["path"] != "inventory/hosts.ini" {
		t.Fatalf("source = %s (%v)", inv.Source, err)
	}
	if err := s.UpdateInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncSucceeded, At: at, Commit: "abc123", ExecutionID: "e1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateInventorySync(ctx, inv.ID, store.InventorySync{Status: store.InventorySyncFailed, Error: "boom", At: at}); err != nil {
		t.Fatal(err)
	}
	inv, _ = s.GetInventory(ctx, inv.ID)
	if inv.SyncStatus != store.InventorySyncFailed || inv.SyncError != "boom" || inv.SyncedCommit != "abc123" || inv.SyncExecutionID != "e1" {
		t.Fatalf("sync state = %+v (empty commit/execution keep the previous)", inv)
	}
	if invs, _ := s.ListAllInventories(ctx, store.InventoryAnsibleFile); len(invs) != 1 {
		t.Fatalf("ListAllInventories = %d", len(invs))
	}
	if invs, _ := s.ListInventoriesByOrigin(ctx, r.ID); len(invs) != 1 {
		t.Fatalf("ListInventoriesByOrigin = %d", len(invs))
	}
	if _, err := s.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: "web-01", Hostname: "h"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteInventoryNodes(ctx, inv.ID); err != nil {
		t.Fatal(err)
	}
	if nodes, _ := s.ListNodes(ctx, inv.ID); len(nodes) != 0 {
		t.Fatalf("nodes left: %d", len(nodes))
	}

	// Executions pin repository commits.
	ex, err := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: "system", Spec: json.RawMessage(`{}`), Trigger: "sync",
		Repositories: map[string]store.PinnedRepository{"infra": {ID: r.ID, Commit: "abc123"}}})
	if err != nil || ex.Repositories["infra"].Commit != "abc123" {
		t.Fatalf("pinned repositories = %+v, %v", ex.Repositories, err)
	}

	// Deleting the repository deletes what it defined.
	if err := s.DeleteRepository(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if js, _ := s.ListJobs(ctx, p.ID); len(js) != 1 || js[0].Name != "local" {
		t.Fatalf("jobs after deleting the repository = %+v", js)
	}
	if _, err := s.GetInventory(ctx, inv.ID); err == nil {
		t.Fatal("repository-defined inventory survived its repository")
	}
}
