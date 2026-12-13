package workergw_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
)

// fakeActions stands in for the service: a job step starts a run of the
// step's job name as a command, and a sync step moves a pin.
type fakeActions struct {
	st      store.Store
	project string
}

func (f *fakeActions) InventoryResult(context.Context, store.Execution, []byte) []string { return nil }
func (f *fakeActions) SystemFinished(context.Context, store.Execution, string, string)   {}
func (f *fakeActions) JobFinished(ctx context.Context, ex store.Execution, _ string) []string {
	_ = f.st.SetExecutionOutputs(ctx, ex.ID, map[string]string{"answer": "42"})
	return nil
}

func (f *fakeActions) StartStepChild(ctx context.Context, ex store.Execution, step int, st jobs.Step, options map[string]string) (store.Execution, error) {
	spec := jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "echo child " + options["who"]}}}
	spec.Normalize()
	raw, _ := json.Marshal(spec)
	return f.st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: f.project, Kind: store.KindJob, JobName: st.Job.Name,
		Spec: raw, Trigger: "step", ParentExecutionID: &ex.ID, ParentStep: &step, ChainDepth: ex.ChainDepth + 1})
}

func (f *fakeActions) SyncStep(_ context.Context, ex store.Execution, st jobs.Step) (map[string]store.PinnedRepository, store.RepositorySync, error) {
	pins := map[string]store.PinnedRepository{st.Sync.Repository: {ID: "repo-1", Commit: "newcommit"}}
	return pins, store.RepositorySync{Commit: "newcommit", Status: store.SyncSucceeded}, nil
}

// Action steps work over the gateway: the remote worker asks, the server
// carries them out (D-111).
func TestActionStepsOverGateway(t *testing.T) {
	e := newEnv(t)
	e.eng.UseSystem(&fakeActions{st: e.st, project: e.project.ID}, nil)
	e.startWorker(config.Worker{Name: "dmz-1", DataDir: t.TempDir(), Capacity: 1, JoinToken: e.joinToken(1, nil)})

	ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{
		{ID: "call", Job: &jobs.JobAction{Name: "Child", Options: map[string]string{"who": "remote"}}},
		{ID: "after", Command: "echo answer ${steps.call.outputs.answer}"},
	}})
	got := e.wait(ex.ID)
	out := e.output(ex.ID)
	if got.Status != store.ExecSucceeded || got.Worker != "dmz-1" || !strings.Contains(out, "answer 42") || !strings.Contains(out, "Child succeeded") {
		t.Fatalf("parent = %s on %q: %s\n%s", got.Status, got.Worker, got.Error, out)
	}
	child, err := e.st.GetStepChild(context.Background(), ex.ID, 0)
	if err != nil || child.Status != store.ExecSucceeded || !strings.Contains(e.output(child.ID), "child remote") {
		t.Fatalf("child = %+v, %v", child, err)
	}
	w, _ := e.st.GetWorkerByName(context.Background(), "dmz-1")
	if !strings.Contains(strings.Join(w.Capabilities, ","), jobs.CapabilityActions) {
		t.Fatalf("capabilities = %v", w.Capabilities)
	}
}

func TestActionStepsCapacityOneNoDeadlock(t *testing.T) {
	e := newEnv(t)
	e.eng.UseSystem(&fakeActions{st: e.st, project: e.project.ID}, nil)
	e.startWorker(config.Worker{Name: "cap1", DataDir: t.TempDir(), Capacity: 1, JoinToken: e.joinToken(1, nil)})

	for i := range 3 {
		ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{
			{ID: "call", Job: &jobs.JobAction{Name: "Child", Options: map[string]string{"who": "slot"}}},
			{ID: "after", Command: "echo done-${steps.call.outputs.answer}"},
		}})
		got := e.wait(ex.ID)
		if got.Status != store.ExecSucceeded {
			t.Fatalf("run %d: %s (%s)\n%s", i, got.Status, got.Error, e.output(ex.ID))
		}
	}
}
