package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	"github.com/samkirsch10/command-control/internal/buildinfo"
	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// remote is the Gateway of a worker connected to a server over gRPC.
type remote struct {
	cfg    config.Worker
	name   string
	caps   []string
	logger *slog.Logger
	id     *identity
	conn   *grpc.ClientConn
	client pb.WorkerServiceClient

	// ready is closed once leftover journals were delivered and the worker
	// registered for the first time.
	ready chan struct{}

	// jctx bounds report delivery: it outlives disconnects, and is cut off
	// a little after shutdown (undelivered reports stay on disk).
	jctx     context.Context
	jcancel  context.CancelFunc
	journals sync.WaitGroup

	mu      sync.Mutex
	sendMu  sync.Mutex // serializes Session sends
	stream  pb.WorkerService_SessionClient
	waiters map[string]chan *pb.Lease
	cancels map[string]chan struct{}
	running map[string]*journal
}

// newRemote enrolls the worker if needed and dials the server.
func newRemote(ctx context.Context, cfg config.Worker, name string, caps []string, logger *slog.Logger) (*remote, error) {
	if cfg.Server == "" {
		return nil, errors.New("server is not set: set the server's worker gateway address (host:8443)")
	}
	var id *identity
	var err error
	if enrolled(cfg.DataDir) {
		id, err = loadIdentity(cfg.DataDir)
	} else {
		var token string
		if token, err = readJoinToken(cfg.JoinToken, cfg.JoinTokenFile); err == nil {
			id, err = enroll(ctx, cfg.DataDir, cfg.Server, token, name, logger)
		}
	}
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(cfg.Server,
		grpc.WithTransportCredentials(credentials.NewTLS(id.tlsConfig())),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 20 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: true}),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallSendMsgSize(workerapi.MaxMessageSize),
			grpc.MaxCallRecvMsgSize(workerapi.MaxMessageSize),
		), // execution plans and inventory results can exceed gRPC's 4 MiB default
	)
	if err != nil {
		return nil, err
	}
	jctx, jcancel := context.WithCancel(context.Background())
	return &remote{
		cfg: cfg, name: name, caps: caps, logger: logger, id: id, conn: conn, client: pb.NewWorkerServiceClient(conn),
		ready: make(chan struct{}), jctx: jctx, jcancel: jcancel,
		waiters: map[string]chan *pb.Lease{}, cancels: map[string]chan struct{}{}, running: map[string]*journal{},
	}, nil
}

var journalShutdownGrace = 10 * time.Second

func (r *remote) bufferDir() string { return filepath.Join(r.cfg.DataDir, "buffer") }

func (r *remote) connected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stream != nil
}

// run keeps a session with the server until ctx ends, then gives buffered
// reports a few seconds to go out.
func (r *remote) run(ctx context.Context) {
	defer r.conn.Close()
	defer func() {
		done := make(chan struct{})
		go func() { r.journals.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(journalShutdownGrace):
			r.logger.Warn("stopping with undelivered reports; they are sent when the worker starts again")
			r.jcancel()
			<-done
		}
		r.jcancel()
		r.mu.Lock()
		for _, j := range r.running {
			j.closeFile()
		}
		r.mu.Unlock()
	}()
	go r.renewLoop(ctx)
	r.deliverLeftovers(ctx)
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := r.session(ctx)
		if ctx.Err() != nil {
			break
		}
		if status.Code(err) == codes.PermissionDenied || status.Code(err) == codes.Unauthenticated {
			r.logger.Error("the server rejected this worker", "error", err)
		} else {
			r.logger.Warn("lost the connection to the server; reconnecting", "error", err)
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// deliverLeftovers delivers reports buffered before a restart, before the
// worker registers (registering marks what it no longer runs as lost).
func (r *remote) deliverLeftovers(ctx context.Context) {
	entries, _ := os.ReadDir(r.bufferDir())
	var wg sync.WaitGroup
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		j, err := openJournal(r.bufferDir(), e.Name(), r.report, r.logger)
		if err != nil {
			r.logger.Error("opening a leftover report buffer", "execution", e.Name(), "error", err)
			continue
		}
		j.finished = true // nothing more will be added; remove it once delivered
		wg.Add(1)
		r.journals.Add(1)
		j.done = func() { wg.Done(); r.journals.Done() }
		r.logger.Info("delivering reports buffered before a restart", "execution", e.Name())
		go j.deliver(r.jctx)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		r.logger.Warn("still delivering buffered reports; registering anyway")
	case <-ctx.Done():
	}
}

// session registers, then serves one Session stream until it breaks.
func (r *remote) session(ctx context.Context) error {
	r.mu.Lock()
	running := make([]string, 0, len(r.running))
	for id := range r.running {
		running = append(running, id)
	}
	r.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	reg, err := r.client.Register(rctx, &pb.RegisterRequest{
		Labels: r.cfg.Labels, Capabilities: r.caps, Capacity: int32(r.cfg.Capacity), Version: buildinfo.Version, Running: running,
	}, grpc.WaitForReady(true))
	cancel()
	if err != nil {
		return err
	}
	select {
	case <-r.ready:
	default:
		close(r.ready)
	}

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := r.client.Session(sctx)
	if err != nil {
		return err
	}
	r.logger.Info("connected to the server", "server", r.cfg.Server, "labels", reg.Labels)
	r.mu.Lock()
	r.stream = stream
	pending := make([]string, 0, len(r.waiters))
	for id := range r.waiters {
		pending = append(pending, id)
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.stream = nil
		r.mu.Unlock()
	}()
	// Work requests from before a reconnect are asked for again.
	for _, id := range pending {
		_ = r.sendOn(stream, &pb.SessionRequest{Msg: &pb.SessionRequest_WorkRequest{WorkRequest: &pb.WorkRequest{RequestId: id}}})
	}
	interval := time.Duration(reg.HeartbeatIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = 10 * time.Second
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			if err := r.sendOn(stream, &pb.SessionRequest{Msg: &pb.SessionRequest_Heartbeat{Heartbeat: &pb.Heartbeat{Running: r.runningIDs()}}}); err != nil {
				cancel()
				return
			}
			select {
			case <-t.C:
			case <-sctx.Done():
				return
			}
		}
	}()

	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		switch m := msg.Msg.(type) {
		case *pb.SessionResponse_Lease:
			r.mu.Lock()
			ch := r.waiters[m.Lease.RequestId]
			delete(r.waiters, m.Lease.RequestId)
			r.mu.Unlock()
			if ch == nil {
				// Nobody waits any more (shutting down): the lease expires
				// and the server queues the execution again.
				r.logger.Warn("ignoring a lease nobody asked for", "execution", m.Lease.ExecutionId)
				continue
			}
			ch <- m.Lease
		case *pb.SessionResponse_Cancel:
			r.mu.Lock()
			if c := r.cancels[m.Cancel.ExecutionId]; c != nil {
				select {
				case <-c:
				default:
					close(c)
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *remote) sendOn(stream pb.WorkerService_SessionClient, m *pb.SessionRequest) error {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	return stream.Send(m)
}

func (r *remote) runningIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.running))
	for id := range r.running {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Next asks the server for an execution and waits for the lease.
func (r *remote) Next(ctx context.Context) (workerapi.Assignment, workerapi.Reporter, error) {
	if err := ctx.Err(); err != nil {
		return workerapi.Assignment{}, nil, err
	}
	select {
	case <-r.ready:
	case <-ctx.Done():
		return workerapi.Assignment{}, nil, ctx.Err()
	}
	reqID := store.NewID()
	ch := make(chan *pb.Lease, 1)
	r.mu.Lock()
	r.waiters[reqID] = ch
	stream := r.stream
	r.mu.Unlock()
	if stream != nil {
		_ = r.sendOn(stream, &pb.SessionRequest{Msg: &pb.SessionRequest_WorkRequest{WorkRequest: &pb.WorkRequest{RequestId: reqID}}})
	} // else: the next session asks for it
	var lease *pb.Lease
	select {
	case lease = <-ch:
	case <-ctx.Done():
		r.mu.Lock()
		delete(r.waiters, reqID)
		stream := r.stream
		r.mu.Unlock()
		if stream != nil {
			_ = r.sendOn(stream, &pb.SessionRequest{Msg: &pb.SessionRequest_CancelWorkRequest{
				CancelWorkRequest: &pb.CancelWorkRequest{RequestId: reqID},
			}})
		}
		return workerapi.Assignment{}, nil, ctx.Err()
	}

	var plan workerapi.Plan
	if err := json.Unmarshal(lease.PlanJson, &plan); err != nil {
		return workerapi.Assignment{}, nil, fmt.Errorf("execution %s: unreadable plan: %w", lease.ExecutionId, err)
	}
	id := lease.ExecutionId
	j, err := openJournal(r.bufferDir(), id, r.report, r.logger)
	if err != nil {
		return workerapi.Assignment{}, nil, err
	}
	cancel := make(chan struct{})
	r.mu.Lock()
	r.cancels[id] = cancel
	r.running[id] = j
	r.mu.Unlock()
	r.journals.Add(1)
	// The execution counts as running until its reports are delivered, so
	// a reconnect doesn't tell the server it was lost meanwhile.
	j.done = func() {
		r.mu.Lock()
		delete(r.running, id)
		r.mu.Unlock()
		r.journals.Done()
	}
	// Deliver in the background: buffered reports must survive a disconnect
	// and reach the server later.
	go j.deliver(r.jctx)
	rep := &journalReporter{
		j:       j,
		started: func(ctx context.Context) error { return r.confirm(ctx, id) },
		onDone: func() {
			r.mu.Lock()
			delete(r.cancels, id)
			r.mu.Unlock()
		},
	}
	return workerapi.Assignment{Plan: plan, Cancel: cancel, Snapshots: r, Actions: r}, rep, nil
}

// confirm tells the server the execution starts. Without a confirmation
// within the lease timeout the server may give it to another worker, so
// the worker doesn't run it unconfirmed.
func (r *remote) confirm(ctx context.Context, id string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := r.report(cctx, &pb.ReportRequest{ExecutionId: id, Event: &pb.ReportRequest_Started{Started: &pb.Started{AtUnixNano: time.Now().UnixNano()}}})
		cancel()
		switch {
		case err == nil:
			return nil
		case status.Code(err) == codes.FailedPrecondition || status.Code(err) == codes.NotFound:
			r.dropLease(id)
			return workerapi.ErrLeaseLost
		case time.Now().After(deadline) || ctx.Err() != nil:
			r.dropLease(id)
			return fmt.Errorf("%w: couldn't confirm the start with the server: %v", workerapi.ErrLeaseLost, err)
		}
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
	}
}

// dropLease forgets an execution that won't run; its empty journal is
// removed by its sender.
func (r *remote) dropLease(id string) {
	r.mu.Lock()
	j := r.running[id]
	delete(r.cancels, id)
	r.mu.Unlock()
	if j != nil {
		j.close() // its sender removes it from running
	}
}

func (r *remote) report(ctx context.Context, req *pb.ReportRequest) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err := r.client.Report(cctx, req, grpc.WaitForReady(true))
	return err
}

// renewLoop renews the certificate at 2/3 of its lifetime.
func (r *remote) renewLoop(ctx context.Context) {
	if r.id == nil {
		return
	}
	for {
		_, leaf := r.id.current()
		if renewDue(leaf, time.Now()) {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := r.id.renew(cctx, r.client, r.name)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				r.logger.Error("renewing the worker certificate", "error", err, "expires", leaf.NotAfter)
			} else {
				_, leaf = r.id.current()
				r.logger.Info("renewed the worker certificate", "expires", leaf.NotAfter)
			}
		}
		select {
		case <-time.After(time.Hour):
		case <-ctx.Done():
			return
		}
	}
}

// Snapshot downloads a repository snapshot from the server.
func (r *remote) Snapshot(ctx context.Context, executionID, repositoryID, commit string) (io.ReadCloser, error) {
	stream, err := r.client.FetchSnapshot(ctx, &pb.FetchSnapshotRequest{ExecutionId: executionID, RepositoryId: repositoryID, Commit: commit}, grpc.WaitForReady(true))
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		for {
			chunk, err := stream.Recv()
			if err == io.EOF {
				pw.Close()
				return
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if _, err := pw.Write(chunk.Data); err != nil {
				return
			}
		}
	}()
	return pr, nil
}

// StepAction asks the server to carry out a job, sync or refresh step
// (D-111). A broken connection is retried: the server recognizes the step.
func (r *remote) StepAction(ctx context.Context, req workerapi.ActionRequest) (workerapi.ActionResult, error) {
	res, err := r.client.StepAction(ctx, &pb.StepActionRequest{ExecutionId: req.ExecutionID, StepIndex: int32(req.StepIndex), Options: req.Options},
		grpc.WaitForReady(true))
	if err != nil {
		return workerapi.ActionResult{}, err
	}
	out := workerapi.ActionResult{Done: res.Done, Status: res.Status, Message: res.Message, ChildExecutionID: res.ChildExecutionId, Outputs: res.Outputs}
	if len(res.Repositories) > 0 {
		out.Repositories = map[string]workerapi.Repository{}
		for name, p := range res.Repositories {
			out.Repositories[name] = workerapi.Repository{ID: p.Id, Commit: p.Commit}
		}
	}
	return out, nil
}
