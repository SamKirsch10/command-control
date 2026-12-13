package logstore

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// memNotifier connects listeners in process; drop loses every notification.
type memNotifier struct {
	mu        sync.Mutex
	listeners []func(string)
	drop      bool
}

func (n *memNotifier) Notify(_ context.Context, _, payload string) error {
	n.mu.Lock()
	ls, drop := append([]func(string){}, n.listeners...), n.drop
	n.mu.Unlock()
	if !drop {
		for _, l := range ls {
			l(payload)
		}
	}
	return nil
}

func (n *memNotifier) Listen(ctx context.Context, _ string, ready func(), fn func(string)) error {
	n.mu.Lock()
	n.listeners = append(n.listeners, fn)
	n.mu.Unlock()
	ready()
	<-ctx.Done()
	return ctx.Err()
}

func nextEvent(t *testing.T, ch <-chan Event, within time.Duration) Event {
	t.Helper()
	select {
	case ev := <-ch:
		return ev
	case <-time.After(within):
		t.Fatal("no event")
		return Event{}
	}
}

func TestRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logs := NewShared(newTestStore(t), nil, "")
	var statusMu sync.Mutex
	status := "running"
	statusOf := func(context.Context, string) (string, error) {
		statusMu.Lock()
		defer statusMu.Unlock()
		return status, nil
	}
	n := &memNotifier{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	signals := make(chan string, 4)
	a, b := NewHub(), NewHub()
	ra := a.Share(n, logs, statusOf, nil, logger)
	rb := b.Share(n, logs, statusOf, func(kind, id string) { signals <- kind + " " + id }, logger)
	go ra.Run(ctx)
	go rb.Run(ctx)
	for { // both listening
		n.mu.Lock()
		l := len(n.listeners)
		n.mu.Unlock()
		if l == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	id := "01HRELAYEXECUTION000000001"
	_ = logs.Append(ctx, id, seqChunks(1, 2)) // before anyone watched
	ch, unsub := b.Subscribe(id)
	defer unsub()

	// Server A ingests output; B's viewer gets it from the store.
	_ = logs.Append(ctx, id, seqChunks(3, 4))
	a.Publish(id, Event{Chunks: seqChunks(3, 4)})
	ev := nextEvent(t, ch, time.Second)
	if len(ev.Chunks) != 2 || ev.Chunks[0].Seq != 3 {
		t.Fatalf("relayed = %+v", ev)
	}
	a.Publish(id, Event{Status: "succeeded"})
	if ev := nextEvent(t, ch, time.Second); ev.Status != "succeeded" {
		t.Fatalf("relayed status = %+v", ev)
	}

	a.Signal(SignalCancel, id)
	if s := <-signals; s != "cancel "+id {
		t.Fatalf("signal = %q", s)
	}

	// Lost notifications: the poll catches up.
	n.mu.Lock()
	n.drop = true
	n.mu.Unlock()
	_ = logs.Append(ctx, id, seqChunks(5, 5))
	a.Publish(id, Event{Chunks: seqChunks(5, 5)})
	statusMu.Lock()
	status = "failed"
	statusMu.Unlock()
	got := map[string]bool{}
	for len(got) < 2 {
		ev := nextEvent(t, ch, 3*relayPoll)
		if len(ev.Chunks) == 1 && ev.Chunks[0].Seq == 5 {
			got["output"] = true
		}
		if ev.Status == "failed" {
			got["status"] = true
		}
	}
}

type slowReadStore struct {
	Store
	readStarted chan struct{}
	releaseRead chan struct{}
	once        sync.Once
}

func (s *slowReadStore) Read(ctx context.Context, id string, after int64, limit int) ([]Chunk, bool, error) {
	if s.readStarted != nil {
		s.once.Do(func() { close(s.readStarted) })
		select {
		case <-s.releaseRead:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	return s.Store.Read(ctx, id, after, limit)
}

func TestRelaySignalNotBlockedBySlowCatchUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	base := NewShared(newTestStore(t), nil, "")
	slow := &slowReadStore{Store: base, readStarted: make(chan struct{}), releaseRead: make(chan struct{})}
	n := &memNotifier{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	signals := make(chan string, 4)

	a, b := NewHub(), NewHub()
	ra := a.Share(n, base, func(context.Context, string) (string, error) { return "running", nil }, nil, logger)
	rb := b.Share(n, slow, func(context.Context, string) (string, error) { return "running", nil },
		func(kind, id string) { signals <- kind + " " + id }, logger)
	go ra.Run(ctx)
	go rb.Run(ctx)
	for {
		n.mu.Lock()
		l := len(n.listeners)
		n.mu.Unlock()
		if l == 2 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	id := "01HRELAYSLOWCATCHUP0000001"
	_, unsub := b.Subscribe(id)
	defer unsub()

	// Send an output event whose catchUp blocks on slow.Read, then immediately send SignalCancel.
	a.Publish(id, Event{Chunks: seqChunks(1, 1)})
	<-slow.readStarted
	a.Signal(SignalCancel, id)

	select {
	case s := <-signals:
		if s != "cancel "+id {
			t.Fatalf("signal = %q", s)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SignalCancel blocked behind slow catchUp")
	}
	close(slow.releaseRead)
}
