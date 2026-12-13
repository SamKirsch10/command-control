// Code shared verbatim by the sqlite and postgres packages (only the package
// clause and gen import differ); dialect specifics live in cols.go.
// TestSharedAdaptersInSync (store/opener) fails if the copies drift apart.

package postgres

import (
	"context"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

func (q queries) AppendLogChunks(ctx context.Context, executionID string, chunks []store.LogChunk) error {
	for _, c := range chunks {
		if err := q.q.InsertLogChunk(ctx, gen.InsertLogChunkParams{ExecutionID: executionID, Seq: c.Seq, Ts: timeCol(c.Time),
			Step: intCol(c.Step), Node: c.Node, Stream: c.Stream, Data: c.Data}); err != nil {
			return mapErr(err, "store output")
		}
	}
	return nil
}

func (q queries) ReadLogChunks(ctx context.Context, executionID string, after int64, limit int) ([]store.LogChunk, error) {
	rows, err := q.q.ReadLogChunks(ctx, gen.ReadLogChunksParams{ExecutionID: executionID, After: after, MaxRows: intCol(limit)})
	if err != nil {
		return nil, mapErr(err, "read output")
	}
	out := make([]store.LogChunk, 0, len(rows))
	for _, r := range rows {
		var c conv
		ch := store.LogChunk{Seq: r.Seq, Time: c.time(r.Ts), Step: int(r.Step), Node: r.Node, Stream: r.Stream, Data: r.Data}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, ch)
	}
	return out, nil
}

func (q queries) MaxLogSeq(ctx context.Context, executionID string) (int64, error) {
	n, err := q.q.MaxLogSeq(ctx, executionID)
	return n, mapErr(err, "read output")
}

func (q queries) GetLogState(ctx context.Context, executionID string) (store.LogState, error) {
	r, err := q.q.GetLogState(ctx, executionID)
	if err != nil {
		return store.LogState{}, mapErr(err, "output state")
	}
	return store.LogState{Finalized: r.Finalized, ObjectKey: r.ObjectKey, LastSeq: r.LastSeq}, nil
}

func (q queries) FinalizeLog(ctx context.Context, executionID, objectKey string, lastSeq int64) error {
	return mapErr(q.q.FinalizeLog(ctx, gen.FinalizeLogParams{ExecutionID: executionID, ObjectKey: objectKey, LastSeq: lastSeq}), "finalize output")
}

func (q queries) DeleteLogChunks(ctx context.Context, executionID string) error {
	return mapErr(q.q.DeleteLogChunks(ctx, executionID), "delete output")
}

func (q queries) DeleteLog(ctx context.Context, executionID string) error {
	if err := q.q.DeleteLogChunks(ctx, executionID); err != nil {
		return mapErr(err, "delete output")
	}
	return mapErr(q.q.DeleteLogState(ctx, executionID), "delete output")
}

func (q queries) ListUnfinalizedLogs(ctx context.Context, before, lostBefore time.Time, limit int) ([]string, error) {
	ids, err := q.q.ListUnfinalizedLogs(ctx, gen.ListUnfinalizedLogsParams{
		Before: nullTimeCol(&before), LostBefore: nullTimeCol(&lostBefore), MaxRows: intCol(limit),
	})
	return ids, mapErr(err, "list unfinalized output")
}
