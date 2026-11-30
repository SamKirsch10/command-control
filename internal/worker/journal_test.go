package worker

import (
	"context"
	"crypto/x509"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
