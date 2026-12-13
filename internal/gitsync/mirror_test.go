package gitsync

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// source is a working repository to sync from.
type source struct {
	t    *testing.T
	dir  string
	repo *git.Repository
}

func newSource(t *testing.T) *source {
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	if err != nil {
		t.Fatal(err)
	}
	return &source{t: t, dir: dir, repo: repo}
}

func (s *source) write(name, content string, mode os.FileMode) {
	p := filepath.Join(s.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		s.t.Fatal(err)
	}
}

func (s *source) commit(msg string) string {
	wt, _ := s.repo.Worktree()
	if err := wt.AddGlob("."); err != nil {
		s.t.Fatal(err)
	}
	h, err := wt.Commit(msg, &git.CommitOptions{All: true, Author: &object.Signature{Name: "alice", Email: "a@example.com", When: time.Now()}})
	if err != nil {
		s.t.Fatal(err)
	}
	return h.String()
}

func TestMirror(t *testing.T) {
	ctx := context.Background()
	src := newSource(t)
	src.write(".command-control/jobs/deploy.yaml", "kind: Job\n", 0o644)
	src.write(".command-control/README.md", "not a resource\n", 0o644)
	src.write("playbooks/site.yml", "- hosts: all\n", 0o644)
	src.write("scripts/check.sh", "#!/bin/sh\necho ok\n", 0o755)
	if err := os.Symlink("/etc/passwd", filepath.Join(src.dir, "scripts/link")); err != nil {
		t.Fatal(err)
	}
	first := src.commit("first")

	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Fetch(ctx, "r1", src.dir, "main", Auth{})
	if err != nil {
		t.Fatal(err)
	}
	if c.SHA != first || c.Author != "alice" || c.Message != "first" {
		t.Fatalf("commit = %+v", c)
	}
	files, err := m.ResourceFiles("r1", c.SHA, ".command-control")
	if err != nil || len(files) != 1 || files[0].Path != ".command-control/jobs/deploy.yaml" || string(files[0].Data) != "kind: Job\n" {
		t.Fatalf("ResourceFiles = %+v, %v", files, err)
	}
	if files, err := m.ResourceFiles("r1", c.SHA, "nope"); err != nil || len(files) != 0 {
		t.Fatalf("missing resource dir: %+v, %v", files, err)
	}
	for p, want := range map[string][2]bool{"playbooks/site.yml": {true, false}, "playbooks": {true, true}, "nope.yml": {false, false}} {
		if ok, dir, err := m.Stat("r1", c.SHA, p); err != nil || ok != want[0] || dir != want[1] {
			t.Errorf("Stat(%s) = %v %v %v", p, ok, dir, err)
		}
	}

	snap, err := m.Snapshot("r1", c.SHA)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]int64{}
	f, _ := os.Open(snap)
	gz, _ := gzip.NewReader(f)
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[h.Name] = h.Mode
	}
	f.Close()
	var names []string
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != ".command-control/README.md,.command-control/jobs/deploy.yaml,playbooks/site.yml,scripts/check.sh" || entries["scripts/check.sh"] != 0o755 {
		t.Fatalf("snapshot entries = %v (symlinks are left out)", entries)
	}

	// A new commit is fetched; the old one stays available for pinned runs.
	src.write("playbooks/site.yml", "- hosts: web\n", 0o644)
	second := src.commit("second")
	if c, err = m.Fetch(ctx, "r1", src.dir, "main", Auth{}); err != nil || c.SHA != second {
		t.Fatalf("second fetch = %+v, %v", c, err)
	}
	if _, err := m.Snapshot("r1", first); err != nil {
		t.Fatalf("old commit: %v", err)
	}

	// Tags work as refs; unknown refs are an error.
	if _, err := src.repo.CreateTag("v1", plumbing.NewHash(first), nil); err != nil {
		t.Fatal(err)
	}
	if c, err = m.Fetch(ctx, "r1", src.dir, "v1", Auth{}); err != nil || c.SHA != first {
		t.Fatalf("tag fetch = %+v, %v", c, err)
	}
	if _, err := m.Fetch(ctx, "r1", src.dir, "nope", Auth{}); err == nil || !strings.Contains(err.Error(), `no branch or tag "nope"`) {
		t.Fatalf("unknown ref: %v", err)
	}
	if _, err := m.Fetch(ctx, "r2", "git@example.com:x/y.git", "main", Auth{}); err == nil || !strings.Contains(err.Error(), "SSH key") {
		t.Fatalf("ssh without key: %v", err)
	}
	if err := m.Remove("r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Snapshot("r1", first); err == nil {
		t.Fatal("snapshot of a removed mirror")
	}
}

func TestHasCommitPruneSnapshotsAndLockCleanup(t *testing.T) {
	ctx := context.Background()
	src := newSource(t)
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var shas []string
	for i := range 7 {
		src.write("file.txt", string(rune('a'+i)), 0o644)
		sha := src.commit("c")
		shas = append(shas, sha)
		if _, err := m.Fetch(ctx, "r1", src.dir, "main", Auth{}); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Snapshot("r1", sha); err != nil {
			t.Fatal(err)
		}
	}
	if !m.HasCommit("r1", shas[len(shas)-1]) || m.HasCommit("r1", strings.Repeat("0", 40)) || m.HasCommit("missing", shas[0]) {
		t.Fatal("HasCommit returned unexpected result")
	}
	snaps, err := filepath.Glob(filepath.Join(m.dir, "snapshots", "r1-*.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != keepRepoSnapshots {
		t.Fatalf("snapshots kept = %d, want %d (%v)", len(snaps), keepRepoSnapshots, snaps)
	}
	m.mu.Lock()
	locks := len(m.locks)
	m.mu.Unlock()
	if locks != 0 {
		t.Fatalf("mirror locks len = %d, want 0", locks)
	}
}
