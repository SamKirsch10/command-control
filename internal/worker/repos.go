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
type repoCache struct {
	dir string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// keepSnapshots is how many unpacked commits the cache keeps.
const keepSnapshots = 20

func (c *repoCache) lock(key string) func() {
	c.mu.Lock()
	if c.locks == nil {
		c.locks = map[string]*sync.Mutex{}
	}
	l := c.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		c.locks[key] = l
	}
	c.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// repoDir returns the directory holding a repository the execution pinned
// ("" is the repository the job is defined in), fetching it if needed.
func (x *execution) repoDir(ctx context.Context, name string) (string, error) {
	pin, ok := x.plan.Repositories[name]
	if !ok {
		if name == "" {
			return "", errors.New("the job isn't defined in a repository; name the repository")
		}
		return "", fmt.Errorf("repository %s isn't pinned for this execution", name)
	}
	if x.snapshots == nil {
		return "", errors.New("this worker can't fetch repositories")
	}
	c := &x.r.repos
	if c.dir == "" {
		return "", errors.New("no repository cache directory")
	}
	key := pin.ID + "-" + pin.Commit
	defer c.lock(key)()
	dir, err := filepath.Abs(filepath.Join(c.dir, key))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(dir, ".command-control-complete")); err == nil {
		now := time.Now()
		_ = os.Chtimes(dir, now, now) // most recently used
		return dir, nil
	}
	shortSHA := pin.Commit
	if len(shortSHA) > 10 {
		shortSHA = shortSHA[:10]
	}
	x.out.system(-1, "", "fetching repository %s at %s", nameOr(name, "of the job"), shortSHA)
	r, err := x.snapshots.Snapshot(ctx, x.plan.ExecutionID, pin.ID, pin.Commit)
	if err != nil {
		return "", fmt.Errorf("fetching repository %s: %w", nameOr(name, "of the job"), err)
	}
	defer r.Close()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(c.dir, ".unpack-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(r, tmp); err != nil {
		return "", fmt.Errorf("unpacking repository %s: %w", nameOr(name, "of the job"), err)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".command-control-complete"), nil, 0o600); err != nil {
		return "", err
	}
	_ = os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	c.prune(key)
	return dir, nil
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
		_ = os.RemoveAll(filepath.Join(c.dir, s.name))
	}
}
