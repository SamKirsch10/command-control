// Package logstore stores execution output (D-014, sdd/storage.md) and fans
// out live output to viewers. The filesystem backend writes one JSON-lines
// file per execution and gzips it when the execution finishes.
package logstore

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Streams.
const (
	Stdout = "stdout"
	Stderr = "stderr"
	System = "system" // messages from command-control itself
)

// Chunk is a piece of output. Seq increases by one per chunk within an
// execution; appends ignore chunks at or below the last stored Seq, so
// at-least-once delivery doesn't duplicate output.
type Chunk struct {
	Seq    int64     `json:"seq"`
	Time   time.Time `json:"ts"`
	Step   int       `json:"step"` // step index, -1 for execution-level messages
	Node   string    `json:"node,omitempty"`
	Stream string    `json:"stream"`
	Data   string    `json:"data"`
}

// ErrFinalized is returned when appending to output that was finalized.
var ErrFinalized = errors.New("output is finalized")

// Store persists execution output.
type Store interface {
	Append(ctx context.Context, executionID string, chunks []Chunk) error
	// Read returns up to limit chunks with Seq > after, and whether more follow.
	Read(ctx context.Context, executionID string, after int64, limit int) ([]Chunk, bool, error)
	// Finalize marks the output complete (the filesystem store compresses it).
	Finalize(ctx context.Context, executionID string) error
	Delete(ctx context.Context, executionID string) error
	// LastSeq is the highest stored Seq (0 if none), so the server can add
	// its own messages after a worker's.
	LastSeq(ctx context.Context, executionID string) (int64, error)
}

// FS is a filesystem Store rooted at a directory.
type FS struct {
	dir string

	mu         sync.Mutex
	open       map[string]*appender
	finalizing map[string]chan struct{}
}

type appender struct {
	f       *os.File
	lastSeq int64
}

// NewFS creates the directory if needed.
func NewFS(dir string) (*FS, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	return &FS{dir: dir, open: map[string]*appender{}, finalizing: map[string]chan struct{}{}}, nil
}

var idRe = regexp.MustCompile(`^[0-9A-Za-z]{1,64}$`)

func (s *FS) paths(id string) (plain, gz string, err error) {
	if !idRe.MatchString(id) {
		return "", "", fmt.Errorf("invalid execution id %q", id)
	}
	base := filepath.Join(s.dir, id+".jsonl")
	return base, base + ".gz", nil
}

func (s *FS) Append(_ context.Context, id string, chunks []Chunk) error {
	plain, gz, err := s.paths(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finalizing[id] != nil {
		return fmt.Errorf("output of %s: %w", id, ErrFinalized)
	}
	a := s.open[id]
	if a == nil {
		if _, err := os.Stat(gz); err == nil {
			return fmt.Errorf("output of %s: %w", id, ErrFinalized)
		}
		last, err := lastSeq(plain)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(plain, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		a = &appender{f: f, lastSeq: last}
		s.open[id] = a
	}
	w := bufio.NewWriter(a.f)
	enc := json.NewEncoder(w)
	for _, c := range chunks {
		if c.Seq <= a.lastSeq {
			continue
		}
		if err := enc.Encode(c); err != nil {
			return err
		}
		a.lastSeq = c.Seq
	}
	return w.Flush()
}

// lastSeq scans an existing file (after a restart) for its highest Seq.
func lastSeq(path string) (int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var last int64
	err = scanChunks(f, func(c Chunk) bool { last = max(last, c.Seq); return true })
	return last, err
}

func (s *FS) Read(_ context.Context, id string, after int64, limit int) ([]Chunk, bool, error) {
	plain, gz, err := s.paths(id)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = 1000
	}
	var r io.Reader
	if f, err := os.Open(plain); err == nil {
		defer f.Close()
		r = f
	} else if f, err := os.Open(gz); err == nil {
		defer f.Close()
		zr, err := gzip.NewReader(f)
		if err != nil {
			return nil, false, err
		}
		defer zr.Close()
		r = zr
	} else {
		return nil, false, nil // no output yet
	}
	var out []Chunk
	more := false
	err = scanChunks(r, func(c Chunk) bool {
		if c.Seq <= after {
			return true
		}
		if len(out) == limit {
			more = true
			return false
		}
		out = append(out, c)
		return true
	})
	return out, more, err
}

func (s *FS) Finalize(_ context.Context, id string) error {
	plain, gz, err := s.paths(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if ch := s.finalizing[id]; ch != nil {
		s.mu.Unlock()
		<-ch
		return nil
	}
	done := make(chan struct{})
	s.finalizing[id] = done
	if a := s.open[id]; a != nil {
		a.f.Close()
		delete(s.open, id)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.finalizing, id)
		close(done)
		s.mu.Unlock()
	}()

	in, err := os.Open(plain)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // no output, or already finalized
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(s.dir, id+".jsonl.gz.tmp-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o600); err != nil {
		out.Close()
		return err
	}
	zw := gzip.NewWriter(out)
	if _, err := io.Copy(zw, in); err != nil {
		out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, gz); err != nil {
		return err
	}
	cleanupTmp = false
	return os.Remove(plain)
}

func (s *FS) Delete(_ context.Context, id string) error {
	plain, gz, err := s.paths(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for s.finalizing[id] != nil {
		ch := s.finalizing[id]
		s.mu.Unlock()
		<-ch
		s.mu.Lock()
	}
	if a := s.open[id]; a != nil {
		a.f.Close()
		delete(s.open, id)
	}
	s.mu.Unlock()
	for _, p := range []string{plain, gz} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (s *FS) LastSeq(_ context.Context, id string) (int64, error) {
	plain, gz, err := s.paths(id)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	if a := s.open[id]; a != nil {
		defer s.mu.Unlock()
		return a.lastSeq, nil
	}
	s.mu.Unlock()
	if last, err := lastSeq(plain); err != nil || last > 0 {
		return last, err
	}
	f, err := os.Open(gz)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	var last int64
	err = scanChunks(zr, func(c Chunk) bool { last = max(last, c.Seq); return true })
	return last, err
}

// Close releases open files.
func (s *FS) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, a := range s.open {
		a.f.Close()
		delete(s.open, id)
	}
	return nil
}

func scanChunks(r io.Reader, fn func(Chunk) bool) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var c Chunk
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			continue // a torn final line after a crash
		}
		if !fn(c) {
			return nil
		}
	}
	return sc.Err()
}

// --- live fan-out

// Event is something a live viewer should see.
type Event struct {
	Chunks []Chunk
	// Status is set when the execution's status changed.
	Status string
}

// Hub fans out live events per execution. A subscriber that falls behind
// is dropped (its channel closed); it then re-reads from the Store.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[chan Event]struct{}
	// relay, when set, connects this hub to other servers' (STO-L2).
	relay *Relay
}

// NewHub creates a Hub.
func NewHub() *Hub { return &Hub{subs: map[string]map[chan Event]struct{}{}} }

// Subscribe returns a channel of events for an execution and a function
// that unsubscribes. The channel is closed if the subscriber lags.
func (h *Hub) Subscribe(executionID string) (<-chan Event, func()) {
	ch := make(chan Event, 256)
	h.mu.Lock()
	if h.subs[executionID] == nil {
		h.subs[executionID] = map[chan Event]struct{}{}
	}
	h.subs[executionID][ch] = struct{}{}
	h.mu.Unlock()
	if h.relay != nil {
		// Before the caller reads stored output, so nothing falls between.
		h.relay.watch(executionID)
	}
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[executionID][ch]; ok {
			delete(h.subs[executionID], ch)
			close(ch)
		}
		if len(h.subs[executionID]) == 0 {
			delete(h.subs, executionID)
			if h.relay != nil {
				h.relay.forget(executionID)
			}
		}
	}
}

// Publish sends an event to an execution's subscribers without blocking,
// and tells other servers about it.
func (h *Hub) Publish(executionID string, ev Event) {
	h.deliver(executionID, ev)
	if h.relay != nil {
		h.relay.published(executionID, ev)
	}
}

// deliver sends an event to this server's subscribers only.
func (h *Hub) deliver(executionID string, ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[executionID] {
		select {
		case ch <- ev:
		default:
			delete(h.subs[executionID], ch)
			close(ch)
		}
	}
}
