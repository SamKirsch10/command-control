package store

import (
	"context"
	"time"
)

// Repository is a Git repository synced into a project (sdd/git-sync.md).
type Repository struct {
	ID           string
	ProjectID    string
	Name         string
	Description  string
	URL          string
	Ref          string
	CredentialID *string
	ResourceDir  string
	SyncInterval time.Duration
	// WebhookSecret is sealed with the master key ("" if unset).
	WebhookSecret  string
	LastCommit     string
	LastSyncAt     *time.Time
	LastSyncStatus string
	LastSyncError  string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// NewRepository holds the fields for creating a repository. The caller picks
// the ID because the sealed webhook secret is bound to it.
type NewRepository struct {
	ID            string
	ProjectID     string
	Name          string
	Description   string
	URL           string
	Ref           string
	CredentialID  *string
	ResourceDir   string
	SyncInterval  time.Duration
	WebhookSecret string
}

// Repository sync statuses.
const (
	SyncSucceeded = "succeeded"
	SyncFailed    = "failed"
)

// RepositorySync is one sync attempt (GIT-7).
type RepositorySync struct {
	ID             string
	RepositoryID   string
	Trigger        string
	Status         string
	Commit         string
	PreviousCommit string
	Author         string
	Message        string
	Summary        SyncSummary
	Error          string
	StartedAt      time.Time
	FinishedAt     time.Time
}

// SyncSummary lists what a sync changed, as "Kind/name".
type SyncSummary struct {
	Created []string `json:"created,omitempty"`
	Updated []string `json:"updated,omitempty"`
	Deleted []string `json:"deleted,omitempty"`
	// Adopted are local resources the repository took over (D-112).
	Adopted []string `json:"adopted,omitempty"`
}

// RepositoryQueries manages repositories and their sync history.
type RepositoryQueries interface {
	CreateRepository(ctx context.Context, r NewRepository) (Repository, error)
	GetRepository(ctx context.Context, id string) (Repository, error)
	GetRepositoryByName(ctx context.Context, projectID, name string) (Repository, error)
	ListRepositories(ctx context.Context, projectID string) ([]Repository, error)
	ListAllRepositories(ctx context.Context) ([]Repository, error)
	// UpdateRepository saves the settings (not the sync state).
	UpdateRepository(ctx context.Context, r Repository) (Repository, error)
	DeleteRepository(ctx context.Context, id string) error
	// RecordRepositorySync stores a sync and updates the repository's last
	// sync state (its last commit only when the sync succeeded).
	RecordRepositorySync(ctx context.Context, s RepositorySync) error
	ListRepositorySyncs(ctx context.Context, repositoryID string, limit int) ([]RepositorySync, error)
}
