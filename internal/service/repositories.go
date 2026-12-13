package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/names"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// GitOptions configures Git sync.
type GitOptions struct {
	// AllowLocalURLs accepts repository URLs that are paths on the server
	// (for tests and local experiments; off in production, where a project
	// admin could otherwise read any repository on the server's disk).
	AllowLocalURLs bool
}

// UseGit connects the service to the repository mirrors.
func (s *Service) UseGit(m *gitsync.Mirrors, opts GitOptions) {
	s.mirrors, s.gitOpts = m, opts
}

// RepositoryInput describes a repository to create.
type RepositoryInput struct {
	Name         string
	Description  string
	URL          string
	Ref          string        // default main
	Credential   string        // git credential name, or ""
	ResourceDir  string        // default .command-control
	SyncInterval time.Duration // default 5m; 0 keeps the default, negative turns interval syncs off
}

// RepositoryUpdate changes the non-nil fields of a repository.
type RepositoryUpdate struct {
	Description  *string
	URL          *string
	Ref          *string
	Credential   *string
	ResourceDir  *string
	SyncInterval *time.Duration
}

// RepositoryView is a repository with its credential's name.
type RepositoryView struct {
	store.Repository
	Credential string
}

// Repository defaults and limits.
const (
	DefaultSyncInterval = 5 * time.Minute
	MinSyncInterval     = time.Minute
	DefaultResourceDir  = ".command-control"
)

var (
	refRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	// scpURLRe matches git@host:path/repo.git.
	scpURLRe = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[^/].*$`)
)

func (s *Service) validateRepository(v *validator, url, ref, dir string, interval time.Duration) {
	switch {
	case strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "ssh://") || scpURLRe.MatchString(url):
	case s.gitOpts.AllowLocalURLs && url != "":
	default:
		v.add("url", "must be an https:// or ssh:// URL, or git@host:path")
	}
	v.check(len(url) <= 500, "url", "must be at most 500 characters")
	v.check(refRe.MatchString(ref) && !strings.Contains(ref, ".."), "ref", "must be a branch or tag name")
	v.check(dir == "" || (!strings.HasPrefix(dir, "/") && !strings.Contains(dir, "..")), "resource_dir", "must be a relative directory in the repository")
	v.check(interval <= 0 || interval >= MinSyncInterval, "sync_interval", "must be at least %s (or 0 for no interval syncs)", MinSyncInterval)
}

// ListRepositories lists a project's repositories (project:view).
func (s *Service) ListRepositories(ctx context.Context, project string) ([]RepositoryView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	repos, err := s.store.ListRepositories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := make([]RepositoryView, len(repos))
	for i, r := range repos {
		out[i] = repositoryView(r, names)
	}
	return out, nil
}

func repositoryView(r store.Repository, credNames map[string]string) RepositoryView {
	v := RepositoryView{Repository: r}
	if r.CredentialID != nil {
		v.Credential = credNames[*r.CredentialID]
	}
	return v
}

// GetRepository returns a repository (project:view).
func (s *Service) GetRepository(ctx context.Context, project, name string) (RepositoryView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return RepositoryView{}, err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return RepositoryView{}, err
	}
	names, err := s.credentialNames(ctx, p.ID)
	return repositoryView(r, names), err
}

func (s *Service) repositoryByName(ctx context.Context, projectID, name string) (store.Repository, error) {
	r, err := s.store.GetRepositoryByName(ctx, projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Repository{}, notFound("repository " + name)
	}
	return r, err
}

// CreateRepository adds a repository and returns it with its webhook secret,
// which is shown once (repository:manage). It doesn't sync it.
func (s *Service) CreateRepository(ctx context.Context, project string, in RepositoryInput) (RepositoryView, string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRepositoryManage)
	if err != nil {
		return RepositoryView{}, "", err
	}
	if s.mirrors == nil {
		return RepositoryView{}, "", conflict("git_unavailable", "Git sync is not available on this server")
	}
	name := strings.TrimSpace(in.Name)
	in.URL, in.Ref, in.ResourceDir = strings.TrimSpace(in.URL), strings.TrimSpace(in.Ref), strings.Trim(strings.TrimSpace(in.ResourceDir), "/")
	if in.Ref == "" {
		in.Ref = "main"
	}
	if in.ResourceDir == "" {
		in.ResourceDir = DefaultResourceDir
	}
	switch {
	case in.SyncInterval == 0:
		in.SyncInterval = DefaultSyncInterval
	case in.SyncInterval < 0:
		in.SyncInterval = 0
	}
	var v validator
	validResourceName(&v, "name", name)
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	s.validateRepository(&v, in.URL, in.Ref, in.ResourceDir, max(in.SyncInterval, 0))
	credID, err := s.gitCredentialRef(ctx, &v, p, in.Credential)
	if err != nil {
		return RepositoryView{}, "", err
	}
	if err := v.err(); err != nil {
		return RepositoryView{}, "", err
	}
	id := store.NewID()
	secret, sealed, err := s.newWebhookSecret(id)
	if err != nil {
		return RepositoryView{}, "", err
	}
	r, err := s.store.CreateRepository(ctx, store.NewRepository{
		ID: id, ProjectID: p.ID, Name: name, Description: strings.TrimSpace(in.Description), URL: in.URL, Ref: in.Ref,
		CredentialID: credID, ResourceDir: in.ResourceDir, SyncInterval: in.SyncInterval, WebhookSecret: sealed,
	})
	if errors.Is(err, store.ErrConflict) {
		return RepositoryView{}, "", conflict("repository_exists", "repository "+name+" already exists in project "+project)
	}
	if err != nil {
		return RepositoryView{}, "", err
	}
	s.audit(ctx, "repository.create", "repository", r.Name, &p, map[string]any{"url": r.URL, "ref": r.Ref})
	return RepositoryView{Repository: r, Credential: strings.TrimSpace(in.Credential)}, secret, nil
}

// gitCredentialRef resolves a git credential by name.
func (s *Service) gitCredentialRef(ctx context.Context, v *validator, p store.Project, name string) (*string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	c, err := s.store.GetCredentialByName(ctx, p.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		v.add("credential", "no credential named %s in project %s", name, p.Name)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v.check(c.Type == store.CredentialGit, "credential", "%s is a %s credential, not git", name, c.Type)
	return &c.ID, nil
}

func (s *Service) newWebhookSecret(repoID string) (secret, sealed string, err error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	secret = base64.RawURLEncoding.EncodeToString(b)
	sealed, err = s.keyring.Seal([]byte(secret), RepositoryWebhookAAD(repoID))
	return secret, sealed, err
}

// RepositoryWebhookAAD binds a sealed webhook secret to its repository.
func RepositoryWebhookAAD(id string) string { return secrets.RepositoryWebhookAAD(id) }

// UpdateRepository changes a repository's settings (repository:manage).
func (s *Service) UpdateRepository(ctx context.Context, project, name string, in RepositoryUpdate) (RepositoryView, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRepositoryManage)
	if err != nil {
		return RepositoryView{}, err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return RepositoryView{}, err
	}
	var v validator
	if in.Description != nil {
		r.Description = strings.TrimSpace(*in.Description)
		v.check(utf8.RuneCountInString(r.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	}
	if in.URL != nil {
		r.URL = strings.TrimSpace(*in.URL)
	}
	if in.Ref != nil {
		r.Ref = strings.TrimSpace(*in.Ref)
	}
	if in.ResourceDir != nil {
		r.ResourceDir = strings.Trim(strings.TrimSpace(*in.ResourceDir), "/")
		if r.ResourceDir == "" {
			r.ResourceDir = DefaultResourceDir
		}
	}
	if in.SyncInterval != nil {
		r.SyncInterval = max(*in.SyncInterval, 0)
	}
	s.validateRepository(&v, r.URL, r.Ref, r.ResourceDir, r.SyncInterval)
	if in.Credential != nil {
		if r.CredentialID, err = s.gitCredentialRef(ctx, &v, p, *in.Credential); err != nil {
			return RepositoryView{}, err
		}
	}
	if err := v.err(); err != nil {
		return RepositoryView{}, err
	}
	if r, err = s.store.UpdateRepository(ctx, r); err != nil {
		return RepositoryView{}, err
	}
	s.audit(ctx, "repository.update", "repository", r.Name, &p, map[string]any{"url": r.URL, "ref": r.Ref})
	names, err := s.credentialNames(ctx, p.ID)
	return repositoryView(r, names), err
}

// RotateWebhookSecret replaces a repository's webhook secret and returns
// the new one (repository:manage).
func (s *Service) RotateWebhookSecret(ctx context.Context, project, name string) (string, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRepositoryManage)
	if err != nil {
		return "", err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return "", err
	}
	secret, sealed, err := s.newWebhookSecret(r.ID)
	if err != nil {
		return "", err
	}
	r.WebhookSecret = sealed
	_, err = s.store.UpdateRepository(ctx, r)
	if err == nil {
		s.audit(ctx, "repository.webhook_secret_rotate", "repository", r.Name, &p, nil)
	}
	return secret, err
}

// DeleteRepository removes a repository and every job and inventory it
// defines (repository:manage). Executions are kept.
func (s *Service) DeleteRepository(ctx context.Context, project, name string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRepositoryManage)
	if err != nil {
		return err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return err
	}
	// Other resources may use it by name (playbooks, ansible-file inventories).
	if users, err := s.repositoryUsers(ctx, p.ID, r); err != nil {
		return err
	} else if len(users) > 0 {
		return conflict("repository_in_use", fmt.Sprintf("repository %s is used by %s", name, strings.Join(users, ", ")))
	}
	if err := s.store.DeleteRepository(ctx, r.ID); err != nil {
		return err
	}
	s.audit(ctx, "repository.delete", "repository", r.Name, &p, nil)
	if s.mirrors != nil {
		if err := s.mirrors.Remove(r.ID); err != nil {
			s.logger.Warn("removing a repository mirror", "repository", name, "error", err)
		}
	}
	return nil
}

// repositoryUsers names resources outside the repository that use it.
func (s *Service) repositoryUsers(ctx context.Context, projectID string, r store.Repository) ([]string, error) {
	var users []string
	js, err := s.store.ListJobs(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, j := range js {
		if j.Origin.RepositoryID != nil && *j.Origin.RepositoryID == r.ID {
			continue
		}
		jv, err := toJobView(j)
		if err != nil {
			continue
		}
		for _, name := range jv.Spec.Repositories() {
			if names.Equal(name, r.Name) {
				users = append(users, "job "+j.Name)
				break
			}
		}
	}
	invs, err := s.store.ListInventories(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, inv := range invs {
		if inv.Origin.RepositoryID != nil && *inv.Origin.RepositoryID == r.ID {
			continue
		}
		if src, err := parseSource(inv); err == nil && names.Equal(src.Repository, r.Name) {
			users = append(users, "inventory "+inv.Name)
		}
	}
	return users, nil
}

// ListRepositorySyncs lists a repository's recent syncs (project:view).
func (s *Service) ListRepositorySyncs(ctx context.Context, project, name string, limit int) ([]store.RepositorySync, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	r, err := s.repositoryByName(ctx, p.ID, name)
	if err != nil {
		return nil, err
	}
	return s.store.ListRepositorySyncs(ctx, r.ID, max(1, min(limit, 100)))
}

// gitAuth builds the credentials for fetching a repository. SSH host keys
// are trusted on first use and recorded with the project's other host keys
// (D-020); a changed key fails the sync.
func (s *Service) gitAuth(ctx context.Context, r store.Repository) (gitsync.Auth, error) {
	var a gitsync.Auth
	if r.CredentialID == nil {
		return a, nil
	}
	c, err := s.store.GetCredential(ctx, *r.CredentialID)
	if err != nil {
		return a, fmt.Errorf("git credential: %w", err)
	}
	sec, err := s.open(c)
	if err != nil {
		return a, err
	}
	a = gitsync.Auth{Username: c.Fields["username"], Token: sec["token"], PrivateKey: sec["private_key"], Passphrase: sec["passphrase"]}
	if a.PrivateKey != "" {
		a.HostKey = func(hostname string, _ net.Addr, key ssh.PublicKey) error {
			host, portStr, err := net.SplitHostPort(hostname)
			if err != nil {
				host, portStr = hostname, "22"
			}
			port, _ := strconv.Atoi(portStr)
			got := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
			known, err := s.store.GetHostKey(ctx, r.ProjectID, host, port)
			if errors.Is(err, store.ErrNotFound) {
				_, err = s.store.CreateHostKey(ctx, store.NewHostKey{ProjectID: r.ProjectID, Host: host, Port: port, PublicKey: got, Fingerprint: secrets.SSHFingerprint(got)})
				if err == nil {
					s.logger.Info("trusting a Git host key on first use", "host", hostname, "fingerprint", secrets.SSHFingerprint(got))
					return nil
				}
				if errors.Is(err, store.ErrConflict) {
					known, gerr := s.store.GetHostKey(ctx, r.ProjectID, host, port)
					if gerr != nil {
						return gerr
					}
					if known.PublicKey != got {
						return fmt.Errorf("the host key of %s changed (now %s); if that's expected, forget the old key under the project's trusted host keys", hostname, secrets.SSHFingerprint(got))
					}
					return nil
				}
				return err
			}
			if err != nil {
				return err
			}
			if known.PublicKey != got {
				return fmt.Errorf("the host key of %s changed (now %s); if that's expected, forget the old key under the project's trusted host keys", hostname, secrets.SSHFingerprint(got))
			}
			return nil
		}
	}
	return a, nil
}

// ensureMirrorCommit ensures this server's local mirror contains sha,
// fetching from the remote if another HA replica synced it (HA mirror catch-up).
func (s *Service) ensureMirrorCommit(ctx context.Context, r store.Repository, sha string) error {
	if s.mirrors == nil || sha == "" {
		return nil
	}
	if s.mirrors.HasCommit(r.ID, sha) {
		return nil
	}
	auth, err := s.gitAuth(ctx, r)
	if err != nil {
		return err
	}
	_, err = s.mirrors.Fetch(ctx, r.ID, r.URL, r.Ref, auth)
	return err
}

// SnapshotRepository returns the local tarball path for a repository commit,
// fetching into this server's mirror if another HA replica synced it.
func (s *Service) SnapshotRepository(ctx context.Context, repositoryID, commit string) (string, error) {
	if s.mirrors == nil {
		return "", errors.New("repository snapshots aren't available")
	}
	if !s.mirrors.HasCommit(repositoryID, commit) {
		r, err := s.store.GetRepository(ctx, repositoryID)
		if err != nil {
			return "", err
		}
		if err := s.ensureMirrorCommit(ctx, r, commit); err != nil {
			return "", err
		}
	}
	return s.mirrors.Snapshot(repositoryID, commit)
}

// pinRepositories resolves the repositories a spec uses to their last
// synced commits (GIT-3). "" is the repository the job is defined in.
func (s *Service) pinRepositories(ctx context.Context, projectID string, names []string, origin store.Origin) (map[string]store.PinnedRepository, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out := map[string]store.PinnedRepository{}
	for _, name := range names {
		var r store.Repository
		var err error
		switch {
		case name == "" && origin.FromGit():
			r, err = s.store.GetRepository(ctx, *origin.RepositoryID)
		case name == "":
			return nil, invalid("spec.steps", "a repository path needs a repository: this job isn't defined in one")
		default:
			r, err = s.repositoryByName(ctx, projectID, name)
		}
		if err != nil {
			return nil, err
		}
		if r.LastCommit == "" {
			return nil, conflict("repository_not_synced", "repository "+r.Name+" hasn't synced successfully yet")
		}
		pin := store.PinnedRepository{ID: r.ID, Commit: r.LastCommit}
		out[r.Name] = pin
		if name == "" {
			out[""] = pin
		}
	}
	return out, nil
}
