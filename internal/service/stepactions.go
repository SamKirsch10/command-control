package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// Action steps (D-111): the engine calls these for an execution's job,
// sync and refresh steps. They run without a user, on the execution's
// behalf: whoever could change the job could already run these.

// StartStepChild starts the run a job or refresh step waits for.
func (s *Service) StartStepChild(ctx context.Context, ex store.Execution, step int, st jobs.Step, options map[string]string) (store.Execution, error) {
	ctx = context.WithoutCancel(ctx)
	if ex.ChainDepth >= triggers.MaxChainDepth {
		return store.Execution{}, conflict("too_deep", fmt.Sprintf("job steps and chains stop after %d levels", triggers.MaxChainDepth+1))
	}
	p, err := s.store.GetProject(ctx, ex.ProjectID)
	if err != nil {
		return store.Execution{}, err
	}
	parent := &stepParent{executionID: ex.ID, step: step, depth: ex.ChainDepth + 1}
	switch {
	case st.Job != nil:
		j, err := s.store.GetJobByName(ctx, p.ID, st.Job.Name)
		if errors.Is(err, store.ErrNotFound) {
			return store.Execution{}, notFound("job " + st.Job.Name)
		}
		if err != nil {
			return store.Execution{}, err
		}
		given := map[string][]string{}
		for k, v := range options {
			given[k] = []string{v}
		}
		by := runBy{name: ex.JobName + " · " + st.Label(), parentID: &parent.executionID, depth: parent.depth, parentStep: &parent.step}
		return s.startJob(ctx, p, j, TriggerStep, by, given)
	case st.Refresh != nil:
		inv, err := s.store.GetInventoryByName(ctx, p.ID, st.Refresh.Inventory)
		if errors.Is(err, store.ErrNotFound) {
			return store.Execution{}, notFound("inventory " + st.Refresh.Inventory)
		}
		if err != nil {
			return store.Execution{}, err
		}
		return s.queueInventorySync(ctx, p, inv, InventorySyncStep, nil, parent)
	}
	return store.Execution{}, fmt.Errorf("step %d isn't a job or refresh step", step)
}

// SyncStep syncs a sync step's repository now and returns the execution's
// repository pins with that repository at the synced commit.
func (s *Service) SyncStep(ctx context.Context, ex store.Execution, st jobs.Step) (map[string]store.PinnedRepository, store.RepositorySync, error) {
	ctx = context.WithoutCancel(ctx)
	pin, ok := lookupPinnedRepo(ex.Repositories, st.Sync.Repository)
	if !ok {
		return nil, store.RepositorySync{}, fmt.Errorf("the execution doesn't use repository %q", st.Sync.Repository)
	}
	p, err := s.store.GetProject(ctx, ex.ProjectID)
	if err != nil {
		return nil, store.RepositorySync{}, err
	}
	r, err := s.store.GetRepository(ctx, pin.ID)
	if err != nil {
		return nil, store.RepositorySync{}, err
	}
	rec, err := s.syncRepository(ctx, p, r, SyncStep, false)
	if err != nil {
		return nil, rec, err
	}
	if rec.Status != store.SyncSucceeded {
		return nil, rec, errors.New(rec.Error)
	}
	pins := map[string]store.PinnedRepository{}
	for name, cur := range ex.Repositories {
		if cur.ID == pin.ID {
			cur.Commit = rec.Commit
		}
		pins[name] = cur
	}
	return pins, rec, nil
}
