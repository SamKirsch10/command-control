package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testAudit(t *testing.T, s store.Store) {
	ctx := context.Background()
	old := time.Now().Add(-48 * time.Hour)
	events := []store.AuditEvent{
		{At: old, ActorName: "alice", ActorType: store.ActorUser, Action: "job.create", ResourceType: "job", ResourceName: "deploy", ProjectName: "web"},
		{ActorName: "alice", ActorType: store.ActorUser, Action: "job.update", ResourceType: "job", ResourceName: "deploy", ProjectName: "web",
			SourceIP: "10.0.0.1", Details: map[string]any{"version": 2}},
		{ActorName: "bob", ActorType: store.ActorToken, Action: "credential.use", ResourceType: "credential", ResourceName: "key", ProjectName: "db"},
		{ActorName: "command-control", ActorType: store.ActorSystem, Action: "jobs.updated"},
	}
	for _, e := range events {
		if err := s.CreateAuditEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.ListAuditEvents(ctx, store.AuditFilter{})
	if err != nil || len(all) != 4 || all[0].Action != "jobs.updated" {
		t.Fatalf("all = %+v %v", all, err)
	}
	if all[2].SourceIP != "10.0.0.1" || all[2].Details["version"] != float64(2) {
		t.Fatalf("details = %+v", all[2])
	}
	count := func(f store.AuditFilter) int {
		t.Helper()
		got, err := s.ListAuditEvents(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	if n := count(store.AuditFilter{Actor: "alice"}); n != 2 {
		t.Errorf("by actor = %d", n)
	}
	// "job" is a prefix of job.*, but not of jobs.updated.
	if n := count(store.AuditFilter{Action: "job"}); n != 2 {
		t.Errorf("by action prefix = %d", n)
	}
	if n := count(store.AuditFilter{Action: "job.update"}); n != 1 {
		t.Errorf("by action = %d", n)
	}
	if n := count(store.AuditFilter{Project: "db", Resource: "key"}); n != 1 {
		t.Errorf("by project and resource = %d", n)
	}
	page, _ := s.ListAuditEvents(ctx, store.AuditFilter{Limit: 2})
	if rest := count(store.AuditFilter{Before: page[1].ID}); len(page) != 2 || rest != 2 {
		t.Errorf("paging: %d then %d", len(page), rest)
	}
	n, err := s.DeleteAuditEventsBefore(ctx, time.Now().Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("retention deleted %d, %v", n, err)
	}
}
