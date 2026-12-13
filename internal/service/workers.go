package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workergw"
)

// WorkerAdmin manages enrolled workers (implemented by workergw.Server).
type WorkerAdmin interface {
	CA() *pki.CA
	Revoke(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
}

// LiveWorkers reports worker connections (implemented by engine.Engine).
type LiveWorkers interface {
	Workers() []engine.LiveWorker
	Connected(name string) bool
	ClusterConnected(ctx context.Context, name string) bool
	QueueReason(ctx context.Context, ex store.Execution, spec jobs.Spec) string
}

// UseWorkers connects the service to the worker gateway and the engine's
// view of connected workers.
func (s *Service) UseWorkers(admin WorkerAdmin, live LiveWorkers) {
	s.workerAdmin, s.liveWorkers = admin, live
}

// WorkerView is a worker as the Workers page shows it.
type WorkerView struct {
	ID           string
	Name         string
	Labels       map[string]string // effective
	PinnedLabels map[string]string
	Capabilities []string
	Capacity     int
	Version      string
	// Embedded is the worker inside a standalone server.
	Embedded      bool
	Connected     bool
	Since         *time.Time // connected or disconnected since (this server's view)
	LastSeen      *time.Time
	Running       int
	CertExpiresAt *time.Time
	RevokedAt     *time.Time
}

// ListWorkers lists the embedded worker (if any) and enrolled workers (admin).
func (s *Service) ListWorkers(ctx context.Context) ([]WorkerView, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	var out []WorkerView
	live := map[string]engine.LiveWorker{}
	if s.liveWorkers != nil {
		for _, lw := range s.liveWorkers.Workers() {
			live[lw.Info.Name] = lw
			if lw.Info.Embedded {
				since := lw.Since
				out = append(out, WorkerView{
					Name: lw.Info.Name, Labels: lw.Info.Labels, Capabilities: lw.Info.Capabilities, Capacity: lw.Info.Capacity,
					Embedded: true, Connected: lw.Connected, Since: &since,
				})
			}
		}
	}
	ws, err := s.store.ListWorkers(ctx)
	if err != nil {
		return nil, err
	}
	for _, w := range ws {
		v := WorkerView{
			ID: w.ID, Name: w.Name, Labels: w.EffectiveLabels(), PinnedLabels: w.PinnedLabels, Capabilities: w.Capabilities,
			Capacity: w.Capacity, Version: w.Version, LastSeen: w.LastSeenAt, CertExpiresAt: w.CertExpiresAt, RevokedAt: w.RevokedAt,
		}
		if lw, ok := live[w.Name]; ok {
			since := lw.Since
			v.Connected, v.Since = lw.Connected, &since
		}
		out = append(out, v)
	}
	activeCounts, err := s.store.CountActiveExecutionsByWorker(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Running = activeCounts[out[i].Name]
	}
	return out, nil
}

func (s *Service) enrolledWorker(ctx context.Context, name string) (store.Worker, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Worker{}, err
	}
	if s.workerAdmin == nil {
		return store.Worker{}, conflict("workers_unavailable", "remote workers are not available on this server")
	}
	w, err := s.store.GetWorkerByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Worker{}, notFound("worker " + name)
	}
	return w, err
}

// RevokeWorker revokes an enrolled worker: it is disconnected and refused
// from now on, and what it was running is lost (admin).
func (s *Service) RevokeWorker(ctx context.Context, name string) error {
	w, err := s.enrolledWorker(ctx, name)
	if err != nil {
		return err
	}
	if w.RevokedAt != nil {
		return conflict("worker_revoked", "worker "+name+" is already revoked")
	}
	if err := s.workerAdmin.Revoke(ctx, w.ID); err != nil {
		return err
	}
	s.audit(ctx, "worker.revoke", "worker", name, nil, nil)
	return nil
}

// DeleteWorker revokes and removes a worker, so its name can be enrolled
// again (admin).
func (s *Service) DeleteWorker(ctx context.Context, name string) error {
	w, err := s.enrolledWorker(ctx, name)
	if err != nil {
		return err
	}
	if err := s.workerAdmin.Delete(ctx, w.ID); err != nil {
		return err
	}
	s.audit(ctx, "worker.delete", "worker", name, nil, nil)
	return nil
}

// JoinTokenInput describes a join token to create.
type JoinTokenInput struct {
	Description string
	MaxUses     int
	TTL         time.Duration
	Labels      map[string]string
}

// CreateJoinToken creates a join token and returns it once (admin).
func (s *Service) CreateJoinToken(ctx context.Context, in JoinTokenInput) (string, store.JoinToken, error) {
	p, err := requireAdmin(ctx)
	if err != nil {
		return "", store.JoinToken{}, err
	}
	if s.workerAdmin == nil {
		return "", store.JoinToken{}, conflict("workers_unavailable", "remote workers are not available on this server")
	}
	token, t, err := workergw.CreateJoinToken(ctx, s.store, s.workerAdmin.CA(), workergw.JoinTokenInput{
		Description: strings.TrimSpace(in.Description), MaxUses: in.MaxUses, TTL: in.TTL, Labels: in.Labels,
		CreatedBy: &p.User.ID, CreatedByName: p.User.Username,
	})
	if errors.Is(err, workergw.ErrInvalidJoinToken) {
		return "", store.JoinToken{}, invalid("token", "%s", strings.TrimPrefix(err.Error(), workergw.ErrInvalidJoinToken.Error()+": "))
	}
	if err == nil {
		s.audit(ctx, "join_token.create", "join_token", t.ID, nil, map[string]any{"max_uses": t.MaxUses, "labels": t.Labels, "expires_at": t.ExpiresAt})
	}
	return token, t, err
}

// ListJoinTokens lists join tokens, newest first (admin).
func (s *Service) ListJoinTokens(ctx context.Context) ([]store.JoinToken, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.store.ListJoinTokens(ctx)
}

// RevokeJoinToken stops a join token from enrolling more workers (admin).
func (s *Service) RevokeJoinToken(ctx context.Context, id string) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	ok, err := s.store.RevokeJoinToken(ctx, id, store.Now())
	if err != nil {
		return err
	}
	if !ok {
		return notFound("active join token " + id)
	}
	s.audit(ctx, "join_token.revoke", "join_token", id, nil, nil)
	return nil
}

// CAFingerprint is the worker CA's fingerprint, or "".
func (s *Service) CAFingerprint() string {
	if s.workerAdmin == nil {
		return ""
	}
	return s.workerAdmin.CA().Fingerprint()
}

// executionNotes explains a queued execution's wait and flags a running
// execution's disconnected worker.
func (s *Service) executionNotes(ctx context.Context, v *ExecutionView) {
	if s.liveWorkers == nil {
		return
	}
	switch v.Status {
	case store.ExecQueued:
		v.QueueReason = s.liveWorkers.QueueReason(ctx, v.Execution, v.Spec)
	case store.ExecDispatched, store.ExecRunning:
		v.WorkerDisconnected = v.Worker != "" && !s.liveWorkers.ClusterConnected(ctx, v.Worker)
	}
}
