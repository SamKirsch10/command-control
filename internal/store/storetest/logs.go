package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testLogs(t *testing.T, s store.Store) {
	ctx := context.Background()
	id := store.NewID()
	ts := time.Date(2026, 11, 30, 12, 0, 0, 123000000, time.UTC)
	chunks := []store.LogChunk{
		{Seq: 1, Time: ts, Step: 0, Node: "web-01", Stream: "stdout", Data: []byte("a\x00b\n")},
		{Seq: 2, Time: ts, Step: 1, Stream: "system", Data: []byte("done\n")},
	}
	if err := s.AppendLogChunks(ctx, id, chunks); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendLogChunks(ctx, id, chunks[1:]); err != nil { // already stored
		t.Fatal(err)
	}
	got, err := s.ReadLogChunks(ctx, id, 0, 10)
	if err != nil || len(got) != 2 || string(got[0].Data) != "a\x00b\n" || !got[0].Time.Equal(ts) || got[0].Node != "web-01" || got[1].Step != 1 {
		t.Fatalf("read = %+v, %v", got, err)
	}
	if got, _ := s.ReadLogChunks(ctx, id, 1, 10); len(got) != 1 || got[0].Seq != 2 {
		t.Fatalf("read after 1 = %+v", got)
	}
	if n, _ := s.MaxLogSeq(ctx, id); n != 2 {
		t.Fatalf("max seq = %d", n)
	}
	if n, _ := s.MaxLogSeq(ctx, "none"); n != 0 {
		t.Fatalf("max seq of nothing = %d", n)
	}
	if _, err := s.GetLogState(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("state before finalize: %v", err)
	}
	if err := s.FinalizeLog(ctx, id, "runs/"+id+".jsonl.gz", 2); err != nil {
		t.Fatal(err)
	}
	if st, err := s.GetLogState(ctx, id); err != nil || !st.Finalized || st.LastSeq != 2 || st.ObjectKey == "" {
		t.Fatalf("state = %+v, %v", st, err)
	}
	if err := s.DeleteLog(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ReadLogChunks(ctx, id, 0, 10); len(got) != 0 {
		t.Fatal("chunks survived delete")
	}
	if _, err := s.GetLogState(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("state after delete: %v", err)
	}
}
