// Package gitsync keeps local mirrors of Git repositories (sdd/git-sync.md)
// with go-git: it fetches a repository's branch or tag, reads files at a
// commit, and packs a commit's tree into snapshots for workers (GIT-3).
package gitsync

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

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	"golang.org/x/crypto/ssh"
)

// Auth authenticates to a Git host: HTTPS with a token, or SSH with a key.
type Auth struct {
	Username   string
	Token      string
	PrivateKey string
	Passphrase string
	// HostKey checks an SSH host's key (required for SSH).
	HostKey ssh.HostKeyCallback
}

func (a Auth) method(url string) (transport.AuthMethod, error) {
	switch {
	case a.PrivateKey != "":
		user := "git"
		if ep, err := transport.NewEndpoint(url); err == nil && ep.User != "" {
			user = ep.User
		}
		keys, err := gitssh.NewPublicKeys(user, []byte(a.PrivateKey), a.Passphrase)
		if err != nil {
			return nil, fmt.Errorf("git credential: %w", err)
		}
		if a.HostKey == nil {
			return nil, errors.New("no host key check for SSH")
		}
		keys.HostKeyCallback = a.HostKey
		return keys, nil
	case a.Token != "":
		user := a.Username
		if user == "" {
			user = "git" // most hosts accept any user name with a token
		}
		return &githttp.BasicAuth{Username: user, Password: a.Token}, nil
	}
	if strings.HasPrefix(url, "ssh://") || (!strings.Contains(url, "://") && strings.Contains(url, "@")) {
		return nil, errors.New("SSH repository URLs need a git credential with an SSH key")
	}
	return nil, nil
}

// Commit describes a fetched commit.
type Commit struct {
	SHA     string
	Author  string
	Message string
	When    time.Time
}

type mirrorLock struct {
	mu   sync.Mutex
	refs int
}

// Mirrors manages bare mirrors under a directory, one per repository ID.
type Mirrors struct {
	dir string

	mu    sync.Mutex
	locks map[string]*mirrorLock
}

// New creates Mirrors stored under dir.
func New(dir string) (*Mirrors, error) {
	if err := os.MkdirAll(filepath.Join(dir, "snapshots"), 0o700); err != nil {
		return nil, err
	}
	return &Mirrors{dir: dir, locks: map[string]*mirrorLock{}}, nil
}

func (m *Mirrors) lock(id string) func() {
	m.mu.Lock()
	l := m.locks[id]
	if l == nil {
		l = &mirrorLock{}
		m.locks[id] = l
	}
	l.refs++
	m.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		m.mu.Lock()
		l.refs--
		if l.refs == 0 && m.locks[id] == l {
			delete(m.locks, id)
		}
		m.mu.Unlock()
	}
}

// HasCommit reports whether this server's local mirror already has commit sha.
func (m *Mirrors) HasCommit(id, sha string) bool {
	if sha == "" {
		return false
	}
	defer m.lock(id)()
	repo, err := git.PlainOpen(m.path(id))
	if err != nil {
		return false
	}
	_, err = commitOf(repo, plumbing.NewHash(sha))
	return err == nil
}

func (m *Mirrors) path(id string) string { return filepath.Join(m.dir, id+".git") }

// trackedRef is where a mirror keeps the configured ref.
const trackedRef = plumbing.ReferenceName("refs/command-control/tracked")

// Fetch updates the mirror from url and returns the commit ref (a branch or
// tag name) points to.
func (m *Mirrors) Fetch(ctx context.Context, id, url, ref string, auth Auth) (Commit, error) {
	defer m.lock(id)()
	am, err := auth.method(url)
	if err != nil {
		return Commit{}, err
	}
	repo, err := git.PlainOpen(m.path(id))
	if errors.Is(err, git.ErrRepositoryNotExists) {
		repo, err = git.PlainInit(m.path(id), true)
	}
	if err != nil {
		return Commit{}, fmt.Errorf("opening the mirror: %w", err)
	}
	// The URL may have changed since the last fetch.
	_ = repo.DeleteRemote("origin")
	remote, err := repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{url}})
	if err != nil {
		return Commit{}, err
	}
	refs, err := remote.ListContext(ctx, &git.ListOptions{Auth: am})
	if err != nil {
		return Commit{}, fmt.Errorf("listing %s: %w", url, err)
	}
	var source plumbing.ReferenceName
	for _, r := range refs {
		if r.Name() == plumbing.NewBranchReferenceName(ref) || (source == "" && r.Name() == plumbing.NewTagReferenceName(ref)) {
			source = r.Name()
		}
	}
	if source == "" {
		return Commit{}, fmt.Errorf("the repository has no branch or tag %q", ref)
	}
	err = remote.FetchContext(ctx, &git.FetchOptions{
		Auth: am, Force: true, Tags: git.NoTags,
		RefSpecs: []config.RefSpec{config.RefSpec("+" + source.String() + ":" + trackedRef.String())},
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return Commit{}, fmt.Errorf("fetching %s: %w", ref, err)
	}
	r, err := repo.Reference(trackedRef, true)
	if err != nil {
		return Commit{}, err
	}
	c, err := commitOf(repo, r.Hash())
	if err != nil {
		return Commit{}, err
	}
	return Commit{SHA: c.Hash.String(), Author: c.Author.Name, Message: strings.TrimSpace(c.Message), When: c.Author.When}, nil
}

// commitOf peels an annotated tag to its commit.
func commitOf(repo *git.Repository, h plumbing.Hash) (*object.Commit, error) {
	if tag, err := repo.TagObject(h); err == nil {
		return tag.Commit()
	}
	return repo.CommitObject(h)
}

func (m *Mirrors) tree(id, sha string) (*object.Tree, error) {
	repo, err := git.PlainOpen(m.path(id))
	if err != nil {
		return nil, fmt.Errorf("the repository isn't synced: %w", err)
	}
	c, err := repo.CommitObject(plumbing.NewHash(sha))
	if err != nil {
		return nil, fmt.Errorf("commit %s: %w", sha, err)
	}
	return c.Tree()
}

// File is a file read from a commit.
type File struct {
	Path string
	Data []byte
}

// maxResourceFile bounds resource files (YAML) read for a sync.
const maxResourceFile = 1 << 20

// ResourceFiles returns the *.yaml and *.yml files under dir at a commit
// (GIT-4), sorted by path.
func (m *Mirrors) ResourceFiles(id, sha, dir string) ([]File, error) {
	defer m.lock(id)()
	t, err := m.tree(id, sha)
	if err != nil {
		return nil, err
	}
	dir = strings.Trim(path.Clean("/"+dir), "/")
	if dir != "" {
		if t, err = t.Tree(dir); errors.Is(err, object.ErrDirectoryNotFound) {
			return nil, nil // no resources
		} else if err != nil {
			return nil, err
		}
	}
	var out []File
	err = t.Files().ForEach(func(f *object.File) error {
		ext := path.Ext(f.Name)
		if (ext != ".yaml" && ext != ".yml") || f.Mode == filemode.Symlink {
			return nil
		}
		p := path.Join(dir, f.Name)
		if f.Size > maxResourceFile {
			return fmt.Errorf("%s is larger than %d bytes", p, maxResourceFile)
		}
		data, err := f.Contents()
		if err != nil {
			return err
		}
		out = append(out, File{Path: p, Data: []byte(data)})
		return nil
	})
	return out, err
}

// Stat reports whether a path exists at a commit, and whether it is a directory.
func (m *Mirrors) Stat(id, sha, p string) (exists, isDir bool, err error) {
	defer m.lock(id)()
	t, err := m.tree(id, sha)
	if err != nil {
		return false, false, err
	}
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" {
		return true, true, nil
	}
	if _, err := t.Tree(p); err == nil {
		return true, true, nil
	}
	if _, err := t.File(p); err == nil {
		return true, false, nil
	}
	return false, false, nil
}

const keepRepoSnapshots = 5

// Snapshot returns the path of a gzipped tar of a commit's tree, creating it
// once. Symlinks and submodules are left out: a snapshot holds regular files
// only, so extracting it can't reach outside its directory.
func (m *Mirrors) Snapshot(id, sha string) (string, error) {
	defer m.lock(id)()
	out := filepath.Join(m.dir, "snapshots", id+"-"+sha+".tar.gz")
	if _, err := os.Stat(out); err == nil {
		now := time.Now()
		_ = os.Chtimes(out, now, now)
		return out, nil
	}
	t, err := m.tree(id, sha)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), "snapshot-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	gz := gzip.NewWriter(tmp)
	tw := tar.NewWriter(gz)
	err = t.Files().ForEach(func(f *object.File) error {
		var mode int64 = 0o644
		switch f.Mode {
		case filemode.Executable:
			mode = 0o755
		case filemode.Regular, filemode.Deprecated:
		default:
			return nil // symlinks, submodules
		}
		if err := tw.WriteHeader(&tar.Header{Name: f.Name, Mode: mode, Size: f.Size, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		r, err := f.Reader()
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = io.Copy(tw, r)
		return err
	})
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = tmp.Close()
	}
	if err != nil {
		tmp.Close()
		return "", fmt.Errorf("packing %s: %w", sha, err)
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return "", err
	}
	m.pruneSnapshots(id, filepath.Base(out))
	return out, nil
}

func (m *Mirrors) pruneSnapshots(id, keepBase string) {
	matches, _ := filepath.Glob(filepath.Join(m.dir, "snapshots", id+"-*.tar.gz"))
	if len(matches) <= keepRepoSnapshots {
		return
	}
	type snapFile struct {
		path string
		mod  time.Time
	}
	files := make([]snapFile, 0, len(matches))
	for _, p := range matches {
		if filepath.Base(p) == keepBase {
			continue
		}
		if fi, err := os.Stat(p); err == nil {
			files = append(files, snapFile{p, fi.ModTime()})
		}
	}
	if len(files) <= keepRepoSnapshots-1 {
		return
	}
	slices.SortFunc(files, func(a, b snapFile) int { return b.mod.Compare(a.mod) })
	for _, f := range files[keepRepoSnapshots-1:] {
		_ = os.Remove(f.path)
	}
}

// Remove deletes a repository's mirror and snapshots.
func (m *Mirrors) Remove(id string) error {
	defer m.lock(id)()
	snaps, _ := filepath.Glob(filepath.Join(m.dir, "snapshots", id+"-*"))
	for _, s := range snaps {
		_ = os.Remove(s)
	}
	return os.RemoveAll(m.path(id))
}
