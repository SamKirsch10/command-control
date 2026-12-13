package logstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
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

	finMu    sync.Mutex
	finLocks map[string]*finLock

	loadMu   sync.Mutex
	inflight map[string]*inflightLoad
}

type finLock struct {
	mu   sync.RWMutex
	refs int
}

type inflightLoad struct {
	done   chan struct{}
	chunks []Chunk
	err    error
}

const defaultObjectCacheBytes = 64 << 20

// NewShared creates a database-backed store; bucket may be nil.
func NewShared(st store.Store, bucket Bucket, prefix string) *Shared {
	return &Shared{
		st:       st,
		bucket:   bucket,
		prefix:   objectPrefix(prefix),
		cache:    newObjectCache(defaultObjectCacheBytes),
		finLocks: map[string]*finLock{},
		inflight: map[string]*inflightLoad{},
	}
}

func (s *Shared) lockFinalize(id string, write bool) func() {
	s.finMu.Lock()
	fl := s.finLocks[id]
	if fl == nil {
		fl = &finLock{}
		s.finLocks[id] = fl
	}
	fl.refs++
	s.finMu.Unlock()
	if write {
		fl.mu.Lock()
	} else {
		fl.mu.RLock()
	}
	return func() {
		if write {
			fl.mu.Unlock()
		} else {
			fl.mu.RUnlock()
		}
		s.finMu.Lock()
		fl.refs--
		if fl.refs == 0 && s.finLocks[id] == fl {
			delete(s.finLocks, id)
		}
		s.finMu.Unlock()
	}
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
	defer s.lockFinalize(id, false)()
	rows := make([]store.LogChunk, len(chunks))
	for i, c := range chunks {
		rows[i] = toRow(c)
	}
	return s.st.WithTx(ctx, func(q store.Queries) error {
		if _, err := q.GetLogState(ctx, id); err == nil {
			return fmt.Errorf("output of %s: %w", id, ErrFinalized)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := q.AppendLogChunks(ctx, id, rows); err != nil {
			return err
		}
		// Re-check inside the tx to catch a Finalize that committed concurrently.
		if _, err := q.GetLogState(ctx, id); err == nil {
			return fmt.Errorf("output of %s: %w", id, ErrFinalized)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil
	})
}

func (s *Shared) Read(ctx context.Context, id string, after int64, limit int) ([]Chunk, bool, error) {
	if limit <= 0 {
		return nil, false, nil
	}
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
		return slices.Clone(all[i:end]), end < len(all), nil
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

// object reads and decodes an uploaded output, through a small cache and
// singleflight deduplication: readers page through it.
func (s *Shared) object(ctx context.Context, id, key string) ([]Chunk, error) {
	if c, ok := s.cache.get(id); ok {
		return c, nil
	}
	s.loadMu.Lock()
	if cur := s.inflight[id]; cur != nil {
		s.loadMu.Unlock()
		select {
		case <-cur.done:
			return cur.chunks, cur.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	cur := &inflightLoad{done: make(chan struct{})}
	s.inflight[id] = cur
	s.loadMu.Unlock()

	defer func() {
		s.loadMu.Lock()
		if s.inflight[id] == cur {
			delete(s.inflight, id)
		}
		s.loadMu.Unlock()
		close(cur.done)
	}()

	data, err := s.bucket.Get(ctx, key)
	if err != nil {
		cur.err = fmt.Errorf("reading output of %s: %w", id, err)
		return nil, cur.err
	}
	chunks, err := decodeObject(data)
	if err != nil {
		cur.err = fmt.Errorf("reading output of %s: %w", id, err)
		return nil, cur.err
	}
	s.cache.put(id, chunks)
	cur.chunks = chunks
	return chunks, nil
}

func (s *Shared) Finalize(ctx context.Context, id string) error {
	defer s.lockFinalize(id, true)()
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
		data, last, count, err := s.streamEncodeRows(ctx, id)
		if err != nil {
			return err
		}
		if count == 0 {
			return s.st.FinalizeLog(ctx, id, "", 0)
		}
		key := s.prefix + id + ".jsonl.gz"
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
// was unreachable. It returns how many it finalized and any errors encountered.
func (s *Shared) FinalizeStale(ctx context.Context) (int, error) {
	now := time.Now()
	ids, err := s.st.ListUnfinalizedLogs(ctx, now.Add(-time.Minute), now.Add(-time.Hour), 100)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		if err := s.Finalize(ctx, id); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

func (s *Shared) streamEncodeRows(ctx context.Context, id string) (data []byte, lastSeq int64, count int, err error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	after := int64(0)
	for {
		rows, err := s.st.ReadLogChunks(ctx, id, after, 5000)
		if err != nil {
			return nil, 0, 0, err
		}
		for _, r := range rows {
			if err := enc.Encode(fromRow(r)); err != nil {
				return nil, 0, 0, err
			}
			lastSeq = r.Seq
			count++
		}
		if len(rows) < 5000 {
			break
		}
		after = rows[len(rows)-1].Seq
	}
	if err := zw.Close(); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), lastSeq, count, nil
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

type cachedObject struct {
	chunks []Chunk
	bytes  int
}

// objectCache keeps decoded objects bounded by total byte size, least recently used out.
type objectCache struct {
	mu       sync.Mutex
	maxBytes int
	curBytes int
	order    []string
	items    map[string]cachedObject
}

func newObjectCache(maxBytes int) *objectCache {
	return &objectCache{maxBytes: maxBytes, items: map[string]cachedObject{}}
}

func chunkSliceBytes(chunks []Chunk) int {
	n := len(chunks) * 96
	for _, c := range chunks {
		n += len(c.Data) + len(c.Node) + len(c.Stream)
	}
	return max(n, 1)
}

func (c *objectCache) get(id string) ([]Chunk, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[id]
	if ok {
		c.touch(id)
	}
	return v.chunks, ok
}

func (c *objectCache) put(id string, v []Chunk) {
	size := chunkSliceBytes(v)
	if c.maxBytes > 0 && size > c.maxBytes/4 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, ok := c.items[id]; ok {
		c.curBytes -= prev.bytes
		delete(c.items, id)
		c.order = removeString(c.order, id)
	}
	for c.curBytes+size > c.maxBytes && len(c.order) > 0 {
		oldest := c.order[0]
		c.curBytes -= c.items[oldest].bytes
		delete(c.items, oldest)
		c.order = c.order[1:]
	}
	c.items[id] = cachedObject{chunks: v, bytes: size}
	c.curBytes += size
	c.touch(id)
}

func (c *objectCache) drop(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, ok := c.items[id]; ok {
		c.curBytes -= prev.bytes
		delete(c.items, id)
	}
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
