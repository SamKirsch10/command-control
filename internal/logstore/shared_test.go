package logstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

func newTestStore(t *testing.T) store.Store {
	t.Helper()
	st, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

// memBucket is an in-memory Bucket.
type memBucket struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (b *memBucket) Put(_ context.Context, key string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[key] = append([]byte(nil), data...)
	return nil
}

func (b *memBucket) Get(_ context.Context, key string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d, ok := b.objects[key]
	if !ok {
		return nil, ErrObjectNotFound
	}
	return d, nil
}

func (b *memBucket) Delete(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.objects, key)
	return nil
}

func seqChunks(from, to int64) []Chunk {
	var out []Chunk
	for i := from; i <= to; i++ {
		out = append(out, Chunk{Seq: i, Time: time.Unix(1700000000+i, 0).UTC(), Step: 0, Node: "web-01", Stream: Stdout, Data: fmt.Sprintf("line %d\x00\n", i)})
	}
	return out
}

// exerciseStore runs the behaviour every Store must have.
func exerciseStore(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	id := "01HTESTEXECUTION0000000001"
	if err := s.Append(ctx, id, seqChunks(1, 3)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, id, seqChunks(2, 5)); err != nil { // overlaps are ignored
		t.Fatal(err)
	}
	got, more, err := s.Read(ctx, id, 0, 3)
	if err != nil || len(got) != 3 || !more || got[0].Seq != 1 || got[2].Data != "line 3\x00\n" {
		t.Fatalf("read = %+v more=%v %v", got, more, err)
	}
	if got, more, _ := s.Read(ctx, id, 3, 10); len(got) != 2 || more {
		t.Fatalf("read after 3 = %+v more=%v", got, more)
	}
	if last, _ := s.LastSeq(ctx, id); last != 5 {
		t.Fatalf("last = %d", last)
	}
	if err := s.Finalize(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.Finalize(ctx, id); err != nil {
		t.Fatalf("second finalize: %v", err)
	}
	if err := s.Append(ctx, id, seqChunks(6, 6)); !errors.Is(err, ErrFinalized) {
		t.Fatalf("append after finalize: %v", err)
	}
	all, more, err := s.Read(ctx, id, 0, 100)
	if err != nil || len(all) != 5 || more || !all[4].Time.Equal(time.Unix(1700000005, 0)) || all[4].Node != "web-01" {
		t.Fatalf("read finalized = %+v %v", all, err)
	}
	if got, more, _ := s.Read(ctx, id, 2, 2); len(got) != 2 || got[0].Seq != 3 || !more {
		t.Fatalf("paging finalized = %+v %v", got, more)
	}
	if last, _ := s.LastSeq(ctx, id); last != 5 {
		t.Fatalf("last after finalize = %d", last)
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Read(ctx, id, 0, 10); len(got) != 0 {
		t.Fatalf("read after delete = %+v", got)
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestStores(t *testing.T) {
	fs, err := NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("filesystem", func(t *testing.T) { exerciseStore(t, fs) })
	t.Run("db", func(t *testing.T) { exerciseStore(t, NewShared(newTestStore(t), nil, "")) })
	t.Run("bucket", func(t *testing.T) {
		st, b := newTestStore(t), &memBucket{objects: map[string][]byte{}}
		s := NewShared(st, b, "/runs/")
		id := "01HTESTEXECUTION0000000002"
		_ = s.Append(context.Background(), id, seqChunks(1, 2))
		if err := s.Finalize(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if _, ok := b.objects["runs/"+id+".jsonl.gz"]; !ok {
			t.Fatalf("objects = %v", b.objects)
		}
		if rows, _ := st.ReadLogChunks(context.Background(), id, 0, 10); len(rows) != 0 {
			t.Fatalf("rows left after upload: %d", len(rows))
		}
		exerciseStore(t, s)
		if len(b.objects) != 1 {
			t.Fatalf("deleting didn't remove the object: %v", b.objects)
		}
	})
}

// fakeGCS serves the slice of the GCS JSON API the client uses.
func fakeGCS(t *testing.T) (*httptest.Server, map[string][]byte) {
	objects := map[string][]byte{}
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodPost && path == "/upload/storage/v1/b/logs/o" && r.URL.Query().Get("uploadType") == "media":
			data, _ := io.ReadAll(r.Body)
			objects[r.URL.Query().Get("name")] = data
			fmt.Fprint(w, `{}`)
		case r.Method == http.MethodGet && path == "/storage/v1/b/logs":
			fmt.Fprint(w, `{"name":"logs"}`)
		case strings.HasPrefix(path, "/storage/v1/b/logs/o/"):
			name, _ := urlUnescape(strings.TrimPrefix(path, "/storage/v1/b/logs/o/"))
			data, ok := objects[name]
			switch {
			case !ok:
				http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
			case r.Method == http.MethodDelete:
				delete(objects, name)
				w.WriteHeader(http.StatusNoContent)
			case r.URL.Query().Get("alt") == "media":
				w.Write(data)
			}
		default:
			http.Error(w, "unexpected "+r.Method+" "+path, http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, objects
}

func TestGCS(t *testing.T) {
	srv, objects := fakeGCS(t)
	b := newGCS(srv.URL, "logs", srv.Client())
	ctx := context.Background()
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := newGCS(srv.URL, "nope", srv.Client()).Check(ctx); err == nil {
		t.Fatal("a missing bucket checked out")
	}
	s := NewShared(newTestStore(t), b, "runs")
	exerciseStore(t, s)
	id := "01HTESTEXECUTION0000000003"
	_ = s.Append(ctx, id, seqChunks(1, 1))
	if err := s.Finalize(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := objects["runs/"+id+".jsonl.gz"]; !ok {
		t.Fatalf("objects = %v", objects)
	}
	if _, err := b.Get(ctx, "missing"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("missing object: %v", err)
	}
}

// TestS3 runs against a real S3-compatible service when
// COMMAND_CONTROL_TEST_S3 is "<endpoint> <access key> <secret key> <bucket>"
// (make test-s3 starts SeaweedFS for it).
func TestS3(t *testing.T) {
	env := strings.Fields(os.Getenv("COMMAND_CONTROL_TEST_S3"))
	if len(env) != 4 {
		t.Skip("set COMMAND_CONTROL_TEST_S3 to test against S3 (make test-s3)")
	}
	b, err := NewS3(S3Config{Endpoint: env[0], AccessKeyID: env[1], SecretAccessKey: env[2], Bucket: env[3], PathStyle: true, Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := b.Check(ctx); err != nil {
		t.Fatal(err)
	}
	exerciseStore(t, NewShared(newTestStore(t), b, "test-"+fmt.Sprint(time.Now().UnixNano())))
	if _, err := b.Get(ctx, "definitely/missing"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("missing object: %v", err)
	}
}

func urlUnescape(s string) (string, error) { return url.PathUnescape(s) }

// flakyBucket fails uploads while down is set.
type flakyBucket struct {
	memBucket
	down bool
}

func (b *flakyBucket) Put(ctx context.Context, key string, data []byte) error {
	if b.down {
		return errors.New("bucket unreachable")
	}
	return b.memBucket.Put(ctx, key, data)
}

func TestFinalizeStale(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	p, err := st.CreateProject(ctx, store.NewProject{Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	ex, err := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "ad-hoc",
		Spec: []byte(`{}`), Trigger: "adhoc"})
	if err != nil {
		t.Fatal(err)
	}
	b := &flakyBucket{memBucket: memBucket{objects: map[string][]byte{}}, down: true}
	s := NewShared(st, b, "")
	if err := s.Append(ctx, ex.ID, seqChunks(1, 3)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", time.Now().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.Finalize(ctx, ex.ID); err == nil {
		t.Fatal("finalize succeeded with the bucket down")
	}
	if got, _, err := s.Read(ctx, ex.ID, 0, 10); err != nil || len(got) != 3 {
		t.Fatalf("output while the upload is pending = %d chunks, %v", len(got), err)
	}
	if n, err := s.FinalizeStale(ctx); n != 0 || err == nil {
		t.Fatalf("finalize stale with the bucket down = %d, %v", n, err)
	}
	b.down = false
	if n, err := s.FinalizeStale(ctx); n != 1 || err != nil {
		t.Fatalf("finalize stale = %d, %v", n, err)
	}
	if n, _ := s.FinalizeStale(ctx); n != 0 {
		t.Fatalf("finalized again: %d", n)
	}
	if len(b.objects) != 1 {
		t.Fatalf("objects = %d", len(b.objects))
	}
	if got, _, _ := s.Read(ctx, ex.ID, 0, 10); len(got) != 3 {
		t.Fatalf("output after upload = %d chunks", len(got))
	}
}

func TestFinalizeStaleLostDelay(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	p, err := st.CreateProject(ctx, store.NewProject{Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	recentLost, err := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "ad-hoc",
		Spec: []byte(`{}`), Trigger: "adhoc"})
	if err != nil {
		t.Fatal(err)
	}
	oldLost, err := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "ad-hoc",
		Spec: []byte(`{}`), Trigger: "adhoc"})
	if err != nil {
		t.Fatal(err)
	}
	b := &memBucket{objects: map[string][]byte{}}
	s := NewShared(st, b, "")
	if err := s.Append(ctx, recentLost.ID, seqChunks(1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, oldLost.ID, seqChunks(1, 2)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := st.FinishExecution(ctx, recentLost.ID, store.ExecLost, "lost", now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishExecution(ctx, oldLost.ID, store.ExecLost, "lost", now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, err := s.FinalizeStale(ctx)
	if err != nil || n != 1 {
		t.Fatalf("FinalizeStale = %d, %v; want 1, nil", n, err)
	}
	if _, err := st.GetLogState(ctx, oldLost.ID); err != nil {
		t.Fatalf("old lost log state missing: %v", err)
	}
	if _, err := st.GetLogState(ctx, recentLost.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("recent lost log state = %v, want ErrNotFound", err)
	}
}

type countingBucket struct {
	memBucket
	failKey string
	gets    atomic.Int32
}

func (b *countingBucket) Put(ctx context.Context, key string, data []byte) error {
	if key == b.failKey {
		return errors.New("put failed")
	}
	return b.memBucket.Put(ctx, key, data)
}

func (b *countingBucket) Get(ctx context.Context, key string) ([]byte, error) {
	b.gets.Add(1)
	time.Sleep(25 * time.Millisecond)
	return b.memBucket.Get(ctx, key)
}

func TestSharedHardening(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	p, err := st.CreateProject(ctx, store.NewProject{Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	bad, _ := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "bad", Spec: []byte(`{}`), Trigger: "adhoc"})
	good, _ := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindAdhoc, JobName: "good", Spec: []byte(`{}`), Trigger: "adhoc"})

	b := &countingBucket{memBucket: memBucket{objects: map[string][]byte{}}, failKey: bad.ID + ".jsonl.gz"}
	s := NewShared(st, b, "")

	// Non-positive limit returns empty without panicking.
	for _, lim := range []int{0, -5} {
		got, more, err := s.Read(ctx, good.ID, 0, lim)
		if err != nil || len(got) != 0 || more {
			t.Fatalf("Read(limit=%d) = %+v, %v, %v", lim, got, more, err)
		}
	}

	_ = s.Append(ctx, bad.ID, seqChunks(1, 2))
	_ = s.Append(ctx, good.ID, seqChunks(1, 3))
	old := time.Now().Add(-5 * time.Minute)
	_, _ = st.FinishExecution(ctx, bad.ID, store.ExecSucceeded, "", old)
	_, _ = st.FinishExecution(ctx, good.ID, store.ExecSucceeded, "", old)

	// Ensure bad sorts before good or regardless of order, good still finalizes when bad fails.
	n, err := s.FinalizeStale(ctx)
	if err == nil || n != 1 {
		t.Fatalf("FinalizeStale = %d, %v; want 1 finalized with error", n, err)
	}
	if _, err := st.GetLogState(ctx, good.ID); err != nil {
		t.Fatalf("good execution not finalized: %v", err)
	}

	// Singleflight: concurrent cache misses for the same object coalesce to 1 bucket.Get.
	b.gets.Store(0)
	s.cache.drop(good.ID)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, _, err := s.Read(ctx, good.ID, 0, 10)
			if err != nil || len(got) != 3 {
				t.Errorf("concurrent read = %d, %v", len(got), err)
			}
		})
	}
	wg.Wait()
	if b.gets.Load() != 1 {
		t.Fatalf("bucket gets under concurrency = %d, want 1", b.gets.Load())
	}

	// Byte-bounded objectCache evicts oldest objects beyond maxBytes and skips oversized items.
	c := newObjectCache(2048)
	c.put("small-1", []Chunk{{Seq: 1, Data: strings.Repeat("a", 300)}})
	c.put("small-2", []Chunk{{Seq: 1, Data: strings.Repeat("b", 300)}})
	c.put("small-3", []Chunk{{Seq: 1, Data: strings.Repeat("c", 300)}})
	c.put("small-4", []Chunk{{Seq: 1, Data: strings.Repeat("d", 300)}})
	c.put("small-5", []Chunk{{Seq: 1, Data: strings.Repeat("e", 300)}})
	c.put("huge", []Chunk{{Seq: 1, Data: strings.Repeat("z", 1024)}})
	if _, ok := c.get("huge"); ok {
		t.Fatal("oversized item should not be cached")
	}
	if c.curBytes > 2048 {
		t.Fatalf("objectCache curBytes = %d > max 2048", c.curBytes)
	}
}
