package workergw_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
	"github.com/samkirsch10/command-control/internal/worker"
	"github.com/samkirsch10/command-control/internal/workergw"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// env is a server side (store, engine, gateway) with SSH targets, and
// helpers to start remote workers against it.
type env struct {
	t    *testing.T
	st   store.Store
	eng  *engine.Engine
	logs *logstore.FS
	ring *secrets.Keyring
	ca   *pki.CA
	gw   *workergw.Server
	addr string
	ssh  *sshtest.Server

	project store.Project

	mu      sync.Mutex
	stopGW  context.CancelFunc
	gwDone  chan struct{}
	workers []func()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := sqlite.Open(ctx, filepath.Join(dir, "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	logs, err := logstore.NewFS(filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, st: st, logs: logs, ring: secrets.EphemeralKeyring(), ssh: sshtest.Start(t)}
	e.eng = engine.New(st, e.ring, logs, logstore.NewHub(), nil, nil)
	if e.ca, err = pki.LoadOrCreate(ctx, st, e.ring, "", ""); err != nil {
		t.Fatal(err)
	}
	e.gw = workergw.New(st, e.eng, e.ca, time.Hour, slog.New(slog.DiscardHandler))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = ln.Addr().String()
	e.serve(ln)
	t.Cleanup(func() {
		e.mu.Lock()
		stops := e.workers
		e.mu.Unlock()
		for _, stop := range stops {
			stop()
		}
		e.stopGateway()
		st.Close()
	})

	e.project, _ = st.CreateProject(ctx, store.NewProject{Name: "web"})
	credID := store.NewID()
	b, _ := json.Marshal(map[string]string{"private_key": e.ssh.ClientKey})
	sealed, _ := e.ring.Seal(b, secrets.CredentialAAD(credID))
	cred, err := st.CreateCredential(ctx, store.NewCredential{ID: credID, ProjectID: e.project.ID, Name: "key", Type: store.CredentialSSHKey,
		Fields: map[string]string{"username": "deploy"}, SecretKeys: []string{"private_key"}, SecretData: sealed})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := st.CreateInventory(ctx, store.NewInventory{ProjectID: e.project.ID, Name: "prod", Kind: store.InventoryStatic,
		HostKeyPolicy: store.HostKeyTOFU, DefaultPort: e.ssh.Port, DefaultCredentialID: &cred.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"web-01", "web-02"} {
		if _, err := st.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: n, Hostname: e.ssh.Host}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *env) serve(ln net.Listener) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = e.gw.Serve(ctx, ln); close(done) }()
	e.mu.Lock()
	e.stopGW, e.gwDone = cancel, done
	e.mu.Unlock()
}

func (e *env) stopGateway() {
	e.mu.Lock()
	stop, done := e.stopGW, e.gwDone
	e.stopGW = nil
	e.mu.Unlock()
	if stop != nil {
		stop()
		<-done
	}
}

// restartGateway serves again on the same address.
func (e *env) restartGateway() {
	e.t.Helper()
	var ln net.Listener
	var err error
	for range 50 {
		if ln, err = net.Listen("tcp", e.addr); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	e.serve(ln)
}

func (e *env) joinToken(maxUses int, labels map[string]string) string {
	e.t.Helper()
	g, err := pki.GenerateJoinToken(e.ca.Fingerprint())
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.CreateJoinToken(context.Background(), store.NewJoinToken{
		ID: g.ID, SecretHash: g.SecretHash, Labels: labels, MaxUses: maxUses, ExpiresAt: store.Now().Add(time.Hour),
	}); err != nil {
		e.t.Fatal(err)
	}
	return g.Token
}

// startWorker runs a remote worker and returns its stop func and the
// error Run returned (once stopped).
func (e *env) startWorker(cfg config.Worker) (stop func(), errc <-chan error) {
	e.t.Helper()
	if cfg.DataDir == "" {
		cfg.DataDir = e.t.TempDir()
	}
	cfg.Server = e.addr
	if cfg.Capacity <= 0 {
		cfg.Capacity = 2
	}
	cfg.DrainTimeout = 5 * time.Second
	w, err := worker.New(cfg, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	done := make(chan struct{})
	go func() { ch <- w.Run(ctx); close(done) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				e.t.Error("worker did not stop")
			}
		})
	}
	e.mu.Lock()
	e.workers = append(e.workers, stop)
	e.mu.Unlock()
	return stop, ch
}

func (e *env) queue(spec jobs.Spec) store.Execution {
	e.t.Helper()
	spec.Normalize()
	if probs := jobs.Validate(spec); len(probs) > 0 {
		e.t.Fatalf("invalid spec: %+v", probs)
	}
	raw, _ := json.Marshal(spec)
	ex, err := e.st.CreateExecution(context.Background(), store.NewExecution{
		ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "test", Spec: raw, Trigger: "manual",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.eng.Notify()
	return ex
}

func (e *env) waitFor(id string, timeout time.Duration, ok func(store.Execution) bool) store.Execution {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ex, err := e.st.GetExecution(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if ok(ex) {
			return ex
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("execution %s: still %s", id, ex.Status)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (e *env) wait(id string) store.Execution {
	return e.waitFor(id, 30*time.Second, func(ex store.Execution) bool { return store.ExecutionFinished(ex.Status) })
}

func (e *env) output(id string) string {
	chunks, _, err := e.logs.Read(context.Background(), id, 0, 10000)
	if err != nil {
		e.t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.Data)
	}
	return b.String()
}

var target = jobs.Targets{Inventory: "prod"}

func TestEnrollRunAndCancel(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	stop, _ := e.startWorker(config.Worker{Name: "dmz-1", DataDir: dir, Labels: map[string]string{"zone": "lan", "os": "linux"},
		JoinToken: e.joinToken(1, map[string]string{"zone": "dmz"})})

	// Pinned labels from the token win over the worker's own.
	ex := e.queue(jobs.Spec{Targets: target, WorkerSelector: map[string]string{"zone": "dmz"},
		Steps: []jobs.Step{{Command: `echo "hello from ${node.name}"`}}})
	if got := e.wait(ex.ID); got.Status != store.ExecSucceeded || got.Worker != "dmz-1" {
		t.Fatalf("execution = %s on %q: %s\n%s", got.Status, got.Worker, got.Error, e.output(ex.ID))
	}
	if out := e.output(ex.ID); !strings.Contains(out, "hello from web-01") || !strings.Contains(out, "hello from web-02") {
		t.Fatalf("output:\n%s", out)
	}
	w, err := e.st.GetWorkerByName(ctx, "dmz-1")
	if err != nil || w.EffectiveLabels()["zone"] != "dmz" || w.EffectiveLabels()["os"] != "linux" ||
		!strings.Contains(strings.Join(w.Capabilities, ","), "ssh") || w.CertExpiresAt == nil || !e.eng.Connected("dmz-1") {
		t.Fatalf("worker = %+v, %v", w, err)
	}
	if hk, _ := e.st.ListHostKeys(ctx, e.project.ID); len(hk) != 1 {
		t.Errorf("host keys learned over the network = %d", len(hk))
	}

	// Cancel reaches the remote worker.
	long := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "sleep 60"}}})
	e.waitFor(long.ID, 10*time.Second, func(ex store.Execution) bool { return ex.Status == store.ExecRunning })
	time.Sleep(300 * time.Millisecond) // the commands have started
	if ok, err := e.eng.Cancel(ctx, long.ID); !ok || err != nil {
		t.Fatalf("cancel: %v %v", ok, err)
	}
	start := time.Now()
	if got := e.wait(long.ID); got.Status != store.ExecCanceled || time.Since(start) > 15*time.Second {
		t.Fatalf("cancel: %s after %s", got.Status, time.Since(start))
	}

	// A restarted worker uses its stored identity (the token was single-use).
	stop()
	if _, err := os.Stat(filepath.Join(dir, "worker.pem")); err != nil {
		t.Fatal(err)
	}
	e.startWorker(config.Worker{Name: "dmz-1", DataDir: dir})
	again := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "true"}}})
	if got := e.wait(again.ID); got.Status != store.ExecSucceeded {
		t.Fatalf("after restart: %s %s", got.Status, got.Error)
	}
}

func TestEnrollmentRefusals(t *testing.T) {
	e := newEnv(t)
	tok := e.joinToken(1, nil)
	_, errc := e.startWorker(config.Worker{Name: "a", JoinToken: tok})
	e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "true"}}})
	// Wait until a enrolled (its registration shows up).
	deadline := time.Now().Add(10 * time.Second)
	for !e.eng.Connected("a") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	for _, c := range []struct {
		name, token, want string
	}{
		{"b", tok, "used up"},
		{"c", "cmdctljoin_nope", "malformed"},
		{"a", e.joinToken(1, nil), "already enrolled"},
		{"d", strings.Replace(e.joinToken(1, nil), e.ca.Fingerprint(), strings.Repeat("0", 64), 1), "fingerprint"},
	} {
		_, errc := e.startWorker(config.Worker{Name: c.name, JoinToken: c.token})
		select {
		case err := <-errc:
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
			}
		case <-time.After(20 * time.Second):
			t.Errorf("%s: enrolled", c.name)
		}
	}
	select {
	case err := <-errc:
		t.Fatalf("worker a stopped: %v", err)
	default:
	}
}

// TestDisconnectMidRun stops the gateway while an execution runs: the
// worker keeps running and buffers its reports, which arrive when the
// gateway is back (D-052).
func TestDisconnectMidRun(t *testing.T) {
	e := newEnv(t)
	e.startWorker(config.Worker{Name: "w", JoinToken: e.joinToken(1, nil)})
	ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{
		{Command: "echo before; sleep 3; echo after-${node.name}"},
		{Command: "echo second-step"},
	}})
	e.waitFor(ex.ID, 10*time.Second, func(ex store.Execution) bool { return ex.Status == store.ExecRunning })
	time.Sleep(500 * time.Millisecond)
	e.stopGateway()
	time.Sleep(4 * time.Second) // the steps finish while disconnected
	if got, _ := e.st.GetExecution(context.Background(), ex.ID); got.Status != store.ExecRunning {
		t.Fatalf("while disconnected: %s", got.Status)
	}
	e.restartGateway()
	got := e.wait(ex.ID)
	out := e.output(ex.ID)
	if got.Status != store.ExecSucceeded || !strings.Contains(out, "after-web-01") || !strings.Contains(out, "second-step") {
		t.Fatalf("after reconnect: %s %s\n%s", got.Status, got.Error, out)
	}
}

func TestRevokedWorkerIsRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, errc := e.startWorker(config.Worker{Name: "w", JoinToken: e.joinToken(1, nil)})
	deadline := time.Now().Add(10 * time.Second)
	for !e.eng.Connected("w") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	w, err := e.st.GetWorkerByName(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.gw.Revoke(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for e.eng.Connected("w") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if e.eng.Connected("w") {
		t.Fatal("revoked worker still connected")
	}
	ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "true"}}})
	time.Sleep(2 * time.Second)
	if got, _ := e.st.GetExecution(ctx, ex.ID); got.Status != store.ExecQueued {
		t.Fatalf("a revoked worker took work: %s", got.Status)
	}
	select {
	case err := <-errc:
		t.Fatalf("worker exited: %v", err) // it keeps retrying, logging the rejection
	default:
	}
}

func TestRenewCertificate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	stop, _ := e.startWorker(config.Worker{Name: "w", DataDir: dir, JoinToken: e.joinToken(1, nil)})
	deadline := time.Now().Add(10 * time.Second)
	for !e.eng.Connected("w") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	stop()
	before, _ := e.st.GetWorkerByName(ctx, "w")

	pair, err := os.ReadFile(filepath.Join(dir, "worker.pem"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(pair, pair)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		InsecureSkipVerify: true, VerifyPeerCertificate: pki.VerifyServer(e.ca.Pool()),
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewWorkerServiceClient(conn)
	key, _ := pki.GenerateKey()
	csr, _ := pki.NewCSR(key, "w")
	resp, err := client.RenewCertificate(ctx, &pb.RenewCertificateRequest{CsrDer: csr})
	if err != nil {
		t.Fatal(err)
	}
	renewed, err := pki.ParseCertificatePEM(resp.CertificatePem)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := e.st.GetWorkerByName(ctx, "w")
	if id, _ := pki.WorkerID(renewed); id != before.ID || after.CertSerial == before.CertSerial || after.CertSerial != renewed.SerialNumber.Text(16) {
		t.Fatalf("renewed: id %s, serial %s -> %s", id, before.CertSerial, after.CertSerial)
	}

	if err := e.gw.Revoke(ctx, before.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.RenewCertificate(ctx, &pb.RenewCertificateRequest{CsrDer: csr}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked worker renewed: %v", err)
	}
}

// TestRepositoryContentOverGateway runs a script from a repository on a
// remote worker: the worker fetches the pinned commit through the gateway.
func TestRepositoryContentOverGateway(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := t.TempDir()
	repo, err := git.PlainInitWithOptions(src, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(src, "scripts"), 0o755)
	os.WriteFile(filepath.Join(src, "scripts/check.sh"), []byte("#!/bin/sh\necho \"repo script on $1\"\n"), 0o755)
	wt, _ := repo.Worktree()
	wt.AddWithOptions(&git.AddOptions{All: true})
	wt.Commit("init", &git.CommitOptions{Author: &object.Signature{Name: "a", When: time.Now()}})
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := mirrors.Fetch(ctx, "r1", src, "main", gitsync.Auth{})
	if err != nil {
		t.Fatal(err)
	}
	e.eng.UseSystem(nil, func(_ context.Context, id, sha string) (string, error) { return mirrors.Snapshot(id, sha) })

	e.startWorker(config.Worker{Name: "w", JoinToken: e.joinToken(1, nil)})
	spec := jobs.Spec{Targets: target, Steps: []jobs.Step{{Script: &jobs.Script{Path: "scripts/check.sh", Repository: "infra", Args: []string{"${node.name}"}}}}}
	spec.Normalize()
	raw, _ := json.Marshal(spec)
	ex, err := e.st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, JobName: "t",
		Spec: raw, Trigger: "manual", Repositories: map[string]store.PinnedRepository{"infra": {ID: "r1", Commit: c.SHA}}})
	if err != nil {
		t.Fatal(err)
	}
	e.eng.Notify()
	got := e.wait(ex.ID)
	if out := e.output(ex.ID); got.Status != store.ExecSucceeded || !strings.Contains(out, "repo script on web-01") {
		t.Fatalf("%s (%s)\n%s", got.Status, got.Error, out)
	}
	// A worker can't fetch commits its executions didn't pin.
	if _, err := e.eng.Snapshot(ctx, ex.ID, "r1", strings.Repeat("0", 40)); err == nil {
		t.Fatal("served an unpinned commit")
	}
}

func TestRemoteServerRevocationClosesOpenSession(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.startWorker(config.Worker{Name: "w-remote", JoinToken: e.joinToken(1, nil)})
	deadline := time.Now().Add(10 * time.Second)
	for !e.eng.Connected("w-remote") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	w, err := e.st.GetWorkerByName(ctx, "w-remote")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate another server replica revoking the worker in the shared DB
	// without calling local Disconnect on this gateway.
	if ok, err := e.st.RevokeWorker(ctx, w.ID, store.Now()); err != nil || !ok {
		t.Fatalf("RevokeWorker = %v, %v", ok, err)
	}
	ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "true"}}})
	deadline = time.Now().Add(10 * time.Second)
	for e.eng.Connected("w-remote") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if e.eng.Connected("w-remote") {
		t.Fatal("revoked worker still connected after DB revocation")
	}
	if got, _ := e.st.GetExecution(ctx, ex.ID); got.Status != store.ExecQueued {
		t.Fatalf("revoked worker kept execution: status=%s worker=%q", got.Status, got.Worker)
	}
}

func TestReportRejectsNonTerminalFinishedStatus(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir := t.TempDir()
	stop, _ := e.startWorker(config.Worker{Name: "w-status", DataDir: dir, JoinToken: e.joinToken(1, nil)})
	deadline := time.Now().Add(10 * time.Second)
	for !e.eng.Connected("w-status") && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	stop()

	pair, err := os.ReadFile(filepath.Join(dir, "worker.pem"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(pair, pair)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		InsecureSkipVerify: true, VerifyPeerCertificate: pki.VerifyServer(e.ca.Pool()),
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewWorkerServiceClient(conn)

	ex := e.queue(jobs.Spec{Targets: target, Steps: []jobs.Step{{Command: "true"}}})
	_, _ = e.st.MarkExecutionDispatched(ctx, ex.ID, "w-status", store.Now())
	_, _ = e.st.MarkExecutionRunning(ctx, ex.ID, "w-status", store.Now())

	_, err = client.Report(ctx, &pb.ReportRequest{
		ExecutionId: ex.ID,
		Event:       &pb.ReportRequest_Finished{Finished: &pb.Finished{Status: store.ExecQueued}},
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
	if got, _ := e.st.GetExecution(ctx, ex.ID); got.Status != store.ExecRunning {
		t.Fatalf("execution status changed to %s", got.Status)
	}
}

func TestRemoteWorkerReceivesLargePlan(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	inv, err := e.st.GetInventoryByName(ctx, e.project.ID, "prod")
	if err != nil {
		t.Fatal(err)
	}
	// Exceed gRPC's 4 MiB default message receive limit in the serialized Lease.
	if _, err := e.st.CreateNode(ctx, store.NewNode{
		InventoryID: inv.ID, Name: "big-01", Hostname: e.ssh.Host, Tags: []string{"large"},
		Attributes: map[string]string{"blob": strings.Repeat("x", 5<<20)},
	}); err != nil {
		t.Fatal(err)
	}

	e.startWorker(config.Worker{Name: "w-large", DataDir: t.TempDir(), JoinToken: e.joinToken(1, nil)})
	ex := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod", Filter: "tags:large"}, Steps: []jobs.Step{{Command: "true"}}})
	got := e.wait(ex.ID)
	if got.Status != store.ExecSucceeded {
		t.Fatalf("status = %s, error = %q", got.Status, got.Error)
	}
}
