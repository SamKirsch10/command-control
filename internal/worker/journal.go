package worker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/workerapi"
	"github.com/samkirsch10/command-control/internal/workerproto"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// maxBuffered caps undelivered output per execution (D-052). Past it,
// output is dropped with a marker; results are always kept.
var maxBuffered int64 = 512 << 20

// journal is the on-disk buffer of one execution's reports (D-052): every
// report is appended to <data_dir>/buffer/<execution>/events.jsonl and a
// sender delivers them in order, at least once, retrying while the server
// is unreachable. The worker keeps running through disconnects, and
// leftover journals are delivered after a restart.
type journal struct {
	id     string
	dir    string
	send   func(context.Context, *pb.ReportRequest) error
	logger *slog.Logger
	done   func() // called once everything was delivered

	mu        sync.Mutex
	f         *os.File
	written   int64 // bytes appended
	acked     int64 // bytes delivered
	finished  bool  // the final report is in the journal
	truncated bool
	wake      chan struct{}
}

func openJournal(dir, id string, send func(context.Context, *pb.ReportRequest) error, logger *slog.Logger) (*journal, error) {
	d := filepath.Join(dir, id)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(d, "events.jsonl"), os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	j := &journal{id: id, dir: d, send: send, logger: logger, f: f, written: fi.Size(), wake: make(chan struct{}, 1)}
	if b, err := os.ReadFile(filepath.Join(d, "acked")); err == nil {
		j.acked, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		j.acked = min(j.acked, j.written)
	}
	return j, nil
}

var jsonOpts = protojson.MarshalOptions{}

// append adds a report.
func (j *journal) append(r *pb.ReportRequest) error {
	r.ExecutionId = j.id
	b, err := jsonOpts.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := r.Event.(*pb.ReportRequest_Finished); ok {
		j.finished = true
	}
	if j.f == nil {
		return errors.New("report buffer closed")
	}
	if _, err := j.f.Write(b); err != nil {
		return err
	}
	j.written += int64(len(b))
	select {
	case j.wake <- struct{}{}:
	default:
	}
	return nil
}

// close marks the journal complete without a final report, so its sender
// removes it once the rest is delivered.
func (j *journal) close() {
	j.mu.Lock()
	j.finished = true
	j.mu.Unlock()
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

// appendOutput adds output unless the undelivered backlog is over the cap.
func (j *journal) appendOutput(chunks []logstore.Chunk) error {
	j.mu.Lock()
	full := j.written-j.acked >= maxBuffered
	first := full && !j.truncated
	if full {
		j.truncated = true
	} else {
		j.truncated = false
	}
	j.mu.Unlock()
	if full {
		if !first || len(chunks) == 0 {
			return nil
		}
		chunks = []logstore.Chunk{{
			Seq: chunks[0].Seq, Time: time.Now().UTC(), Step: -1, Stream: logstore.System,
			Data: fmt.Sprintf("output truncated: the worker couldn't deliver it and its buffer for this execution is full (%d MiB)\n", maxBuffered>>20),
		}}
	}
	return j.append(&pb.ReportRequest{Event: &pb.ReportRequest_Output{Output: &pb.Output{Chunks: workerproto.ToChunks(chunks)}}})
}

// deliver sends the journal to the server until it is finished and fully
// delivered, or ctx ends. It removes the journal when done.
func (j *journal) deliver(ctx context.Context) {
	defer func() {
		if j.done != nil {
			j.done()
		}
	}()
	backoff := time.Second
	for {
		j.mu.Lock()
		off, end, finished := j.acked, j.written, j.finished
		j.mu.Unlock()
		if off == end {
			if finished {
				j.remove()
				return
			}
			j.compact()
			select {
			case <-j.wake:
				continue
			case <-ctx.Done():
				return
			}
		}
		line, err := readLine(j.f, off, end)
		if err != nil {
			j.logger.Error("reading the report buffer", "execution", j.id, "error", err)
			j.closeFile()
			return
		}
		var r pb.ReportRequest
		if err := protojson.Unmarshal(bytes.TrimSpace(line), &r); err != nil {
			j.logger.Error("skipping a corrupt buffered report", "execution", j.id, "error", err)
		} else if err := j.send(ctx, &r); err != nil {
			if ctx.Err() != nil {
				return
			}
			if retryable(err) {
				select {
				case <-time.After(backoff):
				case <-ctx.Done():
					return
				}
				backoff = min(backoff*2, 30*time.Second)
				continue
			}
			j.logger.Warn("the server refused a report; skipping it", "execution", j.id, "error", err)
		}
		backoff = time.Second
		j.mu.Lock()
		j.acked = off + int64(len(line))
		acked := j.acked
		j.mu.Unlock()
		_ = writeFile(filepath.Join(j.dir, "acked"), []byte(strconv.FormatInt(acked, 10)), 0o600)
	}
}

// compact empties a fully delivered journal so it doesn't grow with the
// whole output of a long execution.
func (j *journal) compact() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f == nil || j.acked != j.written || j.written == 0 || j.finished {
		return
	}
	if err := j.f.Truncate(0); err != nil {
		return
	}
	j.written, j.acked = 0, 0
	_ = writeFile(filepath.Join(j.dir, "acked"), []byte("0"), 0o600)
}

func (j *journal) closeFile() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f != nil {
		_ = j.f.Close()
		j.f = nil
	}
}

func (j *journal) remove() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.f != nil {
		_ = j.f.Close()
		j.f = nil
	}
	if err := os.RemoveAll(j.dir); err != nil {
		j.logger.Error("removing a delivered report buffer", "execution", j.id, "error", err)
	}
}

// readLine reads the line starting at off (before end).
func readLine(f *os.File, off, end int64) ([]byte, error) {
	r := bufio.NewReader(io.NewSectionReader(f, off, end-off))
	line, err := r.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return line, nil
}

// retryable reports whether a failed report should be sent again.
func retryable(err error) bool {
	switch status.Code(err) {
	case codes.FailedPrecondition, codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.Unauthenticated:
		return false
	}
	return true
}

// journalReporter reports an execution through its journal. Started is the
// exception: it is confirmed with the server synchronously, so a worker
// never runs an execution whose lease it lost.
type journalReporter struct {
	j       *journal
	started func(context.Context) error
	onDone  func()
}

func (r *journalReporter) Started(ctx context.Context) error { return r.started(ctx) }

func (r *journalReporter) NodeStatus(_ context.Context, node, st, errMsg string) error {
	return r.j.append(&pb.ReportRequest{Event: &pb.ReportRequest_NodeStatus{NodeStatus: &pb.NodeStatus{Node: node, Status: st, Error: errMsg}}})
}

func (r *journalReporter) StepResult(_ context.Context, s workerapi.StepResult) error {
	return r.j.append(&pb.ReportRequest{Event: &pb.ReportRequest_StepResult{StepResult: workerproto.ToStepResult(s)}})
}

func (r *journalReporter) Output(_ context.Context, chunks []logstore.Chunk) error {
	return r.j.appendOutput(chunks)
}

func (r *journalReporter) HostKeyLearned(_ context.Context, host string, port int, key string) error {
	return r.j.append(&pb.ReportRequest{Event: &pb.ReportRequest_HostKey{HostKey: &pb.HostKey{Host: host, Port: int32(port), PublicKey: key}}})
}

func (r *journalReporter) InventoryResult(_ context.Context, data []byte) error {
	return r.j.append(&pb.ReportRequest{Event: &pb.ReportRequest_InventoryResult{InventoryResult: &pb.InventoryResult{Json: data}}})
}

func (r *journalReporter) Finished(_ context.Context, st, errMsg string) error {
	err := r.j.append(&pb.ReportRequest{Event: &pb.ReportRequest_Finished{Finished: &pb.Finished{Status: st, Error: errMsg}}})
	if r.onDone != nil {
		r.onDone()
	}
	return err
}
