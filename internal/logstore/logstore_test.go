package logstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func chunks(from, to int64) []Chunk {
	var out []Chunk
	for i := from; i <= to; i++ {
		out = append(out, Chunk{Seq: i, Time: time.Now(), Step: 0, Node: "web-01", Stream: Stdout, Data: fmt.Sprintf("line %d\n", i)})
	}
	return out
}

func TestFSAppendReadFinalize(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := "01ABCDEF"
	if got, _, err := s.Read(ctx, id, 0, 10); err != nil || len(got) != 0 {
		t.Fatalf("read before output = %v, %v", got, err)
	}
	if err := s.Append(ctx, id, chunks(1, 5)); err != nil {
		t.Fatal(err)
	}
	// Redelivered and overlapping chunks are de-duplicated.
	if err := s.Append(ctx, id, chunks(4, 8)); err != nil {
		t.Fatal(err)
	}
	got, more, err := s.Read(ctx, id, 0, 100)
	if err != nil || len(got) != 8 || more || got[7].Seq != 8 {
		t.Fatalf("Read = %d chunks, more=%v, %v", len(got), more, err)
	}
	page, more, _ := s.Read(ctx, id, 2, 3)
	if len(page) != 3 || page[0].Seq != 3 || !more {
		t.Fatalf("paged read = %+v more=%v", page, more)
	}

	// A fresh store (server restart) continues the sequence from the file.
	s.Close()
	s2, _ := NewFS(dir)
	if err := s2.Append(ctx, id, chunks(7, 9)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s2.Read(ctx, id, 0, 100); len(got) != 9 {
		t.Fatalf("after restart: %d chunks", len(got))
	}

	if err := s2.Finalize(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, id+".jsonl.gz")); err != nil {
		t.Fatal("not compressed")
	}
	if got, _, err := s2.Read(ctx, id, 8, 100); err != nil || len(got) != 1 || got[0].Data != "line 9\n" {
		t.Fatalf("read finalized = %+v, %v", got, err)
	}
	if err := s2.Append(ctx, id, chunks(10, 10)); err == nil {
		t.Fatal("append after finalize succeeded")
	}
	if err := s2.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s2.Read(ctx, id, 0, 10); len(got) != 0 {
		t.Fatal("output survived Delete")
	}
	if err := s2.Append(ctx, "../etc/passwd", chunks(1, 1)); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestHub(t *testing.T) {
	h := NewHub()
	a, unsubA := h.Subscribe("e1")
	b, unsubB := h.Subscribe("e1")
	other, unsubOther := h.Subscribe("e2")
	defer unsubOther()

	h.Publish("e1", Event{Status: "running"})
	if ev := <-a; ev.Status != "running" {
		t.Fatalf("a got %+v", ev)
	}
	if ev := <-b; ev.Status != "running" {
		t.Fatalf("b got %+v", ev)
	}
	select {
	case ev := <-other:
		t.Fatalf("other execution got %+v", ev)
	default:
	}

	// A lagging subscriber is dropped instead of blocking publishers.
	for i := 0; i < 300; i++ {
		h.Publish("e1", Event{Chunks: chunks(1, 1)})
	}
	n := 0
	for range a {
		n++
	}
	if n != 256 {
		t.Fatalf("lagging subscriber got %d events before being dropped", n)
	}
	unsubA() // safe after the hub closed it
	unsubB()
	unsubB()
}

func TestFSFinalizeConcurrentAppendAndFinalize(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := NewFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	id := "01RACE01"
	if err := s.Append(ctx, id, chunks(1, 50)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var finErrs sync.Mutex
	var errs []error
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Finalize(ctx, id); err != nil {
				finErrs.Lock()
				errs = append(errs, err)
				finErrs.Unlock()
			}
		}()
	}
	for g := range 4 {
		wg.Add(1)
		go func(base int64) {
			defer wg.Done()
			for i := range 20 {
				err := s.Append(ctx, id, chunks(base+int64(i), base+int64(i)))
				if err != nil && !errors.Is(err, ErrFinalized) {
					finErrs.Lock()
					errs = append(errs, err)
					finErrs.Unlock()
				}
			}
		}(100 + int64(g*100))
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if err := s.Append(ctx, id, chunks(9999, 9999)); !errors.Is(err, ErrFinalized) {
		t.Fatalf("expected ErrFinalized after Finalize, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
	got, _, err := s.Read(ctx, id, 0, 1000)
	if err != nil || len(got) < 50 {
		t.Fatalf("Read = %d chunks, %v", len(got), err)
	}
}
