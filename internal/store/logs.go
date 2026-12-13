package store

import (
	"context"
	"time"
)

// LogChunk is a stored piece of execution output (D-073), for the db, s3
// and gcs log stores.
type LogChunk struct {
	Seq    int64
	Time   time.Time
	Step   int
	Node   string
	Stream string
	Data   []byte
}

// LogState is the state of an execution's stored output.
type LogState struct {
	Finalized bool
	// ObjectKey names the object the output was uploaded to ("" while it
	// is in rows).
	ObjectKey string
	LastSeq   int64
}

// LogQueries store execution output in the database.
type LogQueries interface {
	// AppendLogChunks stores chunks, ignoring ones already stored.
	AppendLogChunks(ctx context.Context, executionID string, chunks []LogChunk) error
	ReadLogChunks(ctx context.Context, executionID string, after int64, limit int) ([]LogChunk, error)
	MaxLogSeq(ctx context.Context, executionID string) (int64, error)
	// GetLogState returns ErrNotFound until the output is finalized.
	GetLogState(ctx context.Context, executionID string) (LogState, error)
	FinalizeLog(ctx context.Context, executionID, objectKey string, lastSeq int64) error
	DeleteLogChunks(ctx context.Context, executionID string) error
	// DeleteLog deletes an execution's chunks and state.
	DeleteLog(ctx context.Context, executionID string) error
	// ListUnfinalizedLogs lists executions that finished before a time (or lost
	// executions that finished before lostBefore) whose output was never
	// finalized (a failed upload).
	ListUnfinalizedLogs(ctx context.Context, before, lostBefore time.Time, limit int) ([]string, error)
}
