package worker

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/samkirsch10/command-control/internal/config"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// fakeServer records reports; it is unreachable until up is set.
type fakeServer struct {
	mu   sync.Mutex
	up   bool
	got  []*pb.ReportRequest
	seen chan struct{}
}

func (f *fakeServer) send(_ context.Context, r *pb.ReportRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.up {
		return status.Error(codes.Unavailable, "down")
	}
	f.got = append(f.got, r)
	select {
	case f.seen <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakeServer) kinds() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var k []string
	for _, r := range f.got {
		switch e := r.Event.(type) {
		case *pb.ReportRequest_Output:
			for _, c := range e.Output.Chunks {
				k = append(k, "out:"+strings.TrimSpace(c.Data))
			}
		case *pb.ReportRequest_StepResult:
			k = append(k, "step:"+e.StepResult.Status)
		case *pb.ReportRequest_Finished:
			k = append(k, "finished:"+e.Finished.Status)
		}
	}
	return strings.Join(k, " ")
}

func chunk(seq int64, data string) []logstore.Chunk {
	return []logstore.Chunk{{Seq: seq, Time: time.Now(), Stream: logstore.Stdout, Node: "n1", Data: data + "\n"}}
}

func TestJournalBuffersWhileDisconnected(t *testing.T) {
	old := maxBuffered
	maxBuffered = 600
	t.Cleanup(func() { maxBuffered = old })
	dir := t.TempDir()
	srv := &fakeServer{seen: make(chan struct{}, 1)}
	j, err := openJournal(dir, "01EXEC", srv.send, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	delivered := make(chan struct{})
	j.done = func() { close(delivered) }
	go j.deliver(ctx)

	rep := &journalReporter{j: j}
	for i := range 20 { // more than fits: later output is dropped once, with a marker
		if err := rep.Output(ctx, chunk(int64(i+1), strings.Repeat("x", 10)+"-"+string(rune('a'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	code := 0
	rep.StepResult(ctx, workerapi.StepResult{Node: "n1", Status: store.ResultSucceeded, ExitCode: &code})
	rep.Finished(ctx, store.ExecSucceeded, "")

	srv.mu.Lock()
	srv.up = true
	srv.mu.Unlock()
	select {
	case <-delivered:
	case <-time.After(20 * time.Second):
		t.Fatalf("not delivered: %s", srv.kinds())
	}
	k := srv.kinds()
	if !strings.HasPrefix(k, "out:xxxxxxxxxx-a ") || !strings.Contains(k, "output truncated") ||
		!strings.HasSuffix(k, "step:succeeded finished:succeeded") || strings.Contains(k, "-t") {
		t.Fatalf("delivered: %s", k)
	}
	if _, err := os.Stat(filepath.Join(dir, "01EXEC")); !os.IsNotExist(err) {
		t.Fatalf("journal not removed: %v", err)
	}
}

// TestJournalResumesAfterRestart delivers only what wasn't acknowledged.
func TestJournalResumesAfterRestart(t *testing.T) {
	dir := t.TempDir()
	srv := &fakeServer{up: true, seen: make(chan struct{}, 10)}
	j, _ := openJournal(dir, "01EXEC", srv.send, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(context.Background())
	go j.deliver(ctx)
	rep := &journalReporter{j: j}
	rep.Output(ctx, chunk(1, "one"))
	<-srv.seen
	time.Sleep(50 * time.Millisecond) // the acknowledgement is recorded
	cancel()
	srv.mu.Lock()
	srv.up = false
	srv.mu.Unlock()
	rep.Output(context.Background(), chunk(2, "two"))
	rep.Finished(context.Background(), store.ExecFailed, "boom")
	j.f.Close() // the worker stops

	srv.mu.Lock()
	srv.got, srv.up = nil, true
	srv.mu.Unlock()
	j2, err := openJournal(dir, "01EXEC", srv.send, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	j2.finished = true
	done := make(chan struct{})
	j2.done = func() { close(done) }
	go j2.deliver(context.Background())
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("leftover journal not delivered")
	}
	if k := srv.kinds(); k != "out:two finished:failed" {
		t.Fatalf("after restart delivered %q", k)
	}
}

func TestRenewDue(t *testing.T) {
	now := time.Now()
	leaf := &x509.Certificate{NotBefore: now.Add(-10 * 24 * time.Hour), NotAfter: now.Add(20 * 24 * time.Hour)}
	if renewDue(leaf, now) {
		t.Error("renewing at 1/3 of the lifetime")
	}
	if !renewDue(leaf, now.Add(11*24*time.Hour)) {
		t.Error("not renewing past 2/3 of the lifetime")
	}
}

func TestJournalDeliverClosesFileOnReadError(t *testing.T) {
	dir := t.TempDir()
	srv := &fakeServer{seen: make(chan struct{}, 1)}
	j, err := openJournal(dir, "01READERR", srv.send, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	// Advance written beyond EOF so readLine returns an error.
	j.mu.Lock()
	j.written = 100
	j.mu.Unlock()
	done := make(chan struct{})
	j.done = func() { close(done) }
	go j.deliver(context.Background())
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deliver did not exit on readLine error")
	}
	j.mu.Lock()
	closed := j.f == nil
	j.mu.Unlock()
	if !closed {
		t.Fatal("journal file handle was not closed on readLine error")
	}
}

func TestRemoteRunShutdownBoundsJournalWait(t *testing.T) {
	oldGrace := journalShutdownGrace
	journalShutdownGrace = 100 * time.Millisecond
	t.Cleanup(func() { journalShutdownGrace = oldGrace })

	// Dial an unreachable listener so report delivery fails and retries.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	jctx, jcancel := context.WithCancel(context.Background())
	r := &remote{
		cfg:     config.Worker{DataDir: t.TempDir()},
		name:    "w",
		logger:  slog.New(slog.DiscardHandler),
		conn:    conn,
		client:  pb.NewWorkerServiceClient(conn),
		ready:   make(chan struct{}),
		jctx:    jctx,
		jcancel: jcancel,
		waiters: map[string]chan *pb.Lease{},
		cancels: map[string]chan struct{}{},
		running: map[string]*journal{},
	}
	j, err := openJournal(r.bufferDir(), "01UNREACH", r.report, r.logger)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.append(&pb.ReportRequest{Event: &pb.ReportRequest_Finished{Finished: &pb.Finished{Status: store.ExecSucceeded}}}); err != nil {
		t.Fatal(err)
	}
	r.journals.Add(1)
	j.done = func() { r.journals.Done() }
	go j.deliver(r.jctx)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("remote.run deadlocked on shutdown with unreachable server")
	}
	if !errors.Is(r.jctx.Err(), context.Canceled) {
		t.Fatal("r.jctx was not canceled after shutdown grace")
	}
}
