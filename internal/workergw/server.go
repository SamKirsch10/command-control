// Package workergw is the server side of the worker protocol
// (sdd/execution.md#worker-protocol-grpc-d-013): enrollment, sessions that
// hand out leases and cancel signals, and progress reports, all over mTLS
// with certificates from the built-in CA (internal/pki).
package workergw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
	"github.com/samkirsch10/command-control/internal/workerproto"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// HeartbeatInterval is how often workers send heartbeats.
const HeartbeatInterval = 10 * time.Second

// MaxMessageSize bounds one message, such as an execution plan or inventory result.
const MaxMessageSize = workerapi.MaxMessageSize

// Server serves the worker protocol.
type Server struct {
	pb.UnimplementedWorkerServiceServer

	store   store.Store
	eng     *engine.Engine
	ca      *pki.CA
	certTTL time.Duration
	logger  *slog.Logger

	mu       sync.Mutex
	sessions map[string]*session // by worker ID
}

// New creates a Server. certTTL is the lifetime of worker certificates.
func New(st store.Store, eng *engine.Engine, ca *pki.CA, certTTL time.Duration, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Server{store: st, eng: eng, ca: ca, certTTL: certTTL, logger: logger, sessions: map[string]*session{}}
}

// CA is the worker CA.
func (s *Server) CA() *pki.CA { return s.ca }

// Serve accepts worker connections on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	tlsCfg, err := s.ca.ServerTLS()
	if err != nil {
		return err
	}
	g := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsCfg)),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			ctx, err := s.authenticate(ctx, info.FullMethod)
			if err != nil {
				return nil, err
			}
			return h(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			ctx, err := s.authenticate(ss.Context(), info.FullMethod)
			if err != nil {
				return err
			}
			return h(srv, &authedStream{ServerStream: ss, ctx: ctx})
		}),
		// Notice dead connections (a worker's network vanished) quickly.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 30 * time.Second, Timeout: 10 * time.Second}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
		grpc.MaxRecvMsgSize(MaxMessageSize), // inventory results can be large
		grpc.MaxSendMsgSize(MaxMessageSize), // large execution plans can exceed gRPC's 4 MiB default
	)
	pb.RegisterWorkerServiceServer(g, s)
	go func() {
		<-ctx.Done()
		s.closeSessions()
		stopped := make(chan struct{})
		go func() { g.GracefulStop(); close(stopped) }()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			g.Stop()
		}
	}()
	s.logger.Info("worker gateway listening", "addr", ln.Addr().String(), "ca_fingerprint", s.ca.Fingerprint())
	if err := g.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}

type authedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (a *authedStream) Context() context.Context { return a.ctx }

type workerKey struct{}

// authenticate identifies the worker from its client certificate. Only
// Enroll may be called without one.
func (s *Server) authenticate(ctx context.Context, method string) (context.Context, error) {
	if method == pb.WorkerService_Enroll_FullMethodName {
		return ctx, nil
	}
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "no peer")
	}
	ti, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(ti.State.VerifiedChains) == 0 {
		return nil, status.Error(codes.Unauthenticated, "a worker certificate is required (enroll with a join token first)")
	}
	id, ok := pki.WorkerID(ti.State.VerifiedChains[0][0])
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "not a worker certificate")
	}
	w, err := s.store.GetWorker(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.Unauthenticated, "unknown worker: it was deleted; enroll it again with a new join token")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "looking up the worker")
	}
	if w.RevokedAt != nil {
		return nil, status.Error(codes.PermissionDenied, "this worker was revoked")
	}
	return context.WithValue(ctx, workerKey{}, w), nil
}

func workerFrom(ctx context.Context) store.Worker {
	w, _ := ctx.Value(workerKey{}).(store.Worker)
	return w
}

// --- enrollment

var workerNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

func (s *Server) Enroll(ctx context.Context, req *pb.EnrollRequest) (*pb.EnrollResponse, error) {
	id, fp, secret, ok := pki.ParseJoinToken(req.JoinToken)
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "malformed join token")
	}
	if !workerNameRe.MatchString(req.Name) {
		return nil, status.Error(codes.InvalidArgument, "worker names are up to 63 letters, digits and . _ -")
	}
	if fp != s.ca.Fingerprint() {
		return nil, status.Error(codes.PermissionDenied, "the join token was created for another server's CA")
	}
	var resp *pb.EnrollResponse
	err := s.store.WithTx(ctx, func(q store.Queries) error {
		tok, err := q.GetJoinToken(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !auth.SecretMatches(secret, tok.SecretHash)) {
			return status.Error(codes.PermissionDenied, "invalid join token")
		}
		if err != nil {
			return err
		}
		if used, err := q.UseJoinToken(ctx, id, store.Now()); err != nil {
			return err
		} else if !used {
			return status.Error(codes.PermissionDenied, "the join token has expired, was revoked or is used up")
		}
		if _, err := q.GetWorkerByName(ctx, req.Name); err == nil {
			return status.Errorf(codes.AlreadyExists, "a worker named %s is already enrolled; delete it on the Workers page to enroll it again", req.Name)
		}
		wid := store.NewID()
		certPEM, serial, notAfter, err := s.ca.SignWorker(req.CsrDer, wid, req.Name, s.certTTL)
		if err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}
		if _, err := q.CreateWorker(ctx, store.NewWorker{
			ID: wid, Name: req.Name, PinnedLabels: tok.Labels, CertSerial: serial, CertExpiresAt: &notAfter, JoinTokenID: &tok.ID,
		}); err != nil {
			return err
		}
		resp = &pb.EnrollResponse{WorkerId: wid, CertificatePem: certPEM, CaPem: s.ca.CertPEM}
		return nil
	})
	if err != nil {
		if _, ok := status.FromError(err); ok {
			s.logger.Warn("worker enrollment refused", "name", req.Name, "error", err)
			return nil, err
		}
		s.logger.Error("worker enrollment", "name", req.Name, "error", err)
		return nil, status.Error(codes.Internal, "enrollment failed")
	}
	s.logger.Info("worker enrolled", "name", req.Name, "id", resp.WorkerId)
	ip := ""
	if pr, ok := peer.FromContext(ctx); ok && pr.Addr != nil {
		ip, _, _ = net.SplitHostPort(pr.Addr.String())
	}
	if err := s.store.CreateAuditEvent(context.WithoutCancel(ctx), store.AuditEvent{ActorID: resp.WorkerId, ActorName: req.Name,
		ActorType: store.ActorWorker, Action: "worker.enroll", ResourceType: "worker", ResourceName: req.Name, SourceIP: ip,
		Details: map[string]any{"join_token": id}}); err != nil {
		s.logger.Error("recording audit event", "action", "worker.enroll", "error", err)
	}
	return resp, nil
}

func (s *Server) RenewCertificate(ctx context.Context, req *pb.RenewCertificateRequest) (*pb.RenewCertificateResponse, error) {
	w := workerFrom(ctx)
	certPEM, serial, notAfter, err := s.ca.SignWorker(req.CsrDer, w.ID, w.Name, s.certTTL)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err := s.store.UpdateWorkerCertificate(ctx, w.ID, serial, notAfter); err != nil {
		return nil, status.Error(codes.PermissionDenied, "this worker was revoked")
	}
	s.logger.Info("worker certificate renewed", "name", w.Name, "expires", notAfter)
	return &pb.RenewCertificateResponse{CertificatePem: certPEM}, nil
}

// --- registration and sessions

var knownCapabilities = []string{jobs.CapabilitySSH, jobs.CapabilityAnsibleHost, jobs.CapabilityAnsibleContainer, jobs.CapabilityActions}

func (s *Server) Register(ctx context.Context, req *pb.RegisterRequest) (*pb.RegisterResponse, error) {
	w := workerFrom(ctx)
	for k, v := range req.Labels {
		if k == jobs.WorkerNameLabel {
			return nil, status.Errorf(codes.InvalidArgument, "the label %q is reserved: every worker has %s=<its name>", k, k)
		}
		if err := jobs.ValidLabel(k, v); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	var caps []string
	for _, c := range req.Capabilities {
		if slices.Contains(knownCapabilities, c) && !slices.Contains(caps, c) {
			caps = append(caps, c)
		}
	}
	reg := store.WorkerRegistration{Labels: req.Labels, Capabilities: caps, Capacity: max(int(req.Capacity), 1), Version: req.Version}
	if err := s.store.RegisterWorker(ctx, w.ID, reg, store.Now()); err != nil {
		return nil, status.Error(codes.Internal, "registering the worker")
	}
	// Anything assigned to the worker that it no longer runs was lost,
	// e.g. because the worker process restarted.
	active, err := s.store.ListActiveExecutionsForWorker(ctx, w.Name)
	if err != nil {
		return nil, status.Error(codes.Internal, "listing the worker's executions")
	}
	for _, ex := range active {
		if !slices.Contains(req.Running, ex.ID) {
			if ex.Status == store.ExecDispatched {
				s.eng.RequeueDispatched(ctx, ex, fmt.Sprintf("queued again: worker %s restarted before starting it", w.Name))
				continue
			}
			s.eng.MarkLost(ctx, ex, fmt.Sprintf("lost: worker %s restarted while this execution was running", w.Name))
		}
	}
	w.Labels = reg.Labels
	s.logger.Info("worker registered", "name", w.Name, "labels", w.EffectiveLabels(), "capabilities", caps, "capacity", reg.Capacity)
	return &pb.RegisterResponse{
		WorkerId: w.ID, Name: w.Name, Labels: w.EffectiveLabels(), HeartbeatIntervalSeconds: int64(HeartbeatInterval / time.Second),
	}, nil
}

// session is one worker's open Session stream.
type session struct {
	out    chan *pb.SessionResponse
	cancel context.CancelFunc

	mu       sync.Mutex
	watched  map[string]bool               // executions whose cancel signal is forwarded
	requests map[string]context.CancelFunc // outstanding work requests
}

func (s *Server) Session(stream pb.WorkerService_SessionServer) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	w, err := s.store.GetWorker(ctx, workerFrom(stream.Context()).ID) // the registered state
	if err != nil {
		return status.Error(codes.Internal, "looking up the worker")
	}
	info := workerapi.WorkerInfo{Name: w.Name, Labels: w.EffectiveLabels(), Capabilities: w.Capabilities, Capacity: max(w.Capacity, 1)}
	sess := &session{
		out: make(chan *pb.SessionResponse, 64), cancel: cancel,
		watched: map[string]bool{}, requests: map[string]context.CancelFunc{},
	}

	s.mu.Lock()
	if old := s.sessions[w.ID]; old != nil {
		old.cancel() // a reconnect replaces a half-dead session
	}
	s.sessions[w.ID] = sess
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.sessions[w.ID] == sess {
			delete(s.sessions, w.ID)
		}
		s.mu.Unlock()
	}()
	// Re-check after registering the session so a concurrent Revoke cannot miss it.
	if cur, err := s.store.GetWorker(ctx, w.ID); err != nil || cur.RevokedAt != nil {
		return status.Error(codes.PermissionDenied, "worker has been revoked")
	}
	disconnect := s.eng.Connect(info)
	defer disconnect()
	_ = s.store.TouchWorker(ctx, w.ID, store.Now())
	s.logger.Info("worker connected", "name", w.Name)
	defer s.logger.Info("worker disconnected", "name", w.Name)

	sendDone := make(chan struct{})
	go func() {
		defer close(sendDone)
		for {
			select {
			case m := <-sess.out:
				if err := stream.Send(m); err != nil {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	var leases sync.WaitGroup
	// Ensure stream.Send and in-flight lease handlers have finished before
	// disconnect() runs and Session returns (gRPC-Go stream contract).
	defer func() { cancel(); leases.Wait(); <-sendDone }()

	// Receive in the background so that closing the session (revocation, a
	// replacing session, shutdown) ends the handler, and so the stream.
	reqs := make(chan *pb.SessionRequest)
	recvErr := make(chan error, 1)
	go func() {
		for {
			req, err := stream.Recv()
			if err != nil {
				recvErr <- err
				return
			}
			select {
			case reqs <- req:
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		var req *pb.SessionRequest
		select {
		case req = <-reqs:
		case <-recvErr:
			return nil
		case <-ctx.Done():
			return status.Error(codes.Unavailable, "session closed")
		}
		switch m := req.Msg.(type) {
		case *pb.SessionRequest_Heartbeat:
			if err := s.store.TouchWorker(ctx, w.ID, store.Now()); errors.Is(err, store.ErrNotFound) {
				return status.Error(codes.PermissionDenied, "worker has been revoked")
			}
			for _, id := range m.Heartbeat.Running {
				s.watchCancel(ctx, sess, w.Name, id)
			}
		case *pb.SessionRequest_WorkRequest:
			reqID := m.WorkRequest.RequestId
			var lctx context.Context
			sess.mu.Lock()
			_, dup := sess.requests[reqID]
			ok := !dup && len(sess.requests) < info.Capacity
			if ok {
				var lcancel context.CancelFunc
				lctx, lcancel = context.WithCancel(ctx)
				sess.requests[reqID] = lcancel
			}
			sess.mu.Unlock()
			if ok {
				leases.Add(1)
				go func() {
					defer leases.Done()
					s.lease(ctx, lctx, sess, info, w.ID, w.Name, reqID)
				}()
			}
		case *pb.SessionRequest_CancelWorkRequest:
			sess.mu.Lock()
			if cancelReq := sess.requests[m.CancelWorkRequest.RequestId]; cancelReq != nil {
				cancelReq()
				delete(sess.requests, m.CancelWorkRequest.RequestId)
			}
			sess.mu.Unlock()
		}
	}
}

// lease waits for an execution the worker can run and sends it.
// sessCtx is the Session stream lifetime (for cancel watchers); reqCtx is
// scoped to this WorkRequest so CancelWorkRequest can abort waiting for work.
func (s *Server) lease(sessCtx, reqCtx context.Context, sess *session, info workerapi.WorkerInfo, workerID, worker, requestID string) {
	defer func() {
		sess.mu.Lock()
		if cancelReq := sess.requests[requestID]; cancelReq != nil {
			cancelReq()
			delete(sess.requests, requestID)
		}
		sess.mu.Unlock()
	}()
	if cur, err := s.store.GetWorker(reqCtx, workerID); err != nil || cur.RevokedAt != nil {
		if reqCtx.Err() == nil {
			sess.cancel()
		}
		return
	}
	a, _, err := s.eng.Next(reqCtx, info)
	if err != nil {
		if reqCtx.Err() == nil {
			s.logger.Error("dispatching", "worker", worker, "error", err)
		}
		return
	}
	// Re-check revocation before sending decrypted credentials in the plan.
	revoked := false
	if cur, err := s.store.GetWorker(reqCtx, workerID); err != nil || cur.RevokedAt != nil {
		revoked = reqCtx.Err() == nil
	} else if plan, err := json.Marshal(a.Plan); err == nil {
		select {
		case sess.out <- &pb.SessionResponse{Msg: &pb.SessionResponse_Lease{Lease: &pb.Lease{
			RequestId: requestID, ExecutionId: a.Plan.ExecutionID, PlanJson: plan,
		}}}:
			s.watchCancel(sessCtx, sess, worker, a.Plan.ExecutionID)
			return
		case <-reqCtx.Done():
		}
	}
	// The worker went away (or cancelled the WorkRequest) before it got the
	// lease: queue it again now rather than waiting for the lease to expire.
	rctx := context.WithoutCancel(sessCtx)
	if ok, _ := s.store.RequeueExecution(rctx, a.Plan.ExecutionID, worker); ok {
		s.eng.Notify()
	}
	if revoked {
		sess.cancel()
	}
}

// watchCancel forwards an execution's cancel signal to the worker, once.
func (s *Server) watchCancel(ctx context.Context, sess *session, workerName, id string) {
	sess.mu.Lock()
	seen := sess.watched[id]
	sess.mu.Unlock()
	ex, err := s.store.GetExecution(ctx, id)
	if err != nil || ex.Worker != workerName {
		if seen {
			sess.mu.Lock()
			delete(sess.watched, id)
			sess.mu.Unlock()
		}
		return
	}
	if store.ExecutionFinished(ex.Status) {
		if seen {
			sess.mu.Lock()
			delete(sess.watched, id)
			sess.mu.Unlock()
		}
		s.eng.UnregisterCancel(id)
		return
	}
	if ex.CancelRequested {
		s.eng.CancelRequested(id)
		s.sendCancel(ctx, sess, id)
		return
	}
	if seen {
		return
	}
	sess.mu.Lock()
	if sess.watched[id] {
		sess.mu.Unlock()
		return
	}
	sess.watched[id] = true
	sess.mu.Unlock()
	signal := s.eng.CancelSignal(id)
	go func() {
		defer func() {
			sess.mu.Lock()
			delete(sess.watched, id)
			sess.mu.Unlock()
		}()
		select {
		case <-signal:
			if cur, err := s.store.GetExecution(context.WithoutCancel(ctx), id); err == nil && cur.CancelRequested && cur.Worker == workerName && !store.ExecutionFinished(cur.Status) {
				s.sendCancel(ctx, sess, id)
			}
		case <-ctx.Done():
		}
	}()
}

func (s *Server) sendCancel(ctx context.Context, sess *session, id string) {
	select {
	case sess.out <- &pb.SessionResponse{Msg: &pb.SessionResponse_Cancel{Cancel: &pb.Cancel{ExecutionId: id}}}:
	case <-ctx.Done():
	}
}

// Disconnect closes a worker's session, e.g. after it was revoked.
func (s *Server) Disconnect(workerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[workerID]; sess != nil {
		sess.cancel()
	}
}

func (s *Server) closeSessions() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		sess.cancel()
	}
}

// --- reports

func (s *Server) Report(ctx context.Context, req *pb.ReportRequest) (*pb.ReportResponse, error) {
	w := workerFrom(ctx)
	rep, err := s.eng.ReporterFor(ctx, req.ExecutionId, w.Name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, status.Error(codes.NotFound, "no such execution")
	case errors.Is(err, workerapi.ErrLeaseLost):
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	case err != nil:
		return nil, status.Error(codes.Internal, "looking up the execution")
	}
	switch ev := req.Event.(type) {
	case *pb.ReportRequest_Started:
		err = rep.Started(ctx)
	case *pb.ReportRequest_NodeStatus:
		err = rep.NodeStatus(ctx, ev.NodeStatus.Node, ev.NodeStatus.Status, ev.NodeStatus.Error)
	case *pb.ReportRequest_StepResult:
		err = rep.StepResult(ctx, workerproto.FromStepResult(ev.StepResult))
	case *pb.ReportRequest_Output:
		err = rep.Output(ctx, workerproto.FromChunks(ev.Output.Chunks))
	case *pb.ReportRequest_HostKey:
		err = rep.HostKeyLearned(ctx, ev.HostKey.Host, int(ev.HostKey.Port), ev.HostKey.PublicKey)
	case *pb.ReportRequest_Finished:
		switch ev.Finished.Status {
		case store.ExecSucceeded, store.ExecFailed, store.ExecCanceled, store.ExecTimedOut:
		default:
			return nil, status.Errorf(codes.InvalidArgument, "invalid finished status %q", ev.Finished.Status)
		}
		err = rep.Finished(ctx, ev.Finished.Status, ev.Finished.Error)
		if err == nil {
			s.mu.Lock()
			sess := s.sessions[w.ID]
			s.mu.Unlock()
			if sess != nil {
				sess.mu.Lock()
				delete(sess.watched, req.ExecutionId)
				sess.mu.Unlock()
			}
		}
	case *pb.ReportRequest_InventoryResult:
		err = rep.InventoryResult(ctx, ev.InventoryResult.Json)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown report")
	}
	if errors.Is(err, workerapi.ErrLeaseLost) {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	if err != nil {
		s.logger.Error("recording a worker report", "worker", w.Name, "execution", req.ExecutionId, "error", err)
		return nil, status.Error(codes.Internal, "recording the report")
	}
	return &pb.ReportResponse{}, nil
}

// FetchSnapshot streams a repository snapshot for one of the worker's
// executions.
func (s *Server) FetchSnapshot(req *pb.FetchSnapshotRequest, stream pb.WorkerService_FetchSnapshotServer) error {
	ctx := stream.Context()
	w := workerFrom(ctx)
	ex, err := s.store.GetExecution(ctx, req.ExecutionId)
	if err != nil || ex.Worker != w.Name {
		return status.Error(codes.PermissionDenied, "the execution isn't assigned to this worker")
	}
	r, err := s.eng.Snapshot(ctx, req.ExecutionId, req.RepositoryId, req.Commit)
	if err != nil {
		return status.Error(codes.NotFound, err.Error())
	}
	defer r.Close()
	buf := make([]byte, 256<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if serr := stream.Send(&pb.FetchSnapshotResponse{Data: buf[:n]}); serr != nil {
				return serr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return status.Error(codes.Internal, "reading the snapshot")
		}
	}
}

// StepAction carries out a job, sync or refresh step of one of the
// worker's executions (D-111).
func (s *Server) StepAction(ctx context.Context, req *pb.StepActionRequest) (*pb.StepActionResponse, error) {
	w := workerFrom(ctx)
	ex, err := s.store.GetExecution(ctx, req.ExecutionId)
	if err != nil || ex.Worker != w.Name {
		return nil, status.Error(codes.PermissionDenied, "the execution isn't assigned to this worker")
	}
	res, err := s.eng.StepAction(ctx, workerapi.ActionRequest{ExecutionID: req.ExecutionId, StepIndex: int(req.StepIndex), Options: req.Options})
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.Error(codes.Canceled, "canceled")
		}
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	out := &pb.StepActionResponse{Done: res.Done, Status: res.Status, Message: res.Message, ChildExecutionId: res.ChildExecutionID, Outputs: res.Outputs}
	if len(res.Repositories) > 0 {
		out.Repositories = map[string]*pb.PinnedRepository{}
		for name, r := range res.Repositories {
			out.Repositories[name] = &pb.PinnedRepository{Id: r.ID, Commit: r.Commit}
		}
	}
	return out, nil
}
