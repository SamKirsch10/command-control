// Package engine is the server side of execution (sdd/execution.md): it
// hands queued executions to workers as fully resolved plans, records their
// progress, and handles cancellation and recovery.
//
// Workers claim work with a conditional status update (queued ->
// dispatched), so an execution can't be dispatched twice. The embedded
// worker calls the engine in-process through Gateway; remote workers reach
// the same code over gRPC (internal/workergw).
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/inventory/filter"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// Engine dispatches and tracks executions.
type Engine struct {
	store   store.Store
	keyring *secrets.Keyring
	logs    logstore.Store
	hub     *logstore.Hub
	logger  *slog.Logger
	metrics *metrics

	// claimMu serializes claims so concurrency limits see a consistent count.
	claimMu      sync.Mutex
	stepActionMu sync.Mutex

	wakeMu sync.Mutex
	wake   chan struct{}

	cancelMu sync.Mutex
	cancels  map[string]chan struct{}

	workersMu sync.Mutex
	workers   map[string]*liveWorker

	// LeaseTimeout requeues dispatched executions their worker never
	// started (EXE-2); LostAfter marks a disconnected worker's executions
	// lost (D-052); TimeoutGrace is the buffer past Spec.Timeout before the
	// server requests cancellation (2*TimeoutGrace finishes as timed_out).
	LeaseTimeout time.Duration
	LostAfter    time.Duration
	TimeoutGrace time.Duration

	startedAt time.Time

	hooks     SystemHooks
	snapshots SnapshotFunc
}

// pollInterval bounds how long a waiting worker goes without re-checking the queue.
const pollInterval = 2 * time.Second

// New creates an Engine. reg may be nil.
func New(st store.Store, keyring *secrets.Keyring, logs logstore.Store, hub *logstore.Hub, logger *slog.Logger, reg prometheus.Registerer) *Engine {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Engine{
		store: st, keyring: keyring, logs: logs, hub: hub, logger: logger, metrics: newMetrics(reg),
		wake: make(chan struct{}), cancels: map[string]chan struct{}{}, workers: map[string]*liveWorker{},
		LeaseTimeout: time.Minute, LostAfter: 5 * time.Minute, TimeoutGrace: 30 * time.Second, startedAt: time.Now(),
	}
}

// Notify wakes waiting workers, e.g. after an execution was queued.
func (e *Engine) Notify() {
	e.Wake()
	if e.hub != nil {
		e.hub.Signal(logstore.SignalWake, "") // workers on other servers too
	}
}

// Wake wakes this server's idle workers only (another server's
// SignalWake).
func (e *Engine) Wake() {
	e.wakeMu.Lock()
	close(e.wake)
	e.wake = make(chan struct{})
	e.wakeMu.Unlock()
}

// SignalWorkerRevoked tells other servers sharing the database to drop any
// open session for workerID.
func (e *Engine) SignalWorkerRevoked(workerID string) {
	if e.hub != nil {
		e.hub.Signal(logstore.SignalWorkerRevoke, workerID)
	}
}

func (e *Engine) waitChan() <-chan struct{} {
	e.wakeMu.Lock()
	defer e.wakeMu.Unlock()
	return e.wake
}

// Gateway returns the in-process gateway for the embedded worker, which
// counts as connected from now on.
func (e *Engine) Gateway(info workerapi.WorkerInfo) workerapi.Gateway {
	info.Embedded = true
	e.Connect(info)
	return &localGateway{e: e, info: info}
}

type localGateway struct {
	e    *Engine
	info workerapi.WorkerInfo
}

func (g *localGateway) Next(ctx context.Context) (workerapi.Assignment, workerapi.Reporter, error) {
	return g.e.Next(ctx, g.info)
}

// Next blocks until an execution is dispatched to the worker or ctx ends.
func (e *Engine) Next(ctx context.Context, info workerapi.WorkerInfo) (workerapi.Assignment, workerapi.Reporter, error) {
	for {
		wake := e.waitChan()
		a, rep, err := e.claim(ctx, info)
		if err != nil || rep != nil {
			return a, rep, err
		}
		select {
		case <-ctx.Done():
			return workerapi.Assignment{}, nil, ctx.Err()
		case <-wake:
		case <-time.After(pollInterval):
		}
	}
}

// avoidFor is how long a lost execution's retry waits for a worker other
// than the one that lost it (RTY-3).
const avoidFor = 30 * time.Second

// claim dispatches the oldest execution the worker can run, if any.
func (e *Engine) claim(ctx context.Context, info workerapi.WorkerInfo) (workerapi.Assignment, workerapi.Reporter, error) {
	worker := info.Name
	for {
		ex, spec, ok, err := e.claimNext(ctx, info)
		if err != nil || !ok {
			return workerapi.Assignment{}, nil, err
		}
		plan, err := e.buildPlan(ctx, ex, spec)
		if err != nil {
			e.failEarly(ctx, ex, err)
			continue
		}
		cancel := e.CancelSignal(ex.ID)
		if cur, err := e.store.GetExecution(ctx, ex.ID); err == nil && cur.CancelRequested {
			e.closeCancel(ex.ID) // cancelled between queueing and now
		}
		e.metrics.started.Inc()
		e.publish(ex.ID, logstore.Event{Status: store.ExecDispatched})
		ex.Worker = worker
		return workerapi.Assignment{Plan: plan, Cancel: cancel, Snapshots: e, Actions: e}, &reporter{e: e, ex: ex, worker: worker, start: time.Now()}, nil
	}
}

// claimNext holds claimMu across queue selection, limit checks, and
// MarkExecutionDispatched, releasing claimMu before buildPlan runs.
func (e *Engine) claimNext(ctx context.Context, info workerapi.WorkerInfo) (store.Execution, jobs.Spec, bool, error) {
	const pageSize = 100
	worker := info.Name
	e.claimMu.Lock()
	defer e.claimMu.Unlock()

	heldJobs := map[string]bool{}
	heldProjects := map[string]bool{}
	projects := map[string]store.Project{}
	afterID := ""
	totalQueued := 0

	for {
		queued, err := e.store.ListQueuedExecutionsAfter(ctx, afterID, pageSize)
		if err != nil {
			return store.Execution{}, jobs.Spec{}, false, err
		}
		totalQueued += len(queued)
		e.metrics.queueDepth.Set(float64(totalQueued))
		for _, ex := range queued {
			if ex.Kind != store.KindSystem && heldProjects[ex.ProjectID] {
				continue
			}
			if ex.JobID != nil && heldJobs[*ex.JobID] {
				continue
			}
			spec, err := jobs.DecodeJSON(ex.Spec)
			if err != nil {
				e.failEarly(ctx, ex, fmt.Errorf("stored job spec is invalid: %w", err))
				continue
			}
			if info.Ineligible(spec) != "" {
				continue
			}
			if ex.AvoidWorker == worker && time.Since(ex.QueuedAt) < avoidFor && e.othersCanRun(ctx, worker, spec) {
				continue
			}
			proj, ok := projects[ex.ProjectID]
			if !ok {
				proj, err = e.store.GetProject(ctx, ex.ProjectID)
				if err != nil {
					if errors.Is(err, store.ErrNotFound) {
						e.failEarly(ctx, ex, err)
						continue
					}
					return store.Execution{}, jobs.Spec{}, false, err
				}
				projects[ex.ProjectID] = proj
			}
			dispatched, limitedJob, limitedProj, err := e.dispatchWithinLimits(ctx, ex, spec, proj, worker)
			if err != nil {
				return store.Execution{}, jobs.Spec{}, false, err
			}
			if limitedProj {
				heldProjects[ex.ProjectID] = true
				continue
			}
			if limitedJob && ex.JobID != nil {
				heldJobs[*ex.JobID] = true
				continue
			}
			if !dispatched {
				continue // claimed or cancelled meanwhile
			}
			return ex, spec, true, nil
		}
		if len(queued) < pageSize {
			break
		}
		afterID = queued[len(queued)-1].ID
	}
	return store.Execution{}, jobs.Spec{}, false, nil
}

// dispatchWithinLimits marks an execution dispatched to worker unless its
// project or job is at its concurrency limit (D-033, D-102). When both apply,
// locks are always taken project-first then job to preserve lock ordering.
func (e *Engine) dispatchWithinLimits(ctx context.Context, ex store.Execution, spec jobs.Spec, proj store.Project, worker string) (dispatched, limitedJob, limitedProj bool, err error) {
	checkProj := ex.Kind != store.KindSystem && proj.MaxConcurrent > 0
	checkJob := ex.JobID != nil && (spec.Concurrency == jobs.ConcurrencyQueue || spec.MaxConcurrent > 0)
	mark := func() error {
		dispatched, err = e.store.MarkExecutionDispatched(ctx, ex.ID, worker, store.Now())
		return err
	}
	if !checkProj && !checkJob {
		return dispatched, false, false, mark()
	}
	runLocked := func() error {
		if checkProj {
			ok, err := e.withinProjectLimit(ctx, proj)
			if err != nil || !ok {
				limitedProj = !ok
				return err
			}
		}
		if checkJob {
			ok, err := e.withinLimits(ctx, ex, spec)
			if err != nil || !ok {
				limitedJob = !ok
				return err
			}
		}
		return mark()
	}
	if checkJob {
		inner := runLocked
		runLocked = func() error { return e.store.WithLock(ctx, "job:"+*ex.JobID, inner) }
	}
	if checkProj {
		inner := runLocked
		runLocked = func() error { return e.store.WithLock(ctx, "project:"+ex.ProjectID, inner) }
	}
	err = runLocked()
	return dispatched, limitedJob, limitedProj, err
}

func (e *Engine) withinProjectLimit(ctx context.Context, proj store.Project) (bool, error) {
	if proj.MaxConcurrent <= 0 {
		return true, nil
	}
	n, err := e.store.CountProjectExecutions(ctx, proj.ID)
	if err != nil {
		return false, err
	}
	return n < int64(proj.MaxConcurrent), nil
}

// withinLimits applies the job's concurrency policy and max_concurrent (D-033).
func (e *Engine) withinLimits(ctx context.Context, ex store.Execution, spec jobs.Spec) (bool, error) {
	if ex.JobID == nil || (spec.Concurrency != jobs.ConcurrencyQueue && spec.MaxConcurrent == 0) {
		return true, nil
	}
	c, err := e.store.CountJobExecutions(ctx, *ex.JobID)
	if err != nil {
		return false, err
	}
	if spec.Concurrency == jobs.ConcurrencyQueue && c.Active > 0 {
		return false, nil
	}
	if spec.MaxConcurrent > 0 && c.Active >= int64(spec.MaxConcurrent) {
		return false, nil
	}
	return true, nil
}

// buildPlan resolves targets and decrypts what the worker needs.
func (e *Engine) buildPlan(ctx context.Context, ex store.Execution, spec jobs.Spec) (workerapi.Plan, error) {
	project, err := e.store.GetProject(ctx, ex.ProjectID)
	if err != nil {
		return workerapi.Plan{}, err
	}
	if spec.InventorySync != nil {
		return e.systemPlan(ctx, ex, project, spec)
	}
	inv, err := e.store.GetInventoryByName(ctx, ex.ProjectID, spec.Targets.Inventory)
	if errors.Is(err, store.ErrNotFound) {
		return workerapi.Plan{}, fmt.Errorf("inventory %s doesn't exist", spec.Targets.Inventory)
	}
	if err != nil {
		return workerapi.Plan{}, err
	}
	options := map[string]string{}
	for k, v := range ex.Options {
		options[k] = v
	}
	var masks []string
	if ex.SecretOptions != "" {
		pt, err := e.keyring.Open(ex.SecretOptions, secrets.ExecutionAAD(ex.ID))
		if err != nil {
			return workerapi.Plan{}, fmt.Errorf("secret options: %w", err)
		}
		var sec map[string]string
		if err := json.Unmarshal(pt, &sec); err != nil {
			return workerapi.Plan{}, fmt.Errorf("secret options: %w", err)
		}
		for k, v := range sec {
			options[k] = v
			masks = append(masks, v)
		}
	}
	// node-filter options narrow the target filter, and a node-list option
	// the nodes it matches (D-047).
	targetFilter := spec.TargetFilter(options)
	expr, err := filter.Parse(targetFilter)
	if err != nil {
		return workerapi.Plan{}, fmt.Errorf("target filter: %w", err)
	}
	var only map[string]bool
	for _, o := range spec.Options {
		if o.Type == jobs.OptionNodeList && options[o.Name] != "" {
			only = map[string]bool{}
			for _, n := range strings.Split(options[o.Name], ",") {
				only[strings.TrimSpace(n)] = true
			}
		}
	}

	all, err := e.store.ListNodes(ctx, inv.ID)
	if err != nil {
		return workerapi.Plan{}, err
	}
	creds, err := e.store.ListCredentials(ctx, ex.ProjectID)
	if err != nil {
		return workerapi.Plan{}, err
	}
	credsByID := make(map[string]store.Credential, len(creds))
	for _, c := range creds {
		credsByID[c.ID] = c
	}
	decrypted := map[string]*workerapi.Credential{}

	hostKeys, err := e.store.ListHostKeys(ctx, ex.ProjectID)
	if err != nil {
		return workerapi.Plan{}, err
	}
	type hostPort struct {
		host string
		port int
	}
	knownKeys := make(map[hostPort]string, len(hostKeys))
	for _, k := range hostKeys {
		knownKeys[hostPort{k.Host, k.Port}] = k.PublicKey
	}

	var nodes []workerapi.Node
	for _, n := range all {
		if !expr.Match(filter.Target{Name: n.Name, Hostname: n.Hostname, Tags: n.Tags, Attributes: n.Attributes}) {
			continue
		}
		if only != nil && !only[n.Name] {
			continue
		}
		username, port, cred := inventory.Effective(n, inv, credsByID)
		node := workerapi.Node{
			Name: n.Name, Hostname: n.Hostname, Port: port, OwnPort: n.Port != nil, Username: username, Tags: n.Tags,
			Attributes: n.Attributes, HostKeyPolicy: inv.HostKeyPolicy,
		}
		if n.HostKey != "" {
			node.HostKeys = append(node.HostKeys, n.HostKey)
		}
		if pk, ok := knownKeys[hostPort{n.Hostname, port}]; ok {
			node.HostKeys = append(node.HostKeys, pk)
		}
		if cred != nil {
			wc, ok := decrypted[cred.ID]
			if !ok {
				if wc, err = e.decrypt(*cred); err != nil {
					return workerapi.Plan{}, err
				}
				e.auditCredentialUse(ctx, ex, project, cred.Name)
				decrypted[cred.ID] = wc
				for _, v := range wc.Secrets {
					masks = append(masks, v)
				}
			}
			node.Credential = wc
		}
		nodes = append(nodes, node)
	}
	if len(nodes) == 0 {
		return workerapi.Plan{}, fmt.Errorf("no nodes in inventory %s match the targets (filter %q)", inv.Name, targetFilter)
	}

	// Credentials Ansible steps name (vault passwords, registry logins).
	byName := make(map[string]store.Credential, len(creds))
	for _, c := range creds {
		byName[strings.ToLower(c.Name)] = c
	}
	stepCreds := map[string]*workerapi.Credential{}
	for _, st := range spec.Steps {
		if st.Ansible == nil {
			continue
		}
		names := append([]string(nil), st.Ansible.VaultCredentials...)
		if st.Ansible.RegistryCredential != "" {
			names = append(names, st.Ansible.RegistryCredential)
		}
		for _, name := range names {
			if stepCreds[name] != nil {
				continue
			}
			c, ok := byName[strings.ToLower(name)]
			if !ok {
				return workerapi.Plan{}, fmt.Errorf("credential %s no longer exists", name)
			}
			wc, ok := decrypted[c.ID]
			if !ok {
				if wc, err = e.decrypt(c); err != nil {
					return workerapi.Plan{}, err
				}
				e.auditCredentialUse(ctx, ex, project, c.Name)
				decrypted[c.ID] = wc
				for _, v := range wc.Secrets {
					masks = append(masks, v)
				}
			}
			stepCreds[name] = wc
		}
	}
	// A requeued execution resolves its targets again.
	if err := e.store.WithTx(ctx, func(q store.Queries) error {
		if err := q.DeleteExecutionNodes(ctx, ex.ID); err != nil {
			return err
		}
		for i, n := range nodes {
			if err := q.CreateExecutionNode(ctx, store.ExecutionNode{
				ExecutionID: ex.ID, Name: n.Name, Position: i, Hostname: n.Hostname, Status: store.ResultPending,
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return workerapi.Plan{}, err
	}
	return workerapi.Plan{
		ExecutionID: ex.ID, Project: project.Name, Kind: ex.Kind, JobName: ex.JobName, Trigger: ex.Trigger,
		TriggeredBy: ex.TriggeredByName, Spec: spec, Options: options, Nodes: nodes, Credentials: stepCreds, Masks: masks,
		Repositories: pinned(ex),
	}, nil
}

// auditCredentialUse records that an execution's plan decrypted a
// credential (SEC-AU1), on behalf of whoever started the execution.
func (e *Engine) auditCredentialUse(ctx context.Context, ex store.Execution, p store.Project, credential string) {
	ev := store.AuditEvent{ActorName: ex.TriggeredByName, Action: "credential.use", ResourceType: "credential", ResourceName: credential,
		ProjectID: p.ID, ProjectName: p.Name, Details: map[string]any{"execution": ex.ID, "job": ex.JobName, "kind": ex.Kind}}
	switch {
	case ex.TriggeredBy != nil:
		ev.ActorID, ev.ActorType = *ex.TriggeredBy, store.ActorUser
	case ex.TriggerID != "":
		ev.ActorID, ev.ActorType, ev.ActorName = ex.TriggerID, store.ActorTrigger, ex.Trigger+" "+ex.TriggeredByName
	default:
		ev.ActorType, ev.ActorName = store.ActorSystem, "command-control"
	}
	if err := e.store.CreateAuditEvent(context.WithoutCancel(ctx), ev); err != nil {
		e.logger.Error("recording audit event", "action", ev.Action, "error", err)
	}
}

func (e *Engine) decrypt(c store.Credential) (*workerapi.Credential, error) {
	pt, err := e.keyring.Open(c.SecretData, secrets.CredentialAAD(c.ID))
	if err != nil {
		return nil, fmt.Errorf("credential %s: %w", c.Name, err)
	}
	var sec map[string]string
	if err := json.Unmarshal(pt, &sec); err != nil {
		return nil, fmt.Errorf("credential %s: %w", c.Name, err)
	}
	return &workerapi.Credential{Name: c.Name, Type: c.Type, Fields: c.Fields, Secrets: sec}, nil
}

// failEarly fails an execution that couldn't start.
func (e *Engine) failEarly(ctx context.Context, ex store.Execution, cause error) {
	e.logger.Warn("execution failed before starting", "execution", ex.ID, "error", cause)
	e.systemMessage(ctx, ex.ID, "could not start: "+cause.Error())
	e.finish(ctx, ex.ID, store.ExecFailed, cause.Error())
}

// finish marks an execution done, closes its output and tells viewers. The
// output of a lost execution stays open: its worker may still deliver
// buffered output when it reconnects (D-052).
func (e *Engine) finish(ctx context.Context, id, status, msg string) bool {
	if !store.ExecutionFinished(status) {
		e.logger.Error("ignoring non-terminal execution status", "execution", id, "status", status)
		return false
	}
	ok, err := e.store.FinishExecution(ctx, id, status, msg, store.Now())
	if err != nil {
		e.logger.Error("finishing execution", "execution", id, "error", err)
	}
	var ex store.Execution
	loaded := false
	if ok && e.hooks != nil {
		ex, err = e.store.GetExecution(ctx, id)
		loaded = err == nil
	}
	if loaded && ex.Kind == store.KindJob {
		// Job outputs and chained jobs, noted before the output closes.
		for _, note := range e.hooks.JobFinished(ctx, ex, status) {
			e.systemMessage(ctx, id, note)
		}
	}
	if ok && status != store.ExecLost {
		if err := e.logs.Finalize(ctx, id); err != nil {
			e.logger.Error("finalizing output", "execution", id, "error", err)
		}
	}
	e.closeCancel(id)
	e.unregisterCancel(id)
	if ok {
		// In the background: Cancel, which may have called finish, holds
		// the claim lock that cancelling a child takes.
		go e.cancelStepChildren(context.WithoutCancel(ctx), id, "its parent run finished "+status)
	}
	if ok {
		e.metrics.finished.WithLabelValues(status).Inc()
		e.publish(id, logstore.Event{Status: status})
		e.Notify() // queued executions may be waiting on this one
		if loaded && ex.Kind == store.KindSystem {
			e.hooks.SystemFinished(ctx, ex, status, msg)
		}
	}
	return ok
}

// systemMessage appends a command-control message after any worker output.
func (e *Engine) systemMessage(ctx context.Context, id, msg string) {
	last, err := e.logs.LastSeq(ctx, id)
	if err != nil {
		e.logger.Error("reading output", "execution", id, "error", err)
		return
	}
	c := logstore.Chunk{Seq: last + 1, Time: time.Now().UTC(), Step: -1, Stream: logstore.System, Data: msg + "\n"}
	if err := e.logs.Append(ctx, id, []logstore.Chunk{c}); err == nil {
		e.publish(id, logstore.Event{Chunks: []logstore.Chunk{c}})
	}
}

func (e *Engine) publish(id string, ev logstore.Event) {
	if e.hub != nil {
		e.hub.Publish(id, ev)
	}
}

// Cancel cancels an execution: queued ones immediately, running ones by
// signalling their worker. It returns false if the execution already finished.
func (e *Engine) Cancel(ctx context.Context, id string) (bool, error) {
	e.claimMu.Lock() // a claim in progress sees the request
	defer e.claimMu.Unlock()
	ok, err := e.store.RequestExecutionCancel(ctx, id)
	if err != nil || !ok {
		return false, err
	}
	ex, err := e.store.GetExecution(ctx, id)
	if err != nil {
		return false, err
	}
	if ex.Status == store.ExecQueued {
		e.systemMessage(ctx, id, "canceled before it started")
		e.finish(ctx, id, store.ExecCanceled, "canceled before it started")
		return true, nil
	}
	e.closeCancel(id)
	if e.hub != nil {
		e.hub.Signal(logstore.SignalCancel, id) // the worker may be on another server
	}
	return true, nil
}

// CancelRequested passes on a cancel another server took (SignalCancel)
// to this server's worker sessions.
func (e *Engine) CancelRequested(id string) { e.closeCancel(id) }

// Recover marks executions a worker was running as lost, e.g. after the
// embedded worker's process restarted (EXE-3). Unstarted dispatched runs are
// queued again.
func (e *Engine) Recover(ctx context.Context, worker string) error {
	active, err := e.store.ListActiveExecutionsForWorker(ctx, worker)
	if err != nil {
		return err
	}
	for _, ex := range active {
		if ex.Status == store.ExecDispatched {
			e.RequeueDispatched(ctx, ex, "queued again: the worker stopped before starting this execution")
			continue
		}
		e.MarkLost(ctx, ex, "lost: the worker stopped while this execution was running")
	}
	return nil
}

// UnregisterCancel drops any cached cancel channel for id.
func (e *Engine) UnregisterCancel(id string) { e.unregisterCancel(id) }

// CancelSignal returns a channel that is closed when the execution is
// cancelled.
func (e *Engine) CancelSignal(id string) <-chan struct{} {
	e.cancelMu.Lock()
	defer e.cancelMu.Unlock()
	ch, ok := e.cancels[id]
	if !ok {
		ch = make(chan struct{})
		e.cancels[id] = ch
	}
	return ch
}

func (e *Engine) closeCancel(id string) {
	e.cancelMu.Lock()
	defer e.cancelMu.Unlock()
	if ch, ok := e.cancels[id]; ok {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

func (e *Engine) unregisterCancel(id string) {
	e.cancelMu.Lock()
	defer e.cancelMu.Unlock()
	delete(e.cancels, id)
}

// --- reporter

// reporter records one execution's progress.
type reporter struct {
	e      *Engine
	ex     store.Execution
	worker string
	start  time.Time
}

// ReporterFor returns the reporter of an execution dispatched to worker,
// for progress reported over the network.
func (e *Engine) ReporterFor(ctx context.Context, id, worker string) (workerapi.Reporter, error) {
	ex, err := e.store.GetExecution(ctx, id)
	if err != nil {
		return nil, err
	}
	if ex.Worker != worker {
		return nil, workerapi.ErrLeaseLost
	}
	start := time.Now()
	if ex.StartedAt != nil {
		start = *ex.StartedAt
	}
	return &reporter{e: e, ex: ex, worker: worker, start: start}, nil
}

func (r *reporter) Started(ctx context.Context) error {
	ok, err := r.e.store.MarkExecutionRunning(ctx, r.ex.ID, r.worker, store.Now())
	if err != nil {
		return err
	}
	if ok {
		r.e.publish(r.ex.ID, logstore.Event{Status: store.ExecRunning})
		return nil
	}
	// Already running on this worker (a repeated report) is fine; anything
	// else means the lease is gone.
	cur, err := r.e.store.GetExecution(ctx, r.ex.ID)
	if err != nil {
		return err
	}
	if cur.Status == store.ExecRunning && cur.Worker == r.worker {
		return nil
	}
	return workerapi.ErrLeaseLost
}

func (r *reporter) NodeStatus(ctx context.Context, node, status, errMsg string) error {
	n := store.ExecutionNode{ExecutionID: r.ex.ID, Name: node, Status: status, Error: errMsg}
	now := store.Now()
	if status == store.ResultRunning {
		n.StartedAt = &now
	} else {
		n.FinishedAt = &now
	}
	err := r.e.store.UpdateExecutionNode(ctx, n)
	r.e.publish(r.ex.ID, logstore.Event{Status: "progress"})
	return err
}

func (r *reporter) StepResult(ctx context.Context, s workerapi.StepResult) error {
	if s.StartedAt != nil && s.FinishedAt != nil {
		r.e.metrics.stepDuration.Observe(s.FinishedAt.Sub(*s.StartedAt).Seconds())
	}
	err := r.e.store.UpsertStepResult(ctx, store.StepResult{
		ExecutionID: r.ex.ID, StepIndex: s.StepIndex, StepID: s.StepID, NodeName: s.Node, Status: s.Status,
		ExitCode: s.ExitCode, Attempts: s.Attempts, Outputs: s.Outputs, Error: s.Error,
		StartedAt: s.StartedAt, FinishedAt: s.FinishedAt,
	})
	r.e.publish(r.ex.ID, logstore.Event{Status: "progress"})
	return err
}

func (r *reporter) Output(ctx context.Context, chunks []logstore.Chunk) error {
	if err := r.e.logs.Append(ctx, r.ex.ID, chunks); err != nil {
		if errors.Is(err, logstore.ErrFinalized) {
			return nil // late output of an execution that already finished elsewhere
		}
		return err
	}
	r.e.publish(r.ex.ID, logstore.Event{Chunks: chunks})
	return nil
}

func (r *reporter) HostKeyLearned(ctx context.Context, host string, port int, key string) error {
	_, err := r.e.store.CreateHostKey(ctx, store.NewHostKey{
		ProjectID: r.ex.ProjectID, Host: host, Port: port, PublicKey: key, Fingerprint: secrets.SSHFingerprint(key),
	})
	if errors.Is(err, store.ErrConflict) {
		known, gerr := r.e.store.GetHostKey(ctx, r.ex.ProjectID, host, port)
		if gerr != nil {
			return gerr
		}
		if known.PublicKey != key {
			return fmt.Errorf("host key for %s:%d changed during TOFU", host, port)
		}
		return nil // learned concurrently with the same key
	}
	return err
}

func (r *reporter) Finished(ctx context.Context, status, msg string) error {
	r.e.metrics.duration.Observe(time.Since(r.start).Seconds())
	if r.e.finish(ctx, r.ex.ID, status, msg) {
		return nil
	}
	// The execution already ended, e.g. it was marked lost while its worker
	// was disconnected. Record the late result; the status stays (D-052).
	cur, err := r.e.store.GetExecution(ctx, r.ex.ID)
	if err != nil {
		return err
	}
	if cur.Status == store.ExecLost {
		note := "the worker reconnected and reported that the execution " + status
		if msg != "" {
			note += ": " + msg
		}
		r.e.systemMessage(ctx, r.ex.ID, note+" (the status stays lost)")
		if err := r.e.logs.Finalize(ctx, r.ex.ID); err != nil {
			r.e.logger.Error("finalizing output", "execution", r.ex.ID, "error", err)
		}
	}
	return nil
}

// --- metrics

type metrics struct {
	started          prometheus.Counter
	finished         *prometheus.CounterVec
	duration         prometheus.Histogram
	stepDuration     prometheus.Histogram
	queueDepth       prometheus.Gauge
	workersConnected prometheus.Gauge
}

func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		started: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: obs.MetricsNamespace, Name: "executions_started_total", Help: "Executions dispatched to a worker.",
		}),
		finished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: obs.MetricsNamespace, Name: "executions_total", Help: "Finished executions by status.",
		}, []string{"status"}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: obs.MetricsNamespace, Name: "execution_duration_seconds", Help: "Execution run time.",
			Buckets: prometheus.ExponentialBuckets(0.5, 2, 14),
		}),
		stepDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: obs.MetricsNamespace, Name: "step_duration_seconds", Help: "Step run time on a node.",
			Buckets: prometheus.ExponentialBuckets(0.1, 2, 14),
		}),
		queueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: obs.MetricsNamespace, Name: "queue_depth", Help: "Queued executions seen at the last claim.",
		}),
		workersConnected: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: obs.MetricsNamespace, Name: "workers_connected", Help: "Number of connected workers.",
		}),
	}
	if reg != nil {
		reg.MustRegister(m.started, m.finished, m.duration, m.stepDuration, m.queueDepth, m.workersConnected)
	}
	return m
}
