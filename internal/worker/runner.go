package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/executor"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

var (
	errCanceled = errors.New("canceled")
	errTimedOut = errors.New("timed out")
)

// Runner executes assignments.
type Runner struct {
	Executor executor.Executor
	Ansible  ansibleSettings
	Logger   *slog.Logger
	// Lend, when set, runs one more execution elsewhere on the worker until
	// the returned func is called: action steps lend their slot while they
	// wait (D-111).
	Lend func() (release func())

	repos repoCache
}

// SetRepoCache sets where repository snapshots are unpacked.
func (r *Runner) SetRepoCache(dir string) { r.repos.dir = dir }

// execution is the state of one running assignment.
type execution struct {
	r         *Runner
	plan      *workerapi.Plan
	rep       workerapi.Reporter
	snapshots workerapi.Snapshots
	actions   workerapi.Actions
	out       *sink
	// rctx is for reporting: it outlives cancellation of the run.
	rctx context.Context

	mu sync.Mutex
	// systemErr fails a system execution (an inventory sync).
	systemErr string
	nodes     map[string]*nodeState
	outputs   map[string]map[string]map[string]string // step id -> node -> outputs
	results   map[int]map[string]string               // step index -> node -> final status
}

type nodeState struct {
	node     workerapi.Node
	started  bool
	failed   bool
	finished bool

	connMu         sync.Mutex
	conn           executor.Conn
	insecureWarned bool
}

// Run executes one assignment to completion and reports the result.
func (r *Runner) Run(parent context.Context, a workerapi.Assignment, rep workerapi.Reporter) {
	plan := a.Plan
	rctx := context.WithoutCancel(parent)
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	watched := ctx // ctx is reassigned below; the watcher keeps its own copy
	go func() {
		select {
		case <-a.Cancel:
			cancel(errCanceled)
		case <-watched.Done():
		}
	}()
	if d := time.Duration(plan.Spec.Timeout); d > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeoutCause(ctx, d, errTimedOut)
		defer stop()
	}

	masks := append([]string(nil), plan.Masks...)
	x := &execution{
		r: r, plan: &plan, rep: rep, rctx: rctx, snapshots: a.Snapshots, actions: a.Actions,
		nodes: map[string]*nodeState{}, outputs: map[string]map[string]map[string]string{},
		results: map[int]map[string]string{},
	}
	x.out = newSink(rctx, rep, newMasker(masks))
	for _, n := range plan.Nodes {
		x.nodes[n.Name] = &nodeState{node: n}
	}
	if err := rep.Started(rctx); err != nil {
		if errors.Is(err, workerapi.ErrLeaseLost) {
			r.Logger.Warn("not running an execution that is no longer assigned to this worker", "execution", plan.ExecutionID, "error", err)
		} else {
			r.Logger.Error("reporting start; aborting execution", "execution", plan.ExecutionID, "error", err)
		}
		x.out.close()
		return
	}

	switch {
	case plan.Spec.InventorySync != nil:
		x.inventorySync(ctx)
	case plan.Spec.Strategy.Order == jobs.OrderNodeFirst:
		x.nodeFirst(ctx)
	default:
		x.stepFirst(ctx)
	}

	status, msg := x.finish(ctx)
	x.out.close()
	for _, ns := range x.nodes {
		ns.connMu.Lock()
		if ns.conn != nil {
			ns.conn.Close()
			ns.conn = nil
		}
		ns.connMu.Unlock()
	}
	if err := rep.Finished(rctx, status, x.out.masker.mask(msg)); err != nil {
		r.Logger.Error("reporting finish", "execution", plan.ExecutionID, "error", err)
	}
}

func (x *execution) parallelism() int {
	p := x.plan.Spec.Strategy.Parallelism
	if p < 1 {
		return 1
	}
	return p
}

// stepFirst runs each step on every remaining node before the next step (D-042).
func (x *execution) stepFirst(ctx context.Context) {
	active := append([]workerapi.Node(nil), x.plan.Nodes...)
	stopOnFailure := x.plan.Spec.Strategy.NodeFailure == jobs.NodeFailureStop
	for si := range x.plan.Spec.Steps {
		if ctx.Err() != nil || len(active) == 0 {
			return
		}
		if st := x.plan.Spec.Steps[si]; st.Ansible != nil || st.IsAction() {
			// One ansible-playbook run covers every node (it parallelizes
			// itself); the server carries out job, sync and refresh steps once.
			var failed []string
			if st.IsAction() {
				failed = x.runActionStep(ctx, si, active)
			} else {
				failed = x.runAnsibleStep(ctx, si, active)
			}
			if len(failed) > 0 {
				if stopOnFailure {
					x.out.system(-1, "", "stopping: step %q failed on %s (node_failure: stop)", x.plan.Spec.Steps[si].Label(), strings.Join(failed, ", "))
					return
				}
				active = removeNodes(active, failed)
			}
			continue
		}
		sem := make(chan struct{}, x.parallelism())
		var wg sync.WaitGroup
		var mu sync.Mutex
		var failed []string
		for _, n := range active {
			sem <- struct{}{}
			if ctx.Err() != nil {
				<-sem
				break
			}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				if !x.runStep(ctx, si, n.Name) {
					mu.Lock()
					failed = append(failed, n.Name)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(failed) > 0 {
			if stopOnFailure {
				x.out.system(-1, "", "stopping: step %q failed on %s (node_failure: stop)", x.plan.Spec.Steps[si].Label(), strings.Join(failed, ", "))
				return
			}
			active = removeNodes(active, failed)
		}
	}
}

// nodeFirst runs all steps on a node before moving on, with up to
// parallelism nodes in flight (D-042).
func (x *execution) nodeFirst(ctx context.Context) {
	stopOnFailure := x.plan.Spec.Strategy.NodeFailure == jobs.NodeFailureStop
	var stopped sync.Once
	stopCtx, stop := context.WithCancel(ctx)
	defer stop()
	sem := make(chan struct{}, x.parallelism())
	var wg sync.WaitGroup
	for _, n := range x.plan.Nodes {
		sem <- struct{}{}
		if stopCtx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			for si := range x.plan.Spec.Steps {
				if ctx.Err() != nil {
					return
				}
				ok := true
				if x.plan.Spec.Steps[si].Ansible != nil {
					ok = len(x.runAnsibleStep(ctx, si, []workerapi.Node{n})) == 0
				} else {
					ok = x.runStep(ctx, si, n.Name)
				}
				if !ok {
					if stopOnFailure {
						stopped.Do(func() {
							x.out.system(-1, "", "stopping: node %s failed (node_failure: stop); in-flight nodes finish", n.Name)
							stop() // no new nodes start; running ones complete
						})
					}
					return
				}
			}
		}()
	}
	wg.Wait()
}

func removeNodes(nodes []workerapi.Node, names []string) []workerapi.Node {
	drop := map[string]bool{}
	for _, n := range names {
		drop[n] = true
	}
	var out []workerapi.Node
	for _, n := range nodes {
		if !drop[n.Name] {
			out = append(out, n)
		}
	}
	return out
}

// runStep runs step si on a node, with retries. It returns false if the
// node failed (a failure with on_error: continue doesn't count).
func (x *execution) runStep(ctx context.Context, si int, nodeName string) bool {
	st := x.plan.Spec.Steps[si]
	x.mu.Lock()
	ns := x.nodes[nodeName]
	first := !ns.started
	ns.started = true
	x.mu.Unlock()
	if first {
		_ = x.rep.NodeStatus(x.rctx, nodeName, store.ResultRunning, "")
	}

	attempts := 1
	if st.OnError == jobs.OnErrorRetry && st.Retry != nil {
		attempts = 1 + st.Retry.Attempts
	}
	var status, errMsg string
	var code *int
	var outputs map[string]string
	start := time.Now().UTC()
	used := 0
	for attempt := 1; attempt <= attempts; attempt++ {
		used = attempt
		_ = x.rep.StepResult(x.rctx, workerapi.StepResult{
			StepIndex: si, StepID: st.ID, Node: nodeName, Status: store.ResultRunning, Attempts: attempt, StartedAt: &start,
		})
		status, code, outputs, errMsg = x.attempt(ctx, si, ns)
		if status == store.ResultSucceeded || attempt == attempts || ctx.Err() != nil {
			break
		}
		delay := time.Duration(0)
		if st.Retry != nil {
			delay = time.Duration(st.Retry.Delay)
		}
		x.out.system(si, nodeName, "attempt %d of %d failed; retrying in %s", attempt, attempts, delay)
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
	}
	end := time.Now().UTC()
	x.mu.Lock()
	if x.outputs[st.ID] == nil {
		x.outputs[st.ID] = map[string]map[string]string{}
	}
	x.outputs[st.ID][nodeName] = outputs
	if x.results[si] == nil {
		x.results[si] = map[string]string{}
	}
	x.results[si][nodeName] = status
	x.mu.Unlock()
	_ = x.rep.StepResult(x.rctx, workerapi.StepResult{
		StepIndex: si, StepID: st.ID, Node: nodeName, Status: status, ExitCode: code, Attempts: used,
		Outputs: outputs, Error: x.out.masker.mask(errMsg), StartedAt: &start, FinishedAt: &end,
	})

	if status == store.ResultSucceeded {
		return true
	}
	if ctx.Err() != nil {
		return false // cancelled or job timed out: the node isn't at fault
	}
	if status == store.ResultFailed && st.OnError == jobs.OnErrorContinue {
		x.out.system(si, nodeName, "step failed; continuing (on_error: continue)")
		return true
	}
	x.mu.Lock()
	ns.failed = true
	x.mu.Unlock()
	return false
}

// attempt runs one try of a step on a node.
func (x *execution) attempt(ctx context.Context, si int, ns *nodeState) (status string, code *int, outputs map[string]string, errMsg string) {
	st := x.plan.Spec.Steps[si]
	sctx := ctx
	if d := time.Duration(st.Timeout); d > 0 {
		var cancel context.CancelFunc
		sctx, cancel = context.WithTimeoutCause(ctx, d, errTimedOut)
		defer cancel()
	}
	x.mu.Lock()
	node := ns.node // HostKeys may grow as keys are learned
	x.mu.Unlock()
	name := node.Name
	conn, err := x.connectNode(sctx, ns, node)
	if err != nil {
		x.out.system(si, name, "%v", err)
		return store.ResultFailed, nil, nil, err.Error()
	}

	env := stepEnv{plan: x.plan, node: node, outputs: x.stepOutputs}
	stdout := newLineWriter(x.out, si, name, logstore.Stdout)
	stderr := newLineWriter(x.out, si, name, logstore.Stderr)
	exit, err := x.execStep(sctx, env, st, conn, stdout, stderr)
	stdout.Close()
	stderr.Close()
	outputs = stdout.outputs
	if exit == -1 && err != nil && sctx.Err() == nil && ctx.Err() == nil {
		// Drop a broken connection so retries or later steps reconnect cleanly.
		ns.connMu.Lock()
		if ns.conn == conn {
			_ = ns.conn.Close()
			ns.conn = nil
		}
		ns.connMu.Unlock()
	}

	switch {
	case context.Cause(sctx) == errTimedOut && ctx.Err() == nil:
		x.out.system(si, name, "step timed out after %s", time.Duration(st.Timeout))
		return store.ResultTimedOut, nil, outputs, "step timed out"
	case errors.Is(context.Cause(ctx), errTimedOut):
		return store.ResultTimedOut, nil, outputs, "job timed out"
	case ctx.Err() != nil:
		return store.ResultCanceled, nil, outputs, "canceled"
	case err != nil:
		x.out.system(si, name, "%v", err)
		return store.ResultFailed, nil, outputs, err.Error()
	case exit != 0:
		return store.ResultFailed, &exit, outputs, fmt.Sprintf("exit status %d", exit)
	}
	return store.ResultSucceeded, &exit, outputs, ""
}

func (x *execution) connectNode(ctx context.Context, ns *nodeState, node workerapi.Node) (executor.Conn, error) {
	ns.connMu.Lock()
	defer ns.connMu.Unlock()
	if ns.conn != nil {
		return ns.conn, nil
	}
	c, err := x.r.Executor.Connect(ctx, node, func(key string) {
		x.out.system(-1, node.Name, "trusting host key on first use: %s", key)
		x.learnKey(node.Hostname, node.Port, key)
	})
	if err != nil {
		return nil, err
	}
	if node.HostKeyPolicy == store.HostKeyInsecure && !ns.insecureWarned {
		ns.insecureWarned = true
		x.out.system(-1, node.Name, "warning: host key not verified (inventory host key policy is insecure)")
	}
	ns.conn = c
	return c, nil
}

// execStep runs a command or script step over conn.
func (x *execution) execStep(ctx context.Context, env stepEnv, st jobs.Step, conn executor.Conn, stdout, stderr io.Writer) (int, error) {
	sp := x.plan.Spec
	if st.Script == nil {
		rc, err := commandStep(env, sp, st)
		if err != nil {
			return -1, err
		}
		return conn.Run(ctx, rc.Line, stdinOf(rc), stdout, stderr)
	}

	body := st.Script.Inline
	if st.Script.Path != "" {
		dir, release, err := x.repoDir(ctx, st.Script.Repository)
		if err != nil {
			return -1, err
		}
		defer release()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(st.Script.Path)))
		if err != nil {
			return -1, fmt.Errorf("the repository has no script %s", st.Script.Path)
		}
		body = string(b)
	}
	var path strings.Builder
	var uploadErr strings.Builder
	become, user := sp.BecomeFor(st)
	up := uploadScript(become && user != "root" && user != env.node.Username)
	if code, err := conn.Run(ctx, up.Line, strings.NewReader(body), &path, &uploadErr); err != nil || code != 0 {
		if err == nil {
			err = fmt.Errorf("uploading the script failed (exit %d): %s", code, strings.TrimSpace(uploadErr.String()))
		}
		return -1, err
	}
	p := strings.TrimSpace(path.String())
	defer func() {
		// Clean up even if the run was cancelled.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, _ = conn.Run(cctx, removeScript(p).Line, nil, io.Discard, io.Discard)
	}()
	rc, err := runScript(env, sp, st, p)
	if err != nil {
		return -1, err
	}
	return conn.Run(ctx, rc.Line, stdinOf(rc), stdout, stderr)
}

func stdinOf(rc remoteCommand) io.Reader {
	if rc.Stdin == "" {
		return nil
	}
	return strings.NewReader(rc.Stdin)
}

// learnKey records a host key accepted on first use, and trusts it for the
// rest of the execution on every node at that address.
func (x *execution) learnKey(host string, port int, key string) {
	_ = x.rep.HostKeyLearned(x.rctx, host, port, key)
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, ns := range x.nodes {
		if ns.node.Hostname == host && ns.node.Port == port && !slices.Contains(ns.node.HostKeys, key) {
			ns.node.HostKeys = append(slices.Clone(ns.node.HostKeys), key)
		}
	}
}

func (x *execution) stepOutputs(stepID, node string) (map[string]string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	outs, ok := x.outputs[stepID][node]
	return outs, ok
}

// finish reports skipped steps and final node statuses, and computes the
// execution's status.
func (x *execution) finish(ctx context.Context) (string, string) {
	cause := context.Cause(ctx)
	timedOut := errors.Is(cause, errTimedOut)
	// Any other cancellation (user cancel, worker shutdown) ends as canceled.
	canceled := ctx.Err() != nil && !timedOut

	x.mu.Lock()
	defer x.mu.Unlock()
	failedNodes := 0
	for _, n := range x.plan.Nodes {
		ns := x.nodes[n.Name]
		status := store.ResultSucceeded
		switch {
		case ns.failed:
			status = store.ResultFailed
			failedNodes++
		case !ns.started && (canceled || timedOut):
			status = store.ResultCanceled
		case !ns.started:
			status = store.ResultSkipped
		case canceled || timedOut:
			if x.completedAll(n.Name) {
				break
			}
			status = store.ResultCanceled
		case !x.completedAll(n.Name):
			status = store.ResultSkipped // stopped by node_failure: stop
		}
		_ = x.rep.NodeStatus(x.rctx, n.Name, status, "")
		for si, st := range x.plan.Spec.Steps {
			if _, ran := x.results[si][n.Name]; !ran {
				s := store.ResultSkipped
				if canceled || timedOut {
					s = store.ResultCanceled
				}
				_ = x.rep.StepResult(x.rctx, workerapi.StepResult{StepIndex: si, StepID: st.ID, Node: n.Name, Status: s})
			}
		}
	}

	switch {
	case canceled && errors.Is(cause, errCanceled):
		return store.ExecCanceled, "canceled by a user"
	case canceled:
		return store.ExecCanceled, "canceled: the worker shut down before the execution finished"
	case timedOut:
		return store.ExecTimedOut, fmt.Sprintf("job timed out after %s", time.Duration(x.plan.Spec.Timeout))
	case failedNodes > 0:
		return store.ExecFailed, fmt.Sprintf("%d of %d nodes failed", failedNodes, len(x.plan.Nodes))
	case x.systemErr != "":
		return store.ExecFailed, x.systemErr
	}
	return store.ExecSucceeded, ""
}

// completedAll reports whether every step finished on the node, either
// succeeding or failing with on_error: continue.
func (x *execution) completedAll(node string) bool {
	for si, st := range x.plan.Spec.Steps {
		switch x.results[si][node] {
		case store.ResultSucceeded:
		case store.ResultFailed:
			if st.OnError != jobs.OnErrorContinue {
				return false
			}
		default:
			return false
		}
	}
	return true
}
