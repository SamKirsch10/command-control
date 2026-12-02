package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testStepChildren(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	mk := func(parent *string, step *int) store.Execution {
		t.Helper()
		ex, err := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindJob, JobName: "j",
			Spec: json.RawMessage(`{}`), Trigger: "step", ParentExecutionID: parent, ParentStep: step,
			Repositories: map[string]store.PinnedRepository{"infra": {ID: "r1", Commit: "old"}}})
		if err != nil {
			t.Fatal(err)
		}
		return ex
	}
	parent := mk(nil, nil)
	if _, err := s.GetStepChild(ctx, parent.ID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no child yet: %v", err)
	}
	zero, two := 0, 2
	c0 := mk(&parent.ID, &zero)
	c2 := mk(&parent.ID, &two)
	mk(&parent.ID, nil) // a chained run, not a step's
	if got, err := s.GetStepChild(ctx, parent.ID, 0); err != nil || got.ID != c0.ID || got.ParentStep == nil || *got.ParentStep != 0 {
		t.Fatalf("step 0 child = %+v, %v", got, err)
	}
	if active, _ := s.ListActiveStepChildren(ctx, parent.ID); len(active) != 2 {
		t.Fatalf("active step children = %d", len(active))
	}
	if _, err := s.FinishExecution(ctx, c2.ID, store.ExecSucceeded, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if active, _ := s.ListActiveStepChildren(ctx, parent.ID); len(active) != 1 || active[0].ID != c0.ID {
		t.Fatalf("active after one finished = %+v", active)
	}
	if err := s.SetExecutionRepositories(ctx, parent.ID, map[string]store.PinnedRepository{"infra": {ID: "r1", Commit: "new"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetExecution(ctx, parent.ID); got.Repositories["infra"].Commit != "new" {
		t.Fatalf("repositories = %+v", got.Repositories)
	}
}
