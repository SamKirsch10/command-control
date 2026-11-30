// Package workerproto holds conversions between the worker protocol's wire
// types (workerv1) and the internal ones, shared by server and worker.
package workerproto

import (
	"time"

	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/workerapi"
	pb "github.com/samkirsch10/command-control/internal/workerproto/workerv1"
)

// FromStepResult converts a step result from the wire.
func FromStepResult(r *pb.StepResult) workerapi.StepResult {
	out := workerapi.StepResult{
		StepIndex: int(r.StepIndex), StepID: r.StepId, Node: r.Node, Status: r.Status, Attempts: int(r.Attempts),
		Outputs: r.Outputs, Error: r.Error, StartedAt: FromNanos(r.StartedAtUnixNano), FinishedAt: FromNanos(r.FinishedAtUnixNano),
	}
	if r.ExitCode != nil {
		c := int(*r.ExitCode)
		out.ExitCode = &c
	}
	return out
}

// ToStepResult converts a step result for the wire.
func ToStepResult(r workerapi.StepResult) *pb.StepResult {
	out := &pb.StepResult{
		StepIndex: int32(r.StepIndex), StepId: r.StepID, Node: r.Node, Status: r.Status, Attempts: int32(r.Attempts),
		Outputs: r.Outputs, Error: r.Error, StartedAtUnixNano: ToNanos(r.StartedAt), FinishedAtUnixNano: ToNanos(r.FinishedAt),
	}
	if r.ExitCode != nil {
		c := int32(*r.ExitCode)
		out.ExitCode = &c
	}
	return out
}

// FromChunks converts output chunks from the wire.
func FromChunks(cs []*pb.Chunk) []logstore.Chunk {
	out := make([]logstore.Chunk, len(cs))
	for i, c := range cs {
		out[i] = logstore.Chunk{Seq: c.Seq, Time: time.Unix(0, c.AtUnixNano).UTC(), Step: int(c.Step), Node: c.Node, Stream: c.Stream, Data: c.Data}
	}
	return out
}

// ToChunks converts output chunks for the wire.
func ToChunks(cs []logstore.Chunk) []*pb.Chunk {
	out := make([]*pb.Chunk, len(cs))
	for i, c := range cs {
		out[i] = &pb.Chunk{Seq: c.Seq, AtUnixNano: c.Time.UnixNano(), Step: int32(c.Step), Node: c.Node, Stream: c.Stream, Data: c.Data}
	}
	return out
}

// FromNanos converts a wire timestamp (0: none).
func FromNanos(n int64) *time.Time {
	if n == 0 {
		return nil
	}
	t := time.Unix(0, n).UTC()
	return &t
}

// ToNanos converts a timestamp for the wire.
func ToNanos(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixNano()
}
