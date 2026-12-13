package worker

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// sink numbers chunks and sends them to the reporter in batches.
type sink struct {
	rep    workerapi.Reporter
	ctx    context.Context
	masker *masker

	sendMu sync.Mutex // serializes Output deliveries so Seq stays monotonic
	mu     sync.Mutex
	seq    int64
	buf    []logstore.Chunk
	done   chan struct{}
	ended  chan struct{}
}

const (
	flushEvery = 100 * time.Millisecond
	flushSize  = 200
)

func newSink(ctx context.Context, rep workerapi.Reporter, m *masker) *sink {
	s := &sink{rep: rep, ctx: ctx, masker: m, done: make(chan struct{}), ended: make(chan struct{})}
	go func() {
		defer close(s.ended)
		t := time.NewTicker(flushEvery)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.flush()
			case <-s.done:
				s.flush()
				return
			}
		}
	}()
	return s
}

func (s *sink) emit(step int, node, stream, data string) {
	s.mu.Lock()
	s.seq++
	s.buf = append(s.buf, logstore.Chunk{Seq: s.seq, Time: time.Now().UTC(), Step: step, Node: node, Stream: stream, Data: data})
	full := len(s.buf) >= flushSize
	s.mu.Unlock()
	if full {
		s.flush()
	}
}

// system writes a command-control message into the log.
func (s *sink) system(step int, node, format string, args ...any) {
	s.emit(step, node, logstore.System, s.masker.mask(fmt.Sprintf(format, args...))+"\n")
}

func (s *sink) flush() {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.mu.Lock()
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()
	if len(batch) > 0 {
		_ = s.rep.Output(s.ctx, batch)
	}
}

func (s *sink) close() {
	close(s.done)
	<-s.ended
}

// masker replaces known secret values with **** (SEC-H1).
type masker struct {
	mu     sync.RWMutex
	values []string
}

// minMaskLength skips very short secrets, which would mask ordinary text.
const minMaskLength = 4

func newMasker(secrets []string) *masker {
	m := &masker{}
	m.add(secrets...)
	return m
}

func (m *masker) add(secrets ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := make(map[string]bool, len(m.values))
	for _, v := range m.values {
		seen[v] = true
	}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) >= minMaskLength && !seen[v] {
			seen[v] = true
			m.values = append(m.values, v)
		}
	}
	for _, s := range secrets {
		add(s)
		// Multi-line secrets (private keys) can surface line by line.
		if strings.Contains(s, "\n") {
			for _, line := range strings.Split(s, "\n") {
				if len(strings.TrimSpace(line)) >= 8 {
					add(line)
				}
			}
		}
	}
	sort.Slice(m.values, func(i, j int) bool { return len(m.values[i]) > len(m.values[j]) })
}

func (m *masker) mask(s string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.values {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, "****")
		}
	}
	return s
}

// lineWriter turns a command's output stream into masked log lines and
// captures ::set-output lines (D-022) from stdout.
type lineWriter struct {
	sink   *sink
	step   int
	node   string
	stream string
	// nodeOf, when set, picks each line's node (output that covers several
	// nodes, like ansible-playbook's); "" leaves the line untagged.
	nodeOf func(line string) string

	mu      sync.Mutex
	partial []byte
	// outputs captured from ::set-output
	outputs map[string]string
	heredoc *heredoc
}

type heredoc struct {
	key, delim string
	lines      []string
	bytes      int
	overflow   bool
}

// maxLine bounds buffering of output without newlines.
const maxLine = 16 << 10

func newLineWriter(s *sink, step int, node, stream string) *lineWriter {
	return &lineWriter{sink: s, step: step, node: node, stream: stream, outputs: map[string]string{}}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, p...)
	for {
		i := indexNewline(w.partial)
		if i < 0 {
			break
		}
		w.line(string(w.partial[:i+1]))
		w.partial = w.partial[i+1:]
	}
	if len(w.partial) >= maxLine {
		w.line(string(w.partial))
		w.partial = nil
	}
	return len(p), nil
}

func indexNewline(b []byte) int {
	for i, c := range b {
		if c == '\n' {
			return i
		}
	}
	return -1
}

// Close flushes a trailing partial line.
func (w *lineWriter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.line(string(w.partial) + "\n")
		w.partial = nil
	}
	if w.heredoc != nil {
		w.sink.system(w.step, w.node, "::set-output %s<<%s was never terminated; output ignored", w.heredoc.key, w.heredoc.delim)
		w.heredoc = nil
	}
}

var outputKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

const (
	maxOutputs     = 100
	maxOutputBytes = 64 << 10
)

func (w *lineWriter) line(l string) {
	if w.stream == logstore.Stdout {
		text := strings.TrimRight(l, "\r\n")
		if h := w.heredoc; h != nil {
			if text == h.delim {
				if h.overflow {
					w.sink.system(w.step, w.node, "ignored output %s: larger than %d bytes", h.key, maxOutputBytes)
				} else {
					w.setOutput(h.key, strings.Join(h.lines, "\n"))
				}
				w.heredoc = nil
			} else if !h.overflow {
				h.bytes += len(text) + 1
				if h.bytes > maxOutputBytes {
					h.overflow = true
					h.lines = nil
				} else {
					h.lines = append(h.lines, text)
				}
			}
			return
		}
		if spec, ok := strings.CutPrefix(text, "::set-output "); ok {
			if k, delim, ok := strings.Cut(spec, "<<"); ok && !strings.Contains(k, "=") {
				w.heredoc = &heredoc{key: strings.TrimSpace(k), delim: strings.TrimSpace(delim)}
			} else if k, v, ok := strings.Cut(spec, "="); ok {
				w.setOutput(strings.TrimSpace(k), v)
			} else {
				w.sink.system(w.step, w.node, "ignored malformed %q (use ::set-output key=value)", text)
			}
			return
		}
	}
	node := w.node
	if w.nodeOf != nil {
		node = w.nodeOf(strings.TrimRight(l, "\r\n"))
	}
	w.sink.emit(w.step, node, w.stream, w.sink.masker.mask(l))
}

func (w *lineWriter) setOutput(k, v string) {
	switch {
	case !outputKeyRe.MatchString(k):
		w.sink.system(w.step, w.node, "ignored output %q: keys are letters, digits and _", k)
	case len(v) > maxOutputBytes:
		w.sink.system(w.step, w.node, "ignored output %s: larger than %d bytes", k, maxOutputBytes)
	case len(w.outputs) >= maxOutputs && w.outputs[k] == "":
		w.sink.system(w.step, w.node, "ignored output %s: at most %d outputs per step", k, maxOutputs)
	default:
		w.outputs[k] = w.sink.masker.mask(v)
	}
}
