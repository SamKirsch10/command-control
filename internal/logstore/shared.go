package logstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// Bucket is object storage for finished output (S3, GCS).
type Bucket interface {
	Put(ctx context.Context, key string, data []byte) error
	// Get returns ErrObjectNotFound for a missing object.
	Get(ctx context.Context, key string) ([]byte, error)
	// Delete succeeds for a missing object.
	Delete(ctx context.Context, key string) error
}

// ErrObjectNotFound is a Bucket's missing object.
var ErrObjectNotFound = errors.New("object not found")

// Shared stores output in the database, where every server can read it,
// so live output works whichever server a worker reports to (STO-L2). With
// a bucket, output moves to one gzipped JSON-lines object when it is
// finalized, and the rows are deleted (D-102). Without one it stays in the
// database (the db store).
type Shared struct {
	st     store.Store
	bucket Bucket
	prefix string
	cache  *objectCache
}

// NewShared creates a database-backed store; bucket may be nil.
func NewShared(st store.Store, bucket Bucket, prefix string) *Shared {
	return &Shared{st: st, bucket: bucket, prefix: objectPrefix(prefix), cache: newObjectCache(16)}
}

func toRow(c Chunk) store.LogChunk {
	return store.LogChunk{Seq: c.Seq, Time: c.Time, Step: c.Step, Node: c.Node, Stream: c.Stream, Data: []byte(c.Data)}
}

func fromRow(r store.LogChunk) Chunk {
	return Chunk{Seq: r.Seq, Time: r.Time, Step: r.Step, Node: r.Node, Stream: r.Stream, Data: string(r.Data)}
}

func (s *Shared) state(ctx context.Context, id string) (store.LogState, bool, error) {
	st, err := s.st.GetLogState(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.LogState{}, false, nil
	}
	return st, err == nil, err
}

func (s *Shared) Append(ctx context.Context, id string, chunks []Chunk) error {
	if !idRe.MatchString(id) {
		return fmt.Errorf("invalid execution id %q", id)
	}
	if _, done, err := s.state(ctx, id); err != nil {
		return err
	} else if done {
		return fmt.Errorf("output of %s: %w", id, ErrFinalized)
	}
	rows := make([]store.LogChunk, len(chunks))
	for i, c := range chunks {
		rows[i] = toRow(c)
	}
	return s.st.WithTx(ctx, func(q store.Queries) error { return q.AppendLogChunks(ctx, id, rows) })
}

func (s *Shared) Read(ctx context.Context, id string, after int64, limit int) ([]Chunk, bool, error) {
	st, done, err := s.state(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if done && st.ObjectKey != "" {
		all, err := s.object(ctx, id, st.ObjectKey)
		if err != nil {
			return nil, false, err
		}
		i := 0
		for i < len(all) && all[i].Seq <= after {
			i++
		}
		end := min(len(all), i+limit)
		return all[i:end], end < len(all), nil
	}
	rows, err := s.st.ReadLogChunks(ctx, id, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	out := make([]Chunk, len(rows))
	for i, r := range rows {
		out[i] = fromRow(r)
	}
	return out, more, nil
}

// object reads and decodes an uploaded output, through a small cache:
// readers page through it.
func (s *Shared) object(ctx context.Context, id, key string) ([]Chunk, error) {
	if c, ok := s.cache.get(id); ok {
		return c, nil
	}
	data, err := s.bucket.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("reading output of %s: %w", id, err)
	}
	chunks, err := decodeObject(data)
	if err != nil {
		return nil, fmt.Errorf("reading output of %s: %w", id, err)
	}
	s.cache.put(id, chunks)
	return chunks, nil
}

func (s *Shared) Finalize(ctx context.Context, id string) error {
	if _, done, err := s.state(ctx, id); err != nil || done {
		return err
	}
	if s.bucket == nil {
		last, err := s.st.MaxLogSeq(ctx, id)
		if err != nil {
			return err
		}
		return s.st.FinalizeLog(ctx, id, "", last)
	}
	// Upload, then swap the rows for the object. Output appended meanwhile
	// (a late report) makes it upload again.
	for range 3 {
		all, err := s.readAllRows(ctx, id)
		if err != nil {
			return err
		}
		if len(all) == 0 {
			return s.st.FinalizeLog(ctx, id, "", 0)
		}
		last := all[len(all)-1].Seq
		key := s.prefix + id + ".jsonl.gz"
		data, err := encodeObject(all)
		if err != nil {
			return err
		}
		if err := s.bucket.Put(ctx, key, data); err != nil {
			return fmt.Errorf("uploading output of %s: %w", id, err)
		}
		again := false
		err = s.st.WithTx(ctx, func(q store.Queries) error {
			cur, err := q.MaxLogSeq(ctx, id)
			if err != nil {
				return err
			}
			if cur != last {
				again = true
				return nil
			}
			if err := q.FinalizeLog(ctx, id, key, last); err != nil {
				return err
			}
			return q.DeleteLogChunks(ctx, id)
		})
		if err != nil || !again {
			return err
		}
	}
	return fmt.Errorf("output of %s kept changing while it was uploaded", id)
}

// FinalizeStale finalizes the output of executions that finished over a
// minute ago but whose finalize failed, such as an upload while the bucket
// was unreachable. It returns how many it finalized.
func (s *Shared) FinalizeStale(ctx context.Context) (int, error) {
	now := time.Now()
	ids, err := s.st.ListUnfinalizedLogs(ctx, now.Add(-time.Minute), now.Add(-time.Hour), 100)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if err := s.Finalize(ctx, id); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (s *Shared) readAllRows(ctx context.Context, id string) ([]Chunk, error) {
	var out []Chunk
	after := int64(0)
	for {
		rows, err := s.st.ReadLogChunks(ctx, id, after, 5000)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out = append(out, fromRow(r))
		}
		if len(rows) < 5000 {
			return out, nil
		}
		after = rows[len(rows)-1].Seq
	}
}

func (s *Shared) Delete(ctx context.Context, id string) error {
	st, done, err := s.state(ctx, id)
	if err != nil {
		return err
	}
	if done && st.ObjectKey != "" {
		if err := s.bucket.Delete(ctx, st.ObjectKey); err != nil {
			return fmt.Errorf("deleting output of %s: %w", id, err)
		}
	}
	s.cache.drop(id)
	return s.st.DeleteLog(ctx, id)
}

func (s *Shared) LastSeq(ctx context.Context, id string) (int64, error) {
	st, done, err := s.state(ctx, id)
	if err != nil {
		return 0, err
	}
	if done {
		return st.LastSeq, nil
	}
	return s.st.MaxLogSeq(ctx, id)
}

// encodeObject writes chunks as gzipped JSON lines, the filesystem store's
// finalized format.
func encodeObject(chunks []Chunk) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	for _, c := range chunks {
		if err := enc.Encode(c); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeObject(data []byte) ([]Chunk, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []Chunk
	dec := json.NewDecoder(zr)
	for {
		var c Chunk
		if err := dec.Decode(&c); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
}

// objectCache keeps a few decoded objects, least recently used out.
type objectCache struct {
	mu    sync.Mutex
	max   int
	order []string
	items map[string][]Chunk
}

func newObjectCache(max int) *objectCache {
	return &objectCache{max: max, items: map[string][]Chunk{}}
}

func (c *objectCache) get(id string) ([]Chunk, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[id]
	if ok {
		c.touch(id)
	}
	return v, ok
}

func (c *objectCache) put(id string, v []Chunk) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[id]; !ok && len(c.order) >= c.max {
		delete(c.items, c.order[0])
		c.order = c.order[1:]
	}
	c.items[id] = v
	c.touch(id)
}

func (c *objectCache) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, id)
	c.order = removeString(c.order, id)
}

func (c *objectCache) touch(id string) {
	c.order = append(removeString(c.order, id), id)
}

func removeString(s []string, v string) []string {
	out := s[:0]
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// objectPrefix normalizes a key prefix to "" or "a/b/".
func objectPrefix(p string) string {
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	return p + "/"
}
