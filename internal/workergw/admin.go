package workergw

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/store"
)

// Revoke revokes a worker (D-040): its certificate is refused from now on
// (checked on every call), its session closes, and what it was running is
// lost.
func (s *Server) Revoke(ctx context.Context, id string) error {
	w, err := s.store.GetWorker(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.store.RevokeWorker(ctx, id, store.Now()); err != nil {
		return err
	}
	s.Disconnect(id)
	s.eng.SignalWorkerRevoked(id)
	active, err := s.store.ListActiveExecutionsForWorker(ctx, w.Name)
	if err != nil {
		return err
	}
	for _, ex := range active {
		if ex.Status == store.ExecDispatched {
			s.eng.RequeueDispatched(ctx, ex, fmt.Sprintf("queued again: worker %s was revoked before starting it", w.Name))
			continue
		}
		s.eng.MarkLost(ctx, ex, fmt.Sprintf("lost: worker %s was revoked", w.Name))
	}
	s.logger.Warn("worker revoked", "name", w.Name, "id", id)
	return nil
}

// Delete revokes a worker and removes it, so its name can be enrolled again.
func (s *Server) Delete(ctx context.Context, id string) error {
	if err := s.Revoke(ctx, id); err != nil {
		return err
	}
	return s.store.DeleteWorker(ctx, id)
}

// JoinTokenInput describes a new join token.
type JoinTokenInput struct {
	Description string
	// MaxUses is how many workers may enroll with it; 0 means unlimited
	// (for autoscaling groups).
	MaxUses int
	TTL     time.Duration
	// Labels are pinned on every worker that enrolls with it.
	Labels        map[string]string
	CreatedBy     *string
	CreatedByName string
}

// Join token limits.
const (
	DefaultJoinTokenTTL = time.Hour
	MaxJoinTokenTTL     = 30 * 24 * time.Hour
)

// ErrInvalidJoinToken wraps validation problems with a JoinTokenInput.
var ErrInvalidJoinToken = errors.New("invalid join token")

// CreateJoinToken creates a join token and returns it; it is shown once.
func CreateJoinToken(ctx context.Context, st store.WorkerQueries, ca *pki.CA, in JoinTokenInput) (string, store.JoinToken, error) {
	if in.TTL == 0 {
		in.TTL = DefaultJoinTokenTTL
	}
	switch {
	case in.TTL < time.Minute || in.TTL > MaxJoinTokenTTL:
		return "", store.JoinToken{}, fmt.Errorf("%w: the lifetime must be between 1m and %s", ErrInvalidJoinToken, MaxJoinTokenTTL)
	case in.MaxUses < 0:
		return "", store.JoinToken{}, fmt.Errorf("%w: uses must not be negative", ErrInvalidJoinToken)
	case len(in.Description) > 200:
		return "", store.JoinToken{}, fmt.Errorf("%w: the description is longer than 200 characters", ErrInvalidJoinToken)
	}
	for k, v := range in.Labels {
		if k == jobs.WorkerNameLabel {
			return "", store.JoinToken{}, fmt.Errorf("%w: the label %q is reserved: every worker has %s=<its name>", ErrInvalidJoinToken, k, k)
		}
		if err := jobs.ValidLabel(k, v); err != nil {
			return "", store.JoinToken{}, fmt.Errorf("%w: %v", ErrInvalidJoinToken, err)
		}
	}
	g, err := pki.GenerateJoinToken(ca.Fingerprint())
	if err != nil {
		return "", store.JoinToken{}, err
	}
	t, err := st.CreateJoinToken(ctx, store.NewJoinToken{
		ID: g.ID, Description: in.Description, SecretHash: g.SecretHash, Labels: in.Labels, MaxUses: in.MaxUses,
		ExpiresAt: store.Now().Add(in.TTL), CreatedBy: in.CreatedBy, CreatedByName: in.CreatedByName,
	})
	return g.Token, t, err
}
