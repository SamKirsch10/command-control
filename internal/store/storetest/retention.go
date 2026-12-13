package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testRetention(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	job, _ := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Spec: json.RawMessage(`{}`)})
	now := time.Now()
	mk := func(kind string, jobID *string, name string, finished *time.Time) string {
		t.Helper()
		ex, err := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, JobID: jobID, Kind: kind, JobName: name,
			Spec: json.RawMessage(`{}`), Trigger: "manual"})
		if err != nil {
			t.Fatal(err)
		}
		if finished != nil {
			if ok, err := s.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", *finished); err != nil || !ok {
				t.Fatalf("finish: %v %v", ok, err)
			}
		}
		return ex.ID
	}
	old, recent := now.Add(-40*24*time.Hour), now.Add(-time.Hour)
	j1 := mk(store.KindJob, &job.ID, "deploy", &old)
	j2 := mk(store.KindJob, &job.ID, "deploy", &recent)
	j3 := mk(store.KindJob, &job.ID, "deploy", &recent)
	running := mk(store.KindJob, &job.ID, "deploy", nil)
	adhocOld := mk(store.KindAdhoc, nil, "ad-hoc", &old)
	sync1 := mk(store.KindSystem, nil, "inventory/aws", &recent)
	mk(store.KindSystem, nil, "inventory/aws", &recent)
	mk(store.KindSystem, nil, "inventory/aws", &recent)

	expired, err := s.ListExpiredExecutions(ctx, now.Add(-30*24*time.Hour), 100)
	slices.Sort(expired)
	want := []string{j1, adhocOld}
	slices.Sort(want)
	if err != nil || !slices.Equal(expired, want) {
		t.Fatalf("expired = %v, want %v (%v)", expired, want, err)
	}

	// Keep the newest 2 per job: deploy's running run counts, so j2 and j1
	// go; the oldest of three syncs goes; ad-hoc commands aren't counted.
	excess, err := s.ListExcessExecutions(ctx, 2, 100)
	slices.Sort(excess)
	want = []string{j1, j2, sync1}
	slices.Sort(want)
	if err != nil || !slices.Equal(excess, want) {
		t.Fatalf("excess = %v, want %v (%v)", excess, want, err)
	}
	if excess, _ := s.ListExcessExecutions(ctx, 2, 1); len(excess) != 1 {
		t.Fatalf("limit ignored: %v", excess)
	}

	if ok, err := s.DeleteFinishedExecution(ctx, running); ok || err != nil {
		t.Fatalf("deleted a running execution: %v %v", ok, err)
	}
	if ok, err := s.DeleteFinishedExecution(ctx, j1); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if _, err := s.GetExecution(ctx, j1); err == nil {
		t.Fatal("still there")
	}
	_ = j3

	// Project B's identically named syncs must not mix with Project A's in ListExcessExecutions.
	p2 := mustProject(t, s, "other")
	mkOther := func(finished *time.Time) string {
		ex, err := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p2.ID, Kind: store.KindSystem, JobName: "inventory/aws",
			Spec: json.RawMessage(`{}`), Trigger: "manual"})
		if err != nil {
			t.Fatal(err)
		}
		if finished != nil {
			if ok, err := s.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", *finished); err != nil || !ok {
				t.Fatalf("finish: %v %v", ok, err)
			}
		}
		return ex.ID
	}
	s2 := mkOther(&recent)
	mkOther(&recent)
	excessCross, err := s.ListExcessExecutions(ctx, 2, 100)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(excessCross, s2) {
		t.Fatalf("cross-project eviction included %q: %v", s2, excessCross)
	}

	// WithLock serializes callers on the same key and honors canceled contexts.
	var overlap atomic.Int32
	var active atomic.Int32
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.WithLock(ctx, "storetest-key", func() error {
			if active.Add(1) > 1 {
				overlap.Add(1)
			}
			close(held)
			<-release
			active.Add(-1)
			return nil
		})
	}()
	<-held
	cctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := s.WithLock(cctx, "storetest-key", func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled WithLock = %v, want DeadlineExceeded", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("WithLock holder: %v", err)
	}
	if overlap.Load() != 0 {
		t.Fatal("WithLock allowed overlapping holders")
	}
}
