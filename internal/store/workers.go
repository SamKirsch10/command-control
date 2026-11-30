package store

import (
	"context"
	"time"
)

// Worker is an enrolled remote worker (sdd/execution.md#worker-enrollment-d-040).
type Worker struct {
	ID   string
	Name string
	// Labels, Capabilities, Capacity and Version are what the worker last
	// registered with. PinnedLabels come from its join token.
	Labels        map[string]string
	PinnedLabels  map[string]string
	Capabilities  []string
	Capacity      int
	Version       string
	CertSerial    string
	CertExpiresAt *time.Time
	JoinTokenID   *string
	CreatedAt     time.Time
	LastSeenAt    *time.Time
	RevokedAt     *time.Time
}

// EffectiveLabels are the worker's labels with pinned labels taking precedence.
func (w Worker) EffectiveLabels() map[string]string {
	out := make(map[string]string, len(w.Labels)+len(w.PinnedLabels))
	for k, v := range w.Labels {
		out[k] = v
	}
	for k, v := range w.PinnedLabels {
		out[k] = v
	}
	return out
}

// NewWorker holds the fields for enrolling a worker. The caller picks the
// ID because it goes into the worker's certificate.
type NewWorker struct {
	ID            string
	Name          string
	PinnedLabels  map[string]string
	CertSerial    string
	CertExpiresAt *time.Time
	JoinTokenID   *string
}

// WorkerRegistration is what a worker reports when it connects.
type WorkerRegistration struct {
	Labels       map[string]string
	Capabilities []string
	Capacity     int
	Version      string
}

// JoinToken enrolls workers (D-040). Only the secret's hash is stored.
type JoinToken struct {
	ID            string
	Description   string
	SecretHash    string
	Labels        map[string]string
	MaxUses       int // 0: unlimited
	Uses          int
	ExpiresAt     time.Time
	CreatedBy     *string
	CreatedByName string
	CreatedAt     time.Time
	RevokedAt     *time.Time
}

// Usable reports whether the token can still enroll a worker at now.
func (t JoinToken) Usable(now time.Time) bool {
	return t.RevokedAt == nil && now.Before(t.ExpiresAt) && (t.MaxUses == 0 || t.Uses < t.MaxUses)
}

// NewJoinToken holds the fields for creating a join token.
type NewJoinToken struct {
	ID            string
	Description   string
	SecretHash    string
	Labels        map[string]string
	MaxUses       int
	ExpiresAt     time.Time
	CreatedBy     *string
	CreatedByName string
}

// WorkerQueries manages workers and join tokens.
type WorkerQueries interface {
	// CreateWorker fails with ErrConflict if the name is taken.
	CreateWorker(ctx context.Context, w NewWorker) (Worker, error)
	GetWorker(ctx context.Context, id string) (Worker, error)
	GetWorkerByName(ctx context.Context, name string) (Worker, error)
	ListWorkers(ctx context.Context) ([]Worker, error)
	RegisterWorker(ctx context.Context, id string, r WorkerRegistration, at time.Time) error
	TouchWorker(ctx context.Context, id string, at time.Time) error
	// UpdateWorkerCertificate records a renewed certificate; it fails with
	// ErrNotFound for revoked workers.
	UpdateWorkerCertificate(ctx context.Context, id, serial string, expires time.Time) error
	RevokeWorker(ctx context.Context, id string, at time.Time) (bool, error)
	DeleteWorker(ctx context.Context, id string) error

	CreateJoinToken(ctx context.Context, t NewJoinToken) (JoinToken, error)
	GetJoinToken(ctx context.Context, id string) (JoinToken, error)
	ListJoinTokens(ctx context.Context) ([]JoinToken, error)
	// UseJoinToken counts one use; false means it is expired, revoked or used up.
	UseJoinToken(ctx context.Context, id string, now time.Time) (bool, error)
	RevokeJoinToken(ctx context.Context, id string, at time.Time) (bool, error)
}
