package worker

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// repoCache holds unpacked repository snapshots, one directory per
// repository commit, shared by executions (GIT-3).
type repoLock struct {
	mu   sync.Mutex
	refs int
}

type repoCache struct {
	dir string

	mu    sync.Mutex
	locks map[string]*repoLock
	inUse map[string]int
}

// keepSnapshots is how many unpacked commits the cache keeps.
const keepSnapshots = 20

func (c *repoCache) lock(key string) func() {
	c.mu.Lock()
	if c.locks == nil {
		c.locks = map[string]*repoLock{}
	}
	l := c.locks[key]
	if l == nil {
		l = &repoLock{}
		c.locks[key] = l
	}
	l.refs++
	c.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		c.mu.Lock()
		l.refs--
		if l.refs == 0 && c.locks[key] == l {
			delete(c.locks, key)
		}
		c.mu.Unlock()
	}
}

func (c *repoCache) acquire(key string) func() {
	c.mu.Lock()
	if c.inUse == nil {
		c.inUse = map[string]int{}
	}
	c.inUse[key]++
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			if c.inUse[key] <= 1 {
				delete(c.inUse, key)
			} else {
				c.inUse[key]--
			}
			c.mu.Unlock()
		})
	}
}

// repoDir returns the directory holding a repository the execution pinned
// ("" is the repository the job is defined in), fetching it if needed.
// Callers must invoke the returned release function when done reading the
// directory so cache pruning does not delete it while in use.
func (x *execution) repoDir(ctx context.Context, name string) (string, func(), error) {
	pin, ok := x.plan.Repositories[name]
	if !ok {
		if name == "" {
			return "", nil, errors.New("the job isn't defined in a repository; name the repository")
		}
		return "", nil, fmt.Errorf("repository %s isn't pinned for this execution", name)
	}
	if x.snapshots == nil {
		return "", nil, errors.New("this worker can't fetch repositories")
	}
	c := &x.r.repos
	if c.dir == "" {
		return "", nil, errors.New("no repository cache directory")
	}
	key := pin.ID + "-" + pin.Commit
	defer c.lock(key)()
	dir, err := filepath.Abs(filepath.Join(c.dir, key))
	if err != nil {
		return "", nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, ".command-control-complete")); err == nil {
		now := time.Now()
		_ = os.Chtimes(dir, now, now) // most recently used
		return dir, c.acquire(key), nil
	}
	shortSHA := pin.Commit
	if len(shortSHA) > 10 {
		shortSHA = shortSHA[:10]
	}
	x.out.system(-1, "", "fetching repository %s at %s", nameOr(name, "of the job"), shortSHA)
	r, err := x.snapshots.Snapshot(ctx, x.plan.ExecutionID, pin.ID, pin.Commit)
	if err != nil {
		return "", nil, fmt.Errorf("fetching repository %s: %w", nameOr(name, "of the job"), err)
	}
	defer r.Close()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp(c.dir, ".unpack-*")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(r, tmp); err != nil {
		return "", nil, fmt.Errorf("unpacking repository %s: %w", nameOr(name, "of the job"), err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".command-control-complete"), nil, 0o600); err != nil {
		return "", nil, err
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return "", nil, err
	}
	release := c.acquire(key)
	c.prune(key)
	return dir, release, nil
}

func nameOr(name, fallback string) string {
	if name == "" {
		return fallback
	}
	return name
}

// maxSnapshotSize bounds an unpacked snapshot.
const maxSnapshotSize = 2 << 30

// unpack extracts a snapshot: regular files at clean relative paths only.
func unpack(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if h.Typeflag != tar.TypeReg || name == "." || strings.HasPrefix(name, "../") || name == ".." || path.IsAbs(name) {
			return fmt.Errorf("unexpected entry %q", h.Name)
		}
		total += h.Size
		if total > maxSnapshotSize {
			return errors.New("the repository is larger than 2 GiB")
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if h.Mode&0o111 != 0 {
			mode = 0o755
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, h.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}

// prune removes the least recently used snapshots beyond keepSnapshots.
// Snapshots in use are never pruned in practice: they were just used.
func (c *repoCache) prune(keep string) {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type snap struct {
		name string
		used time.Time
	}
	var snaps []snap
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == keep {
			continue
		}
		if fi, err := e.Info(); err == nil {
			snaps = append(snaps, snap{e.Name(), fi.ModTime()})
		}
	}
	if len(snaps) < keepSnapshots {
		return
	}
	slices.SortFunc(snaps, func(a, b snap) int { return b.used.Compare(a.used) })
	for _, s := range snaps[keepSnapshots-1:] {
		c.tryRemoveSnapshot(s.name)
	}
}

func (c *repoCache) tryRemoveSnapshot(name string) {
	c.mu.Lock()
	if c.inUse[name] > 0 || c.locks[name] != nil {
		c.mu.Unlock()
		return
	}
	if c.locks == nil {
		c.locks = map[string]*repoLock{}
	}
	l := &repoLock{refs: 1}
	l.mu.Lock()
	c.locks[name] = l
	c.mu.Unlock()

	_ = os.RemoveAll(filepath.Join(c.dir, name))

	l.mu.Unlock()
	c.mu.Lock()
	l.refs--
	if l.refs == 0 && c.locks[name] == l {
		delete(c.locks, name)
	}
	c.mu.Unlock()
}
