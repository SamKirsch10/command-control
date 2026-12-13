package storetest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testJobs(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	j, err := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Description: "Deploy", Spec: json.RawMessage(`{"steps":[{"id":"a"}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	if j.Version != 1 || string(j.Spec) == "" {
		t.Fatalf("CreateJob = %+v", j)
	}
	_, err = s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Spec: json.RawMessage(`{}`)})
	wantErr(t, err, store.ErrConflict, "duplicate job name")

	j.Description, j.Spec = "Deploy v2", json.RawMessage(`{"steps":[{"id":"b"}]}`)
	upd, err := s.UpdateJob(ctx, j)
	if err != nil || upd.Version != 2 || upd.Description != "Deploy v2" {
		t.Fatalf("UpdateJob = %+v, %v", upd, err)
	}
	var spec map[string]any
	if err := json.Unmarshal(upd.Spec, &spec); err != nil || spec["steps"].([]any)[0].(map[string]any)["id"] != "b" {
		t.Fatalf("spec = %s, %v", upd.Spec, err)
	}
	got, err := s.GetJobByName(ctx, p.ID, "deploy")
	if err != nil || got.ID != j.ID {
		t.Fatalf("GetJobByName = %+v, %v", got, err)
	}
	if list, _ := s.ListJobs(ctx, p.ID); len(list) != 1 {
		t.Fatalf("ListJobs = %+v", list)
	}
	if err := s.DeleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteJob(ctx, j.ID), store.ErrNotFound, "DeleteJob twice")
}

func testExecutions(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	u := mustUser(t, s, "alice", false)
	j, _ := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Spec: json.RawMessage(`{}`)})

	newExec := func(jobID *string) store.Execution {
		t.Helper()
		e, err := s.CreateExecution(ctx, store.NewExecution{
			ID: store.NewID(), ProjectID: p.ID, JobID: jobID, Kind: store.KindJob, JobName: "deploy", JobVersion: 1,
			Spec: json.RawMessage(`{"steps":[]}`), Options: map[string]string{"service": "nginx", "token": "****"},
			SecretOptions: "sealed", Trigger: "manual", TriggeredBy: &u.ID, TriggeredByName: "alice",
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e1 := newExec(&j.ID)
	if e1.Status != store.ExecQueued || e1.Options["service"] != "nginx" || e1.StartedAt != nil || e1.TriggeredBy == nil {
		t.Fatalf("CreateExecution = %+v", e1)
	}
	e2, e3 := newExec(&j.ID), newExec(nil)

	queued, err := s.ListQueuedExecutions(ctx, 10)
	if err != nil || len(queued) != 3 || queued[0].ID != e1.ID {
		t.Fatalf("ListQueuedExecutions = %+v, %v", queued, err)
	}

	// Transitions are conditional on the current status.
	dispatchAt := store.Now()
	if ok, err := s.MarkExecutionDispatched(ctx, e1.ID, "w1", dispatchAt); !ok || err != nil {
		t.Fatalf("dispatch: %v %v", ok, err)
	}
	if ok, _ := s.MarkExecutionDispatched(ctx, e1.ID, "w2", dispatchAt); ok {
		t.Fatal("dispatched twice")
	}
	if got, _ := s.GetExecution(ctx, e1.ID); got.DispatchedAt == nil || !got.DispatchedAt.Equal(dispatchAt) {
		t.Fatalf("dispatched_at = %v", got.DispatchedAt)
	}

	// Leases: a stale dispatch can be requeued, only by its worker's name.
	if ok, _ := s.MarkExecutionDispatched(ctx, e3.ID, "w2", dispatchAt.Add(-time.Hour)); !ok {
		t.Fatal("dispatch e3")
	}
	stale, err := s.ListStaleDispatchedExecutions(ctx, dispatchAt.Add(-time.Minute))
	if err != nil || len(stale) != 1 || stale[0].ID != e3.ID {
		t.Fatalf("ListStaleDispatchedExecutions = %+v, %v", stale, err)
	}
	if ok, _ := s.RequeueExecution(ctx, e3.ID, "w1"); ok {
		t.Fatal("requeued by the wrong worker")
	}
	if ok, _ := s.RequeueExecution(ctx, e3.ID, "w2"); !ok {
		t.Fatal("requeue failed")
	}
	if got, _ := s.GetExecution(ctx, e3.ID); got.Status != store.ExecQueued || got.Worker != "" || got.DispatchedAt != nil {
		t.Fatalf("requeued = %+v", got)
	}
	if c, _ := s.CountJobExecutions(ctx, j.ID); c.Active != 1 || c.Pending != 2 {
		t.Fatalf("counts = %+v", c)
	}
	at := store.Now()
	if ok, _ := s.MarkExecutionRunning(ctx, e1.ID, "w2", at); ok {
		t.Fatal("started by a worker it wasn't dispatched to")
	}
	if ok, _ := s.MarkExecutionRunning(ctx, e1.ID, "w1", at); !ok {
		t.Fatal("start failed")
	}
	if ok, _ := s.MarkExecutionRunning(ctx, e2.ID, "w1", at); ok {
		t.Fatal("started a queued (not dispatched) execution")
	}
	if active, _ := s.ListActiveExecutionsForWorker(ctx, "w1"); len(active) != 1 || active[0].ID != e1.ID {
		t.Fatalf("ListActiveExecutionsForWorker = %+v", active)
	}
	if ok, _ := s.RequestExecutionCancel(ctx, e1.ID); !ok {
		t.Fatal("cancel request failed")
	}
	if ok, _ := s.FinishExecution(ctx, e1.ID, store.ExecSucceeded, "", at); !ok {
		t.Fatal("finish failed")
	}
	if ok, _ := s.FinishExecution(ctx, e1.ID, store.ExecFailed, "x", at); ok {
		t.Fatal("finished twice")
	}
	if ok, _ := s.RequestExecutionCancel(ctx, e1.ID); ok {
		t.Fatal("cancel requested on a finished execution")
	}
	got, _ := s.GetExecution(ctx, e1.ID)
	if got.Status != store.ExecSucceeded || got.Worker != "w1" || got.StartedAt == nil || !got.StartedAt.Equal(at) ||
		got.FinishedAt == nil || !got.CancelRequested || got.SecretOptions != "" {
		t.Fatalf("finished execution = %+v (secret options must be discarded)", got)
	}

	// Listing is newest first, filterable, and paged by cursor.
	all, _ := s.ListExecutions(ctx, store.ExecutionFilter{ProjectID: p.ID})
	if len(all) != 3 || all[0].ID != e3.ID {
		t.Fatalf("ListExecutions = %+v", all)
	}
	byJob, _ := s.ListExecutions(ctx, store.ExecutionFilter{ProjectID: p.ID, JobID: &j.ID})
	byStatus, _ := s.ListExecutions(ctx, store.ExecutionFilter{ProjectID: p.ID, Status: store.ExecSucceeded})
	page2, _ := s.ListExecutions(ctx, store.ExecutionFilter{ProjectID: p.ID, Before: e2.ID})
	if len(byJob) != 2 || len(byStatus) != 1 || len(page2) != 1 || page2[0].ID != e1.ID {
		t.Fatalf("filters: job %d, status %d, page2 %+v", len(byJob), len(byStatus), page2)
	}

	// Nodes and step results.
	for i, name := range []string{"web-01", "web-02"} {
		if err := s.CreateExecutionNode(ctx, store.ExecutionNode{ExecutionID: e1.ID, Name: name, Position: i, Hostname: "h" + name, Status: store.ResultPending}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateExecutionNode(ctx, store.ExecutionNode{ExecutionID: e1.ID, Name: "web-02", Status: store.ResultFailed, Error: "boom", StartedAt: &at, FinishedAt: &at}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.UpdateExecutionNode(ctx, store.ExecutionNode{ExecutionID: e1.ID, Name: "nope", Status: "x"}), store.ErrNotFound, "update missing node")
	nodes, _ := s.ListExecutionNodes(ctx, e1.ID)
	if len(nodes) != 2 || nodes[0].Name != "web-01" || nodes[1].Status != store.ResultFailed || nodes[1].StartedAt == nil {
		t.Fatalf("ListExecutionNodes = %+v", nodes)
	}
	if err := s.CreateExecutionNode(ctx, store.ExecutionNode{ExecutionID: e3.ID, Name: "x", Hostname: "x", Status: store.ResultPending}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteExecutionNodes(ctx, e3.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.ListExecutionNodes(ctx, e3.ID); len(n) != 0 {
		t.Fatalf("nodes after delete = %+v", n)
	}

	code := 0
	if err := s.UpsertStepResult(ctx, store.StepResult{ExecutionID: e1.ID, StepIndex: 0, StepID: "a", NodeName: "web-01", Status: store.ResultRunning, Attempts: 1, StartedAt: &at}); err != nil {
		t.Fatal(err)
	}
	later := at.Add(1e9)
	if err := s.UpsertStepResult(ctx, store.StepResult{ExecutionID: e1.ID, StepIndex: 0, StepID: "a", NodeName: "web-01", Status: store.ResultSucceeded, ExitCode: &code, Attempts: 1, Outputs: map[string]string{"v": "1.2"}, StartedAt: &later, FinishedAt: &later}); err != nil {
		t.Fatal(err)
	}
	results, _ := s.ListStepResults(ctx, e1.ID)
	r := results[0]
	if len(results) != 1 || r.Status != store.ResultSucceeded || r.ExitCode == nil || *r.ExitCode != 0 || r.Outputs["v"] != "1.2" || !r.StartedAt.Equal(at) {
		t.Fatalf("step results = %+v (StartedAt must keep the first value)", results)
	}

	// Deleting the job keeps its executions.
	if err := s.DeleteJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetExecution(ctx, e1.ID); err != nil || got.JobID != nil || got.JobName != "deploy" {
		t.Fatalf("execution after job deletion = %+v, %v", got, err)
	}

	// Empty Spec is normalized cleanly on both SQLite and Postgres, and new
	// queue/count helpers work consistently.
	emptyEx, err := s.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "ad-hoc", Trigger: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(emptyEx.Spec) != "{}" {
		t.Fatalf("empty Spec stored as %q, want {}", string(emptyEx.Spec))
	}
	after, err := s.ListQueuedExecutionsAfter(ctx, "", 1)
	if err != nil || len(after) != 1 {
		t.Fatalf("ListQueuedExecutionsAfter = %+v, %v", after, err)
	}
	after2, err := s.ListQueuedExecutionsAfter(ctx, after[0].ID, 10)
	if err != nil || len(after2) == 0 {
		t.Fatalf("ListQueuedExecutionsAfter(after) = %+v, %v", after2, err)
	}
	if projIDs, err := s.ListProjectExecutionIDs(ctx, p.ID); err != nil || len(projIDs) < 3 {
		t.Fatalf("ListProjectExecutionIDs = %v, %v", projIDs, err)
	}
	if ok, err := s.MarkExecutionDispatched(ctx, emptyEx.ID, "w-count", at); err != nil || !ok {
		t.Fatalf("dispatch emptyEx: %v %v", ok, err)
	}
	if ok, err := s.MarkExecutionRunning(ctx, emptyEx.ID, "w-count", at); err != nil || !ok {
		t.Fatalf("run emptyEx: %v %v", ok, err)
	}
	if cnt, err := s.CountProjectExecutions(ctx, p.ID); err != nil || cnt != 1 {
		t.Fatalf("CountProjectExecutions = %d, %v; want 1", cnt, err)
	}
	if runList, err := s.ListRunningExecutions(ctx, 10); err != nil || len(runList) != 1 || runList[0].ID != emptyEx.ID {
		t.Fatalf("ListRunningExecutions = %+v, %v", runList, err)
	}
	if byW, err := s.CountActiveExecutionsByWorker(ctx); err != nil || byW["w-count"] != 1 {
		t.Fatalf("CountActiveExecutionsByWorker = %v, %v", byW, err)
	}
}

func testHostKeys(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	k, err := s.CreateHostKey(ctx, store.NewHostKey{ProjectID: p.ID, Host: "10.0.0.1", Port: 22, PublicKey: "ssh-ed25519 AAAA", Fingerprint: "SHA256:x"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateHostKey(ctx, store.NewHostKey{ProjectID: p.ID, Host: "10.0.0.1", Port: 22, PublicKey: "other", Fingerprint: "y"})
	wantErr(t, err, store.ErrConflict, "second key for same host")
	if _, err := s.CreateHostKey(ctx, store.NewHostKey{ProjectID: p.ID, Host: "10.0.0.1", Port: 2222, PublicKey: "k", Fingerprint: "f"}); err != nil {
		t.Fatalf("other port: %v", err)
	}
	got, err := s.GetHostKey(ctx, p.ID, "10.0.0.1", 22)
	if err != nil || got.ID != k.ID || got.PublicKey != "ssh-ed25519 AAAA" {
		t.Fatalf("GetHostKey = %+v, %v", got, err)
	}
	_, err = s.GetHostKey(ctx, p.ID, "10.0.0.2", 22)
	wantErr(t, err, store.ErrNotFound, "unknown host")
	if list, _ := s.ListHostKeys(ctx, p.ID); len(list) != 2 {
		t.Fatalf("ListHostKeys = %+v", list)
	}
	other := mustProject(t, s, "other")
	wantErr(t, s.DeleteHostKey(ctx, other.ID, k.ID), store.ErrNotFound, "delete via another project")
	if err := s.DeleteHostKey(ctx, p.ID, k.ID); err != nil {
		t.Fatal(err)
	}
}
