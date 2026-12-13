package logstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// RelayChannel is the Postgres channel servers exchange hints on (D-034).
const RelayChannel = "command_control_events"

// relayPoll is how often watched executions are re-read, which covers
// lost notifications and servers that can't notify.
const relayPoll = 2 * time.Second

// Signals other servers act on (besides live output).
const (
	// SignalWake: queued work may be claimable (a new execution, a freed
	// concurrency slot); idle workers look again.
	SignalWake = "wake"
	// SignalCancel: an execution's cancel was requested.
	SignalCancel = "cancel"
	// SignalWorkerRevoke: a worker was revoked on another server.
	SignalWorkerRevoke = "worker_revoke"
)

// Relay connects the hubs of servers that share a database, so live output
// and status changes reach viewers whichever server the worker reports to
// (STO-L2, D-034). It sends hints, never the output itself: a server with
// viewers of an execution reads new output from the shared Store.
type Relay struct {
	hub      *Hub
	notifier store.Notifier
	logs     Store
	status   func(ctx context.Context, id string) (string, error)
	logger   *slog.Logger
	self     string

	out chan string

	mu      sync.Mutex
	watched map[string]*watch
	// onSignal handles signals from other servers.
	onSignal func(kind, executionID string)
}

type watch struct {
	mu     sync.Mutex
	cursor int64  // the last seq delivered from the store
	status string // the last status delivered
}

// Share connects hub to other servers through n, before the hub is used;
// Run then does the work. logs must be readable by every server (the db,
// s3 or gcs store); status reads an execution's status. onSignal receives
// other servers' signals (see Signal).
func (h *Hub) Share(n store.Notifier, logs Store, status func(ctx context.Context, id string) (string, error),
	onSignal func(kind, executionID string), logger *slog.Logger) *Relay {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	r := &Relay{hub: h, notifier: n, logs: logs, status: status, logger: logger, self: hex.EncodeToString(b),
		out: make(chan string, 4096), watched: map[string]*watch{}, onSignal: onSignal}
	h.relay = r
	return r
}

// Run relays events until ctx ends.
func (r *Relay) Run(ctx context.Context) {
	go r.send(ctx)
	go r.poll(ctx)
	r.listen(ctx)
}

// Signal tells other servers something (SignalWake, SignalCancel).
func (h *Hub) Signal(kind, executionID string) {
	if h.relay != nil {
		h.relay.enqueue(kind, executionID, "")
	}
}

// Payloads are "<server> <kind> <execution> <arg>": kind "o" (output up
// to seq arg), "s" (status arg), or a signal.
func (r *Relay) enqueue(kind, id, arg string) {
	select {
	case r.out <- r.self + " " + kind + " " + id + " " + arg:
	default: // full: the poll catches up
	}
}

func (r *Relay) published(id string, ev Event) {
	if n := len(ev.Chunks); n > 0 {
		r.enqueue("o", id, strconv.FormatInt(ev.Chunks[n-1].Seq, 10))
	}
	if ev.Status != "" {
		r.enqueue("s", id, ev.Status)
	}
}

func (r *Relay) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case p := <-r.out:
			if err := r.notifier.Notify(ctx, RelayChannel, p); err != nil && ctx.Err() == nil {
				r.logger.Warn("notifying other servers", "error", err)
			}
		}
	}
}

func (r *Relay) listen(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := r.notifier.Listen(ctx, RelayChannel, func() { backoff = time.Second }, func(p string) { r.received(ctx, p) })
		if ctx.Err() != nil {
			return
		}
		r.logger.Warn("listening for other servers' events; retrying", "error", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (r *Relay) received(ctx context.Context, payload string) {
	f := strings.SplitN(payload, " ", 4)
	if len(f) != 4 || f[0] == r.self {
		return
	}
	kind, id, arg := f[1], f[2], f[3]
	switch kind {
	case "o":
		r.catchUp(ctx, id, "")
	case "s":
		r.catchUp(ctx, id, arg)
	default:
		if r.onSignal != nil {
			r.onSignal(kind, id)
		}
	}
}

// watch starts following an execution for this server's viewers.
func (r *Relay) watch(id string) {
	r.mu.Lock()
	if r.watched[id] != nil {
		r.mu.Unlock()
		return
	}
	w := &watch{}
	r.watched[id] = w
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cursor, _ = r.logs.LastSeq(ctx, id)
	w.status, _ = r.status(ctx, id)
}

func (r *Relay) forget(id string) {
	r.mu.Lock()
	delete(r.watched, id)
	r.mu.Unlock()
}

// catchUp delivers output stored since the last delivery, then status (if
// any), to this server's viewers of an execution.
func (r *Relay) catchUp(ctx context.Context, id, status string) {
	r.mu.Lock()
	w := r.watched[id]
	r.mu.Unlock()
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for range 20 { // up to 10,000 chunks a round
		chunks, more, err := r.logs.Read(ctx, id, w.cursor, 500)
		if err != nil {
			if ctx.Err() == nil {
				r.logger.Warn("reading output for live viewers", "execution", id, "error", err)
			}
			break
		}
		if len(chunks) > 0 {
			r.hub.deliver(id, Event{Chunks: chunks})
			w.cursor = chunks[len(chunks)-1].Seq
		}
		if !more {
			break
		}
	}
	if status != "" && (status != w.status || status == "progress") {
		if status != "progress" {
			w.status = status
		}
		r.hub.deliver(id, Event{Status: status})
	}
}

// poll re-reads watched executions, for notifications that never came.
func (r *Relay) poll(ctx context.Context) {
	t := time.NewTicker(relayPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r.mu.Lock()
		ids := make([]string, 0, len(r.watched))
		for id := range r.watched {
			ids = append(ids, id)
		}
		r.mu.Unlock()
		for _, id := range ids {
			st, err := r.status(ctx, id)
			if err != nil {
				st = ""
			}
			r.catchUp(ctx, id, st)
		}
	}
}
