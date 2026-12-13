package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

var sshOnly = []string{jobs.CapabilitySSH}

func (e *env) claim(info workerapi.WorkerInfo) (workerapi.Assignment, workerapi.Reporter) {
	e.t.Helper()
	a, rep, err := e.eng.claim(context.Background(), info)
	if err != nil {
		e.t.Fatal(err)
	}
	return a, rep
}

func (e *env) status(id string) store.Execution {
	e.t.Helper()
	ex, err := e.st.GetExecution(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return ex
}

func TestClaimMatchesLabelsAndCapabilities(t *testing.T) {
	e := newEnv(t, 0)
	dmz := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, WorkerSelector: map[string]string{"zone": "dmz"},
		Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)
	ans := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"},
		Steps: []jobs.Step{{Ansible: &jobs.Ansible{Playbook: "/srv/site.yml", Runtime: jobs.RuntimeContainer}}}}, nil, nil, nil)

	lan := workerapi.WorkerInfo{Name: "lan-1", Labels: map[string]string{"zone": "lan"}, Capabilities: sshOnly}
	if _, rep := e.claim(lan); rep != nil {
		t.Fatal("a lan worker without ansible-container claimed work")
	}
	if r := lan.Ineligible(mustSpec(t, e.status(dmz.ID))); r != "no label zone=dmz" {
		t.Errorf("reason = %q", r)
	}
	a, rep := e.claim(workerapi.WorkerInfo{Name: "dmz-1", Labels: map[string]string{"zone": "dmz"}, Capabilities: sshOnly})
	if rep == nil || a.Plan.ExecutionID != dmz.ID {
		t.Fatalf("dmz worker claimed %q", a.Plan.ExecutionID)
	}
	a, rep = e.claim(workerapi.WorkerInfo{Name: "ee-1", Capabilities: []string{jobs.CapabilitySSH, jobs.CapabilityAnsibleContainer}})
	if rep == nil || a.Plan.ExecutionID != ans.ID {
		t.Fatalf("container worker claimed %q", a.Plan.ExecutionID)
	}

	// worker=<name> picks one worker by name.
	named := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, WorkerSelector: map[string]string{"worker": "docker-1"},
		Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)
	if r := lan.Ineligible(mustSpec(t, e.status(named.ID))); r != "not worker docker-1" {
		t.Errorf("reason = %q", r)
	}
	if _, rep := e.claim(lan); rep != nil {
		t.Fatal("lan-1 took a job for docker-1")
	}
	a, rep = e.claim(workerapi.WorkerInfo{Name: "docker-1", Labels: map[string]string{"worker": "spoofed"}, Capabilities: sshOnly})
	if rep == nil || a.Plan.ExecutionID != named.ID {
		t.Fatalf("docker-1 claimed %q", a.Plan.ExecutionID)
	}
}

func mustSpec(t *testing.T, ex store.Execution) jobs.Spec {
	sp, err := jobs.DecodeJSON(ex.Spec)
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

func TestExpiredLeaseIsRequeued(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	ex := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)
	w1 := workerapi.WorkerInfo{Name: "w1", Capabilities: sshOnly}
	if _, rep := e.claim(w1); rep == nil {
		t.Fatal("not claimed")
	}
	e.eng.Sweep(ctx) // within the lease: nothing happens
	if got := e.status(ex.ID); got.Status != store.ExecDispatched {
		t.Fatalf("status = %s", got.Status)
	}
	e.eng.LeaseTimeout = -time.Second
	e.eng.Sweep(ctx)
	if got := e.status(ex.ID); got.Status != store.ExecQueued || got.Worker != "" {
		t.Fatalf("after expiry = %+v", got)
	}
	// The worker that had the lease can't start it any more.
	rep, err := e.eng.ReporterFor(ctx, ex.ID, "w1")
	if err == nil {
		err = rep.Started(ctx)
	}
	if !errors.Is(err, workerapi.ErrLeaseLost) {
		t.Fatalf("Started after expiry: %v", err)
	}
	// Re-dispatching resolves the nodes again (no duplicate rows).
	e.eng.LeaseTimeout = time.Minute
	if _, rep := e.claim(workerapi.WorkerInfo{Name: "w2", Capabilities: sshOnly}); rep == nil {
		t.Fatal("not claimed again")
	}
	if nodes, _ := e.st.ListExecutionNodes(ctx, ex.ID); len(nodes) != 3 {
		t.Fatalf("nodes = %d", len(nodes))
	}
}

func TestLostWorkerAndRetry(t *testing.T) {
	e := newEnv(t, 0)
	ctx := context.Background()
	if _, err := e.st.CreateWorker(ctx, store.NewWorker{ID: store.NewID(), Name: "w1"}); err != nil {
		t.Fatal(err)
	}
	job, _ := e.st.CreateJob(ctx, store.NewJob{ProjectID: e.project.ID, Name: "sync", Spec: json.RawMessage(`{}`)})
	spec := jobs.Spec{
		Options: []jobs.Option{{Name: "token", Type: jobs.OptionSecret}}, Targets: jobs.Targets{Inventory: "prod"},
		Idempotent: true, RetryLost: &jobs.RetryLost{Attempts: 1}, Steps: []jobs.Step{{Command: "true"}},
	}
	ex := e.queue(spec, &job.ID, map[string]string{"token": "****"}, map[string]string{"token": "s3cret"})

	w1 := workerapi.WorkerInfo{Name: "w1", Capabilities: sshOnly}
	disconnect := e.eng.Connect(w1)
	_, rep := e.claim(w1)
	if rep == nil || rep.Started(ctx) != nil {
		t.Fatal("w1 didn't start it")
	}
	e.eng.LostAfter = time.Hour
	disconnect()
	e.eng.Sweep(ctx)
	if got := e.status(ex.ID); got.Status != store.ExecRunning {
		t.Fatalf("lost within the grace period: %s", got.Status)
	}

	e.eng.LostAfter = -time.Second
	e.eng.Sweep(ctx)
	lost := e.status(ex.ID)
	if lost.Status != store.ExecLost {
		t.Fatalf("status = %s", lost.Status)
	}
	queued, _ := e.st.ListQueuedExecutions(ctx, 10)
	if len(queued) != 1 || queued[0].RetryOf == nil || *queued[0].RetryOf != ex.ID || queued[0].Trigger != TriggerRetryLost || queued[0].AvoidWorker != "w1" {
		t.Fatalf("retry = %+v", queued)
	}
	retry := queued[0]
	pt, err := e.ring.Open(retry.SecretOptions, secrets.ExecutionAAD(retry.ID))
	if err != nil || !strings.Contains(string(pt), "s3cret") {
		t.Fatalf("retry secrets: %s %v", pt, err)
	}

	// The worker that lost it waits while another can take it.
	e.eng.Connect(w1)
	w2 := workerapi.WorkerInfo{Name: "w2", Capabilities: sshOnly}
	e.eng.Connect(w2)
	if _, rep := e.claim(w1); rep != nil {
		t.Fatal("w1 took the retry of its own lost run")
	}
	a, rep := e.claim(w2)
	if rep == nil || a.Plan.ExecutionID != retry.ID || a.Plan.Options["token"] != "s3cret" {
		t.Fatalf("w2 claim = %+v", a.Plan)
	}

	// A lost retry is not retried again (attempts: 1).
	rep.Started(ctx)
	e.eng.MarkLost(ctx, e.status(retry.ID), "lost: test")
	if q, _ := e.st.ListQueuedExecutions(ctx, 10); len(q) != 0 {
		t.Fatalf("retried past retry_lost.attempts: %+v", q)
	}

	// A late result from the original worker is noted; the status stays.
	late, err := e.eng.ReporterFor(ctx, ex.ID, "w1")
	if err != nil {
		t.Fatal(err)
	}
	if err := late.Finished(ctx, store.ExecSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.status(ex.ID); got.Status != store.ExecLost {
		t.Fatalf("late result changed the status to %s", got.Status)
	}
	chunks, _, _ := e.logs.Read(ctx, ex.ID, 0, 100)
	var text strings.Builder
	for _, c := range chunks {
		text.WriteString(c.Data)
	}
	if !strings.Contains(text.String(), "reconnected and reported that the execution succeeded") || !strings.Contains(text.String(), "retrying as "+retry.ID) {
		t.Fatalf("output:\n%s", text.String())
	}
}

func TestRetryLostPreservesPinsAndChainFields(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	parent, _ := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "parent", Spec: json.RawMessage(`{}`), Trigger: "manual",
	})
	spec := jobs.Spec{
		Targets:    jobs.Targets{Inventory: "prod"},
		Steps:      []jobs.Step{{Command: "true"}},
		Idempotent: true,
		RetryLost:  &jobs.RetryLost{Attempts: 1},
	}
	spec.Normalize()
	raw, _ := json.Marshal(spec)
	step := 2
	ex, err := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "child", Spec: raw, Trigger: "step",
		Repositories:      map[string]store.PinnedRepository{"infra": {ID: "r1", Commit: "abc123"}},
		ParentExecutionID: &parent.ID, ParentStep: &step, ChainDepth: 2, TriggerID: "trig-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = e.st.MarkExecutionDispatched(ctx, ex.ID, "w1", store.Now())
	_, _ = e.st.MarkExecutionRunning(ctx, ex.ID, "w1", store.Now())
	e.eng.MarkLost(ctx, e.status(ex.ID), "lost: test")

	queued, _ := e.st.ListQueuedExecutions(ctx, 10)
	var retry *store.Execution
	for i := range queued {
		if queued[i].RetryOf != nil && *queued[i].RetryOf == ex.ID {
			retry = &queued[i]
			break
		}
	}
	if retry == nil {
		t.Fatalf("no retry queued in %+v", queued)
	}
	if retry.Repositories["infra"].Commit != "abc123" ||
		retry.ParentExecutionID == nil || *retry.ParentExecutionID != parent.ID ||
		retry.ParentStep == nil || *retry.ParentStep != 2 ||
		retry.ChainDepth != 2 || retry.TriggerID != "trig-1" {
		t.Fatalf("retry lost fields: %+v", retry)
	}
}

func TestRecoverRequeuesDispatchedAndMarksRunningLost(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	disp, _ := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "d", Spec: json.RawMessage(`{}`), Trigger: "manual",
	})
	_, _ = e.st.MarkExecutionDispatched(ctx, disp.ID, "w1", store.Now())

	run, _ := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "r", Spec: json.RawMessage(`{}`), Trigger: "manual",
	})
	_, _ = e.st.MarkExecutionDispatched(ctx, run.ID, "w1", store.Now())
	_, _ = e.st.MarkExecutionRunning(ctx, run.ID, "w1", store.Now())

	if err := e.eng.Recover(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	if got := e.status(disp.ID); got.Status != store.ExecQueued || got.Worker != "" {
		t.Fatalf("dispatched after Recover = %+v", got)
	}
	if got := e.status(run.ID); got.Status != store.ExecLost {
		t.Fatalf("running after Recover = %+v", got)
	}
}

func TestClaimCursorPaginationBeyond100(t *testing.T) {
	e := newEnv(t, 0)
	// Queue 105 executions requiring zone=dmz so page 1 (100 rows) is skipped.
	for range 105 {
		e.queue(jobs.Spec{
			Targets:        jobs.Targets{Inventory: "prod"},
			WorkerSelector: map[string]string{"zone": "dmz"},
			Steps:          []jobs.Step{{Command: "true"}},
		}, nil, nil, nil)
	}
	ready := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)

	a, rep := e.claim(workerapi.WorkerInfo{Name: "lan-1", Capabilities: sshOnly})
	if rep == nil || a.Plan.ExecutionID != ready.ID {
		t.Fatalf("claimed = %q (rep=%v), want %q", a.Plan.ExecutionID, rep != nil, ready.ID)
	}
}

func TestProjectMaxConcurrentAndSystemExempt(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	e.project.MaxConcurrent = 1
	var err error
	if e.project, err = e.st.UpdateProject(ctx, e.project); err != nil {
		t.Fatal(err)
	}

	j1 := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)
	j2 := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}, nil, nil, nil)
	sysSpec := jobs.Spec{InventorySync: &jobs.InventorySync{InventoryID: e.inv.ID, Kind: store.InventoryAnsibleFile}}
	sysRaw, _ := json.Marshal(sysSpec)
	sysEx, err := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindSystem, JobName: "inventory/prod", Spec: sysRaw, Trigger: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	other, err := e.st.CreateProject(ctx, store.NewProject{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	otherInv, err := e.st.CreateInventory(ctx, store.NewInventory{ProjectID: other.ID, Name: "prod", Kind: store.InventoryStatic, HostKeyPolicy: store.HostKeyTOFU})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateNode(ctx, store.NewNode{InventoryID: otherInv.ID, Name: "o-01", Hostname: e.ssh.Host}); err != nil {
		t.Fatal(err)
	}
	otherSpec := jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}
	otherSpec.Normalize()
	otherRaw, _ := json.Marshal(otherSpec)
	otherEx, err := e.st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: other.ID, Kind: store.KindJob, JobName: "other-job", Spec: otherRaw, Trigger: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	wi := workerapi.WorkerInfo{Name: "w1", Capabilities: []string{jobs.CapabilitySSH, jobs.CapabilityAnsibleHost}}
	a1, rep1 := e.claim(wi)
	if rep1 == nil || a1.Plan.ExecutionID != j1.ID {
		t.Fatalf("first claim = %q, want %q", a1.Plan.ExecutionID, j1.ID)
	}
	if reason := e.eng.QueueReason(ctx, j2, jobs.Spec{}); !strings.Contains(reason, "project limit 1/1 reached") {
		t.Fatalf("QueueReason = %q, want project limit message", reason)
	}
	// j2 is blocked by project max_concurrent, so claims skip it for KindSystem and other project.
	a2, rep2 := e.claim(wi)
	if rep2 == nil || a2.Plan.ExecutionID != sysEx.ID {
		t.Fatalf("second claim = %q (sys=%+v), want system execution %q", a2.Plan.ExecutionID, e.status(sysEx.ID), sysEx.ID)
	}
	a3, rep3 := e.claim(wi)
	if rep3 == nil || a3.Plan.ExecutionID != otherEx.ID {
		t.Fatalf("third claim = %q (other=%+v), want other project %q", a3.Plan.ExecutionID, e.status(otherEx.ID), otherEx.ID)
	}
}

func TestSweepTimeoutRunning(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	e.eng.TimeoutGrace = 40 * time.Millisecond

	spec := jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Timeout: jobs.Duration(40 * time.Millisecond), Steps: []jobs.Step{{Command: "sleep 10"}}}
	exCancel := e.queue(spec, nil, nil, nil)
	exFinish := e.queue(spec, nil, nil, nil)

	_, _ = e.st.MarkExecutionDispatched(ctx, exCancel.ID, "w1", store.Now())
	_, _ = e.st.MarkExecutionRunning(ctx, exCancel.ID, "w1", store.Now().Add(-100*time.Millisecond))
	_, _ = e.st.MarkExecutionDispatched(ctx, exFinish.ID, "w1", store.Now())
	_, _ = e.st.MarkExecutionRunning(ctx, exFinish.ID, "w1", store.Now().Add(-200*time.Millisecond))

	e.eng.Sweep(ctx)
	gotCancel := e.status(exCancel.ID)
	if !gotCancel.CancelRequested || gotCancel.Status != store.ExecRunning {
		t.Fatalf("after 1x grace = %+v, want CancelRequested=true running", gotCancel)
	}
	gotFinish := e.status(exFinish.ID)
	if gotFinish.Status != store.ExecTimedOut {
		t.Fatalf("after 2x grace = %+v, want timed_out", gotFinish)
	}
}

func TestHAWorkersVisibleInOthersCanRunAndQueueReason(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 0)
	w, err := e.st.CreateWorker(ctx, store.NewWorker{ID: store.NewID(), Name: "remote-dmz"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.RegisterWorker(ctx, w.ID, store.WorkerRegistration{
		Labels: map[string]string{"zone": "dmz"}, Capabilities: sshOnly, Capacity: 2,
	}, store.Now()); err != nil {
		t.Fatal(err)
	}
	if !e.eng.ClusterConnected(ctx, "remote-dmz") {
		t.Fatal("ClusterConnected(remote-dmz) = false, want true")
	}
	spec := jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, WorkerSelector: map[string]string{"zone": "dmz"}, Steps: []jobs.Step{{Command: "true"}}}
	if !e.eng.othersCanRun(ctx, "local-1", spec) {
		t.Fatal("othersCanRun missed remote HA worker")
	}
	if reason := e.eng.QueueReason(ctx, store.Execution{ProjectID: e.project.ID, Kind: store.KindJob}, spec); reason != "" {
		t.Fatalf("QueueReason = %q, want empty (eligible HA worker exists)", reason)
	}
}
