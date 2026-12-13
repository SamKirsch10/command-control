package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
)

// sweepInterval is how often Run looks for expired leases and lost workers.
const sweepInterval = 10 * time.Second

// Run requeues expired leases and marks the executions of workers that
// stayed disconnected as lost, until ctx ends.
func (e *Engine) Run(ctx context.Context) {
	t := time.NewTicker(sweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.Sweep(ctx)
		}
	}
}

// Sweep runs one round of maintenance.
func (e *Engine) Sweep(ctx context.Context) {
	if err := e.requeueExpired(ctx); err != nil && ctx.Err() == nil {
		e.logger.Error("requeueing expired leases", "error", err)
	}
	if err := e.markLostWorkers(ctx); err != nil && ctx.Err() == nil {
		e.logger.Error("checking for lost workers", "error", err)
	}
}

// requeueExpired puts back executions whose worker never confirmed the
// lease, e.g. because the connection broke while it was delivered (EXE-2).
func (e *Engine) requeueExpired(ctx context.Context) error {
	stale, err := e.store.ListStaleDispatchedExecutions(ctx, store.Now().Add(-e.LeaseTimeout))
	if err != nil {
		return err
	}
	for _, ex := range stale {
		ok, err := e.store.RequeueExecution(ctx, ex.ID, ex.Worker)
		if err != nil {
			return err
		}
		if ok {
			e.systemMessage(ctx, ex.ID, fmt.Sprintf("queued again: worker %s didn't start it within %s", ex.Worker, e.LeaseTimeout))
			e.publish(ex.ID, logstore.Event{Status: store.ExecQueued})
			e.Notify()
		}
	}
	return nil
}

// markLostWorkers marks the executions of remote workers that have been
// disconnected for longer than LostAfter as lost (D-052). The grace period
// starts no earlier than this server's start, so a server restart gives
// workers time to reconnect.
func (e *Engine) markLostWorkers(ctx context.Context) error {
	workers, err := e.store.ListWorkers(ctx)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, w := range workers {
		if e.Connected(w.Name) {
			continue
		}
		since := e.startedAt
		if w.LastSeenAt != nil && w.LastSeenAt.After(since) {
			since = *w.LastSeenAt
		}
		if now.Sub(since) < e.LostAfter {
			continue
		}
		active, err := e.store.ListActiveExecutionsForWorker(ctx, w.Name)
		if err != nil {
			return err
		}
		for _, ex := range active {
			if ex.Status == store.ExecDispatched {
				e.RequeueDispatched(ctx, ex, fmt.Sprintf("queued again: worker %s disconnected before starting it", w.Name))
				continue
			}
			e.MarkLost(ctx, ex, fmt.Sprintf("lost: worker %s has been disconnected since %s", w.Name, since.UTC().Format(time.RFC3339)))
		}
	}
	return nil
}
