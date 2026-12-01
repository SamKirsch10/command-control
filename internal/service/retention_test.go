package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestPruneExecutions(t *testing.T) {
	f := newFixture(t)
	admin, pa, _, _, _ := f.projectWithRoles()
	f.withExecution(t)
	ctx := context.Background()
	p, _ := f.store.GetProjectByName(ctx, "web")
	mk := func(finished time.Time) string {
		ex, _ := f.store.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "ad-hoc",
			Spec: json.RawMessage(`{}`), Trigger: "adhoc"})
		_ = f.svc.logs.Append(ctx, ex.ID, []logstore.Chunk{{Seq: 1, Time: time.Now(), Stream: logstore.Stdout, Data: "hi\n"}})
		if _, err := f.store.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", finished); err != nil {
			t.Fatal(err)
		}
		return ex.ID
	}
	old := mk(time.Now().Add(-10 * 24 * time.Hour))
	keep := mk(time.Now())

	// Off by default: nothing is deleted.
	if n, err := f.svc.PruneExecutions(ctx); n != 0 || err != nil {
		t.Fatalf("pruned %d with no settings (%v)", n, err)
	}
	wantKind(t, f.svc.SetRetention(pa, RetentionSettings{ExecutionDays: 7}), KindForbidden)
	wantKind(t, f.svc.SetRetention(admin, RetentionSettings{ExecutionDays: -1}), KindValidation)
	if err := f.svc.SetRetention(admin, RetentionSettings{ExecutionDays: 7}); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.svc.GetRetention(admin); r.ExecutionDays != 7 {
		t.Fatalf("settings = %+v", r)
	}
	if n, err := f.svc.PruneExecutions(ctx); n != 1 || err != nil {
		t.Fatalf("pruned %d (%v)", n, err)
	}
	if _, err := f.store.GetExecution(ctx, old); err == nil {
		t.Fatal("the old execution survived")
	}
	if chunks, _, _ := f.svc.logs.Read(ctx, old, 0, 10); len(chunks) != 0 {
		t.Fatal("its output survived")
	}
	if _, err := f.store.GetExecution(ctx, keep); err != nil {
		t.Fatal("the recent execution was deleted")
	}
	if ev, _, _ := f.svc.ListAuditEvents(admin, AuditFilter{Action: "executions.prune"}); len(ev) != 1 || ev[0].Details["deleted"] != float64(1) {
		t.Fatalf("audit = %+v", ev)
	}
}
