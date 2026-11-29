package service

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// Service is the application's business logic.
type Service struct {
	store  store.Store
	logger *slog.Logger
}

// New creates a Service.
func New(st store.Store, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: st, logger: logger}
}

var (
	usernameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	projectNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

const (
	maxDisplayName = 128
	maxDescription = 1000
	maxTokenName   = 64
)

// principal returns the authenticated caller or an unauthenticated error.
func principal(ctx context.Context) (*auth.Principal, error) {
	p, err := auth.FromContext(ctx)
	if p != nil {
		return p, nil
	}
	msg := "authentication required"
	if err != nil {
		msg = err.Error()
	}
	return nil, &Error{Kind: KindUnauthenticated, Code: "unauthenticated", Message: msg}
}

func requireAdmin(ctx context.Context) (*auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.User.IsAdmin {
		return nil, errForbidden
	}
	return p, nil
}

// authorizeProject loads a project by name and checks perm. Callers who
// can't view the project get "not found", so project names don't leak.
func (s *Service) authorizeProject(ctx context.Context, name string, perm auth.Permission) (store.Project, *auth.Principal, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.Project{}, nil, err
	}
	proj, err := s.store.GetProjectByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Project{}, nil, notFound("project " + name)
	}
	if err != nil {
		return store.Project{}, nil, err
	}
	if p.User.IsAdmin {
		return proj, p, nil
	}
	role, err := s.store.GetUserProjectRole(ctx, p.User.ID, proj.ID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Project{}, nil, notFound("project " + name)
	}
	if err != nil {
		return store.Project{}, nil, err
	}
	if !auth.RoleAllows(role, perm) {
		return store.Project{}, nil, errForbidden
	}
	return proj, p, nil
}

func validDisplayName(v *validator, field, name string) {
	v.check(utf8.RuneCountInString(name) <= maxDisplayName, field, "must be at most %d characters", maxDisplayName)
}

// nextCursor returns the cursor for the next page, or "" if this was the last.
func nextCursor(lastID string, n, limit int) string {
	if n < store.NormalizeLimit(limit) {
		return ""
	}
	return lastID
}
