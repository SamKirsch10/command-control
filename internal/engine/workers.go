package engine

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// liveWorker is a worker the engine has heard from.
type liveWorker struct {
	info      workerapi.WorkerInfo
	connected bool
	since     time.Time
}

// Connect records a worker as connected and returns a func that records
// its disconnection.
func (e *Engine) Connect(info workerapi.WorkerInfo) (disconnect func()) {
	e.workersMu.Lock()
	lw := &liveWorker{info: info, connected: true, since: time.Now()}
	e.workers[info.Name] = lw
	e.updateConnectedWorkersLocked()
	e.workersMu.Unlock()
	e.Notify()
	return func() {
		e.workersMu.Lock()
		defer e.workersMu.Unlock()
		if e.workers[info.Name] == lw {
			lw.connected, lw.since = false, time.Now()
			e.updateConnectedWorkersLocked()
		}
	}
}

func (e *Engine) updateConnectedWorkersLocked() {
	n := 0
	for _, lw := range e.workers {
		if lw.connected {
			n++
		}
	}
	e.metrics.workersConnected.Set(float64(n))
}

// Connected reports whether a worker is connected.
func (e *Engine) Connected(name string) bool {
	e.workersMu.Lock()
	defer e.workersMu.Unlock()
	lw := e.workers[name]
	return lw != nil && lw.connected
}

// ClusterConnected reports whether a worker is connected to this server or
// was seen recently by another server in the cluster.
func (e *Engine) ClusterConnected(ctx context.Context, name string) bool {
	if e.Connected(name) {
		return true
	}
	w, err := e.store.GetWorkerByName(ctx, name)
	if err != nil || w.RevokedAt != nil || w.LastSeenAt == nil {
		return false
	}
	return time.Since(*w.LastSeenAt) < e.LostAfter
}

func (e *Engine) liveWorkers(ctx context.Context) []workerapi.WorkerInfo {
	e.workersMu.Lock()
	local := make(map[string]*liveWorker, len(e.workers))
	var out []workerapi.WorkerInfo
	for n, lw := range e.workers {
		local[n] = lw
		if lw.connected {
			out = append(out, lw.info)
		}
	}
	e.workersMu.Unlock()

	dbWorkers, err := e.store.ListWorkers(ctx)
	if err != nil {
		return out
	}
	now := time.Now()
	for _, w := range dbWorkers {
		if w.RevokedAt != nil || w.LastSeenAt == nil || now.Sub(*w.LastSeenAt) >= e.LostAfter {
			continue
		}
		if lw, exists := local[w.Name]; exists {
			if lw.connected || !w.LastSeenAt.After(lw.since) {
				continue
			}
		}
		out = append(out, workerapi.WorkerInfo{
			Name:         w.Name,
			Labels:       w.EffectiveLabels(),
			Capabilities: w.Capabilities,
			Capacity:     w.Capacity,
		})
	}
	return out
}

// othersCanRun reports whether a connected worker other than name (on this or
// another HA server) could run spec.
func (e *Engine) othersCanRun(ctx context.Context, name string, spec jobs.Spec) bool {
	for _, wi := range e.liveWorkers(ctx) {
		if wi.Name != name && wi.Ineligible(spec) == "" {
			return true
		}
	}
	return false
}

// RequeueDispatched puts an unstarted dispatched execution back in the queue
// if it is still dispatched to the same worker (EXE-2).
func (e *Engine) RequeueDispatched(ctx context.Context, ex store.Execution, msg string) {
	ok, err := e.store.RequeueExecution(ctx, ex.ID, ex.Worker)
	if err != nil {
		e.logger.Error("requeueing dispatched execution", "execution", ex.ID, "worker", ex.Worker, "error", err)
		return
	}
	if ok {
		e.systemMessage(ctx, ex.ID, msg)
		e.publish(ex.ID, logstore.Event{Status: store.ExecQueued})
		e.Notify()
	}
}

// MarkLost marks an execution lost (EXE-3) and, if its job opts in with
// idempotent and retry_lost, queues a retry that prefers another worker
// (D-037).
func (e *Engine) MarkLost(ctx context.Context, ex store.Execution, msg string) {
	// Read the sealed secret options before finishing discards them.
	cur, err := e.store.GetExecution(ctx, ex.ID)
	if err == nil {
		ex = cur
	}
	if !e.finish(ctx, ex.ID, store.ExecLost, msg) {
		return
	}
	e.systemMessage(ctx, ex.ID, msg)
	e.logger.Warn("marked execution lost", "execution", ex.ID, "worker", ex.Worker)
	e.retryLost(ctx, ex)
}

func (e *Engine) retryLost(ctx context.Context, ex store.Execution) {
	spec, err := jobs.DecodeJSON(ex.Spec)
	if err != nil || !spec.Idempotent || spec.RetryLost == nil {
		return
	}
	attempt := 1
	for c := ex; c.Trigger == TriggerRetryLost && c.RetryOf != nil; attempt++ {
		if c, err = e.store.GetExecution(ctx, *c.RetryOf); err != nil {
			break
		}
	}
	if attempt > spec.RetryLost.Attempts {
		e.systemMessage(ctx, ex.ID, "not retrying: retry_lost attempts used up")
		return
	}
	id := store.NewID()
	sealed := ""
	if ex.SecretOptions != "" {
		pt, err := e.keyring.Open(ex.SecretOptions, secrets.ExecutionAAD(ex.ID))
		if err == nil {
			sealed, err = e.keyring.Seal(pt, secrets.ExecutionAAD(id))
		}
		if err != nil {
			e.systemMessage(ctx, ex.ID, "not retrying: "+err.Error())
			return
		}
	}
	retry, err := e.store.CreateExecution(ctx, store.NewExecution{
		ID: id, ProjectID: ex.ProjectID, JobID: ex.JobID, Kind: ex.Kind, JobName: ex.JobName, JobVersion: ex.JobVersion,
		Spec: ex.Spec, Options: ex.Options, SecretOptions: sealed, Trigger: TriggerRetryLost,
		TriggeredBy: ex.TriggeredBy, TriggeredByName: ex.TriggeredByName, RetryOf: &ex.ID, AvoidWorker: ex.Worker,
		Repositories: ex.Repositories, ParentExecutionID: ex.ParentExecutionID, ParentStep: ex.ParentStep,
		ChainDepth: ex.ChainDepth, TriggerID: ex.TriggerID,
	})
	if err != nil {
		e.logger.Error("queuing lost retry", "execution", ex.ID, "error", err)
		return
	}
	e.systemMessage(ctx, ex.ID, "retrying as "+retry.ID+" (retry_lost)")
	e.Notify()
}

// TriggerRetryLost is the trigger of automatic retries of lost executions.
const TriggerRetryLost = "retry_lost"

// LiveWorker is a worker the engine has heard from since it started.
type LiveWorker struct {
	Info      workerapi.WorkerInfo
	Connected bool
	// Since is when it connected or, if disconnected, when it disconnected.
	Since time.Time
}

// Workers lists workers seen since the engine started, by name.
func (e *Engine) Workers() []LiveWorker {
	e.workersMu.Lock()
	defer e.workersMu.Unlock()
	out := make([]LiveWorker, 0, len(e.workers))
	for _, lw := range e.workers {
		out = append(out, LiveWorker{Info: lw.info, Connected: lw.connected, Since: lw.since})
	}
	slices.SortFunc(out, func(a, b LiveWorker) int { return strings.Compare(a.Info.Name, b.Info.Name) })
	return out
}

// QueueReason explains why a queued execution isn't starting yet, or returns ""
// when an eligible worker exists and no concurrency limit is holding it.
func (e *Engine) QueueReason(ctx context.Context, ex store.Execution, spec jobs.Spec) string {
	if ex.Kind != store.KindSystem {
		if proj, err := e.store.GetProject(ctx, ex.ProjectID); err == nil && proj.MaxConcurrent > 0 {
			if cnt, err := e.store.CountProjectExecutions(ctx, ex.ProjectID); err == nil && cnt >= int64(proj.MaxConcurrent) {
				return fmt.Sprintf("project limit %d/%d reached", cnt, proj.MaxConcurrent)
			}
		}
	}
	if ex.JobID != nil && (spec.Concurrency == jobs.ConcurrencyQueue || spec.MaxConcurrent > 0) {
		if c, err := e.store.CountJobExecutions(ctx, *ex.JobID); err == nil {
			if spec.Concurrency == jobs.ConcurrencyQueue && c.Active > 0 {
				return "job concurrency limit reached"
			}
			if spec.MaxConcurrent > 0 && c.Active >= int64(spec.MaxConcurrent) {
				return fmt.Sprintf("job limit %d/%d reached", c.Active, spec.MaxConcurrent)
			}
		}
	}
	var reasons []string
	for _, wi := range e.liveWorkers(ctx) {
		r := wi.Ineligible(spec)
		if r == "" {
			return ""
		}
		if !slices.Contains(reasons, r) {
			reasons = append(reasons, r)
		}
	}
	if len(reasons) == 0 {
		return "no worker is connected"
	}
	return "no connected worker can run it: " + strings.Join(reasons, "; ")
}
