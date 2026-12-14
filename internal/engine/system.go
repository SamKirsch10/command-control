package engine

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// SystemHooks handle the results of system executions (inventory syncs)
// and finished jobs; the service implements them.
type SystemHooks interface {
	// InventoryResult applies ansible-inventory output and returns notes
	// for the execution's output.
	InventoryResult(ctx context.Context, ex store.Execution, data []byte) []string
	SystemFinished(ctx context.Context, ex store.Execution, status, msg string)
	// JobFinished evaluates a job execution's outputs and starts chained
	// jobs; it returns notes for the execution's output.
	JobFinished(ctx context.Context, ex store.Execution, status string) []string
	// StartStepChild starts the run a job or refresh step waits for (D-111).
	StartStepChild(ctx context.Context, ex store.Execution, step int, st jobs.Step, options map[string]string) (store.Execution, error)
	// SyncStep syncs a sync step's repository and returns the execution's
	// repository pins at the synced commit.
	SyncStep(ctx context.Context, ex store.Execution, st jobs.Step) (map[string]store.PinnedRepository, store.RepositorySync, error)
}

// SnapshotFunc returns the path of a repository commit's snapshot.
type SnapshotFunc func(ctx context.Context, repositoryID, commit string) (string, error)

// UseSystem connects system execution results and repository snapshots.
func (e *Engine) UseSystem(h SystemHooks, snapshots SnapshotFunc) {
	e.hooks, e.snapshots = h, snapshots
}

func pinned(ex store.Execution) map[string]workerapi.Repository {
	if len(ex.Repositories) == 0 {
		return nil
	}
	out := make(map[string]workerapi.Repository, len(ex.Repositories))
	for name, p := range ex.Repositories {
		out[name] = workerapi.Repository{ID: p.ID, Commit: p.Commit}
	}
	return out
}

// systemPlan builds the plan of an inventory sync: no targets, just the
// credentials it names and the repositories it reads.
func (e *Engine) systemPlan(ctx context.Context, ex store.Execution, project store.Project, spec jobs.Spec) (workerapi.Plan, error) {
	t := spec.InventorySync
	plan := workerapi.Plan{
		ExecutionID: ex.ID, Project: project.Name, Kind: ex.Kind, JobName: ex.JobName, Trigger: ex.Trigger,
		TriggeredBy: ex.TriggeredByName, Spec: spec, Repositories: pinned(ex), Credentials: map[string]*workerapi.Credential{},
	}
	for _, name := range append(append([]string(nil), t.VaultCredentials...), t.EnvCredentials...) {
		if plan.Credentials[name] != nil {
			continue
		}
		c, err := e.store.GetCredentialByName(ctx, ex.ProjectID, name)
		if err != nil {
			return workerapi.Plan{}, fmt.Errorf("credential %s: %w", name, err)
		}
		wc, err := e.decrypt(c)
		if err != nil {
			return workerapi.Plan{}, err
		}
		e.auditCredentialUse(ctx, ex, project, c.Name)
		plan.Credentials[name] = wc
		for _, v := range wc.Secrets {
			plan.Masks = append(plan.Masks, v)
		}
	}
	return plan, nil
}

// Snapshot opens a repository snapshot for an execution that pinned that
// commit; workers get nothing else.
func (e *Engine) Snapshot(ctx context.Context, executionID, repositoryID, commit string) (io.ReadCloser, error) {
	if e.snapshots == nil {
		return nil, fmt.Errorf("repository snapshots aren't available")
	}
	ex, err := e.store.GetExecution(ctx, executionID)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, p := range ex.Repositories {
		allowed = allowed || (p.ID == repositoryID && p.Commit == commit)
	}
	if !allowed {
		return nil, fmt.Errorf("execution %s doesn't use repository %s at %s", executionID, repositoryID, commit)
	}
	path, err := e.snapshots(ctx, repositoryID, commit)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (r *reporter) InventoryResult(ctx context.Context, data []byte) error {
	if r.ex.Kind != store.KindSystem || r.e.hooks == nil {
		return nil
	}
	for _, note := range r.e.hooks.InventoryResult(ctx, r.ex, data) {
		r.e.systemMessage(ctx, r.ex.ID, note)
	}
	return nil
}
