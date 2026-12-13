package worker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/subst"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// actionRetries bounds consecutive failed calls to the server before an
// action step fails.
const actionRetries = 5

// runActionStep carries out a job, sync or refresh step (D-111): once for
// the whole job, by the server. The result counts for every node still in
// the run. It returns the nodes that failed, like the other steps.
func (x *execution) runActionStep(ctx context.Context, si int, nodes []workerapi.Node) []string {
	st := x.plan.Spec.Steps[si]
	start := time.Now().UTC()
	x.mu.Lock()
	var first []string
	for _, n := range nodes {
		if ns := x.nodes[n.Name]; !ns.started {
			ns.started = true
			first = append(first, n.Name)
		}
	}
	x.mu.Unlock()
	for _, n := range first {
		_ = x.rep.NodeStatus(x.rctx, n, store.ResultRunning, "")
	}
	report := func(n, status, msg string, outputs map[string]string, end *time.Time) {
		_ = x.rep.StepResult(x.rctx, workerapi.StepResult{
			StepIndex: si, StepID: st.ID, Node: n, Status: status, Attempts: 1, Outputs: outputs,
			Error: x.out.masker.mask(msg), StartedAt: &start, FinishedAt: end,
		})
	}
	for _, n := range nodes {
		report(n.Name, store.ResultRunning, "", nil, nil)
	}

	res := x.action(ctx, si, st)

	end := time.Now().UTC()
	x.mu.Lock()
	if x.outputs[st.ID] == nil {
		x.outputs[st.ID] = map[string]map[string]string{}
	}
	if x.results[si] == nil {
		x.results[si] = map[string]string{}
	}
	for _, n := range nodes {
		x.outputs[st.ID][n.Name] = res.Outputs
		x.results[si][n.Name] = res.Status
	}
	// A sync step moves later steps to the synced commit.
	if x.plan.Repositories == nil && len(res.Repositories) > 0 {
		x.plan.Repositories = map[string]workerapi.Repository{}
	}
	for name, r := range res.Repositories {
		x.plan.Repositories[name] = r
	}
	x.mu.Unlock()
	errMsg := ""
	if res.Status != store.ResultSucceeded {
		errMsg = res.Message
	}
	var failed []string
	for _, n := range nodes {
		report(n.Name, res.Status, errMsg, res.Outputs, &end)
		switch {
		case res.Status == store.ResultSucceeded:
		case ctx.Err() != nil:
			failed = append(failed, n.Name) // canceled: stop, but don't blame the node
		case st.OnError == jobs.OnErrorContinue:
		default:
			x.mu.Lock()
			x.nodes[n.Name].failed = true
			x.mu.Unlock()
			failed = append(failed, n.Name)
		}
	}
	if res.Status != store.ResultSucceeded && ctx.Err() == nil && st.OnError == jobs.OnErrorContinue {
		x.out.system(si, "", "step failed; continuing (on_error: continue)")
	}
	return failed
}

// action asks the server to carry out the step and waits for the result.
func (x *execution) action(ctx context.Context, si int, st jobs.Step) workerapi.ActionResult {
	fail := func(format string, args ...any) workerapi.ActionResult {
		msg := fmt.Sprintf(format, args...)
		x.out.system(si, "", "%s", msg)
		return workerapi.ActionResult{Done: true, Status: store.ResultFailed, Message: msg}
	}
	if x.actions == nil {
		return fail("this worker can't run %s steps", st.Kind())
	}
	req := workerapi.ActionRequest{ExecutionID: x.plan.ExecutionID, StepIndex: si}
	if st.Job != nil {
		req.Options = map[string]string{}
		for k, tmpl := range st.Job.Options {
			v, err := subst.Expand(tmpl, false, x.actionResolver())
			if err != nil {
				return fail("option %s: %v", k, err)
			}
			req.Options[k] = v
		}
	}
	switch {
	case st.Job != nil:
		x.out.system(si, "", "running job %s", st.Job.Name)
	case st.Sync != nil:
		x.out.system(si, "", "syncing %s", repoLabel(st.Sync.Repository))
	case st.Refresh != nil:
		x.out.system(si, "", "refreshing inventory %s", st.Refresh.Inventory)
	}

	sctx := ctx
	if d := time.Duration(st.Timeout); d > 0 {
		var cancel context.CancelFunc
		sctx, cancel = context.WithTimeoutCause(ctx, d, errTimedOut)
		defer cancel()
	}
	// While this step waits, another run can use its slot: a job step's
	// child may need this very worker (D-111).
	if x.r.Lend != nil {
		defer x.r.Lend()()
	}
	announced, errs := "", 0
	for {
		res, err := x.actions.StepAction(sctx, req)
		switch {
		case sctx.Err() != nil && errors.Is(context.Cause(sctx), errTimedOut) && ctx.Err() == nil:
			return fail("step timed out after %s", time.Duration(st.Timeout))
		case ctx.Err() != nil:
			return workerapi.ActionResult{Done: true, Status: store.ResultCanceled}
		case err != nil:
			if errs++; errs >= actionRetries {
				return fail("asking the server failed: %v", err)
			}
			select {
			case <-time.After(time.Duration(errs) * time.Second):
			case <-sctx.Done():
			}
			continue
		}
		errs = 0
		if res.ChildExecutionID != "" && res.ChildExecutionID != announced {
			announced = res.ChildExecutionID
			x.out.system(si, "", "started execution %s", res.ChildExecutionID)
		}
		if !res.Done {
			continue
		}
		if res.Message != "" {
			x.out.system(si, "", "%s", res.Message)
		}
		return res
	}
}

// actionResolver expands a job step's options: like a command's, but
// without a node; ${steps.<id>.outputs.<key>} needs the step's nodes to
// agree, or to be named.
func (x *execution) actionResolver() subst.Resolver {
	env := stepEnv{plan: x.plan, outputs: x.stepOutputs}
	return func(r subst.Ref) (string, error) {
		switch r.Namespace {
		case "node":
			return "", &subst.ErrUnresolved{Ref: r, Reason: "job steps run once, not per node"}
		case "steps":
			if parts := strings.Split(r.Path, "."); len(parts) == 3 && parts[1] == "outputs" {
				x.mu.Lock()
				nodes := maps.Clone(x.outputs[parts[0]])
				x.mu.Unlock()
				v, why := jobs.StepOutput(nodes, parts[0], parts[2])
				if why != "" {
					return "", &subst.ErrUnresolved{Ref: r, Reason: why}
				}
				return v, nil
			}
		}
		return env.resolve(r)
	}
}

func repoLabel(name string) string {
	if name == "" {
		return "the job's repository"
	}
	return "repository " + name
}
