package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// actionPoll is how often a waiting step action looks at its child run.
const actionPoll = 250 * time.Millisecond

// StepAction carries out an execution's job, sync or refresh step for its
// worker (D-111). What to do comes from the execution's stored spec; the
// worker supplies only a job step's expanded options. A job or refresh
// step starts its child run once: asking again finds it. The call waits
// up to workerapi.ActionWait for the child, then answers "not done".
func (e *Engine) StepAction(ctx context.Context, req workerapi.ActionRequest) (workerapi.ActionResult, error) {
	if e.hooks == nil {
		return workerapi.ActionResult{}, errors.New("step actions aren't available on this server")
	}
	ex, err := e.store.GetExecution(ctx, req.ExecutionID)
	if err != nil {
		return workerapi.ActionResult{}, err
	}
	if store.ExecutionFinished(ex.Status) {
		return workerapi.ActionResult{}, fmt.Errorf("execution %s already finished", ex.ID)
	}
	spec, err := jobs.DecodeJSON(ex.Spec)
	if err != nil {
		return workerapi.ActionResult{}, err
	}
	if req.StepIndex < 0 || req.StepIndex >= len(spec.Steps) || !spec.Steps[req.StepIndex].IsAction() {
		return workerapi.ActionResult{}, fmt.Errorf("step %d of execution %s isn't a job, sync or refresh step", req.StepIndex, ex.ID)
	}
	st := spec.Steps[req.StepIndex]
	failed := func(format string, args ...any) (workerapi.ActionResult, error) {
		return workerapi.ActionResult{Done: true, Status: store.ResultFailed, Message: fmt.Sprintf(format, args...)}, nil
	}

	if st.Sync != nil {
		pins, rec, err := e.hooks.SyncStep(ctx, ex, st)
		if err != nil {
			return failed("syncing the repository failed: %v", err)
		}
		if err := e.store.SetExecutionRepositories(ctx, ex.ID, pins); err != nil {
			return workerapi.ActionResult{}, err
		}
		repos := map[string]workerapi.Repository{}
		for name, p := range pins {
			repos[name] = workerapi.Repository{ID: p.ID, Commit: p.Commit}
		}
		msg := "the repository is at " + shortCommit(rec.Commit)
		if rec.PreviousCommit != "" && rec.PreviousCommit != rec.Commit {
			msg = fmt.Sprintf("the repository moved from %s to %s", shortCommit(rec.PreviousCommit), shortCommit(rec.Commit))
		}
		return workerapi.ActionResult{Done: true, Status: store.ResultSucceeded, Message: msg,
			Outputs: map[string]string{"commit": rec.Commit}, Repositories: repos}, nil
	}

	var child store.Execution
	var startErr error
	err = e.store.WithLock(ctx, "step-action:"+ex.ID+":"+strconv.Itoa(req.StepIndex), func() error {
		e.stepActionMu.Lock()
		defer e.stepActionMu.Unlock()
		c, gerr := e.store.GetStepChild(ctx, ex.ID, req.StepIndex)
		if errors.Is(gerr, store.ErrNotFound) {
			c, startErr = e.hooks.StartStepChild(ctx, ex, req.StepIndex, st, req.Options)
			if startErr != nil {
				return nil
			}
			e.Notify()
			child = c
			return nil
		}
		if gerr != nil {
			return gerr
		}
		child = c
		return nil
	})
	if err != nil {
		return workerapi.ActionResult{}, err
	}
	if startErr != nil {
		return failed("%s", errMessage(startErr))
	}
	deadline := time.NewTimer(workerapi.ActionWait)
	defer deadline.Stop()
	tick := time.NewTicker(actionPoll)
	defer tick.Stop()
	for !store.ExecutionFinished(child.Status) {
		select {
		case <-ctx.Done():
			return workerapi.ActionResult{}, ctx.Err()
		case <-deadline.C:
			return workerapi.ActionResult{ChildExecutionID: child.ID}, nil
		case <-tick.C:
		}
		if child, err = e.store.GetExecution(ctx, child.ID); err != nil {
			return workerapi.ActionResult{}, err
		}
	}
	res := workerapi.ActionResult{Done: true, ChildExecutionID: child.ID, Outputs: child.Outputs}
	if child.Status == store.ExecSucceeded {
		res.Status, res.Message = store.ResultSucceeded, child.JobName+" succeeded"
		return res, nil
	}
	res.Status, res.Message = store.ResultFailed, child.JobName+" "+child.Status
	if child.Error != "" {
		res.Message += ": " + child.Error
	}
	return res, nil
}

// cancelStepChildren cancels the runs an execution's steps started and
// are still going, when the execution itself ends.
func (e *Engine) cancelStepChildren(ctx context.Context, id, why string) {
	children, err := e.store.ListActiveStepChildren(ctx, id)
	if err != nil {
		e.logger.Error("listing step children", "execution", id, "error", err)
		return
	}
	for _, c := range children {
		if ok, err := e.Cancel(ctx, c.ID); err == nil && ok {
			e.systemMessage(ctx, c.ID, "canceled: "+why)
		}
	}
}

func shortCommit(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return c
}

// errMessage is an error's message without wrapping noise.
func errMessage(err error) string {
	var m interface{ UserMessage() string }
	if errors.As(err, &m) {
		return m.UserMessage()
	}
	return err.Error()
}
