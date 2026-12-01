package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// actor is who an audit event names.
type actor struct{ id, name, typ string }

// actorOf is the request's user, or command-control itself.
func actorOf(ctx context.Context) actor {
	p, _ := auth.FromContext(ctx)
	if p == nil {
		return actor{name: "command-control", typ: store.ActorSystem}
	}
	typ := store.ActorUser
	if p.Method == "token" {
		typ = store.ActorToken
	}
	return actor{id: p.User.ID, name: p.User.Username, typ: typ}
}

// audit records an action of the request's caller (SEC-AU1). p may be nil
// for actions outside projects. Details must never hold secret values.
// Recording is best effort: a failure is logged, and the action stands.
func (s *Service) audit(ctx context.Context, action, resType, resName string, p *store.Project, details map[string]any) {
	s.auditAs(ctx, actorOf(ctx), action, resType, resName, p, details)
}

func (s *Service) auditAs(ctx context.Context, a actor, action, resType, resName string, p *store.Project, details map[string]any) {
	e := store.AuditEvent{ActorID: a.id, ActorName: a.name, ActorType: a.typ, Action: action, ResourceType: resType,
		ResourceName: resName, SourceIP: auth.RequestIP(ctx), Details: details}
	if p != nil {
		e.ProjectID, e.ProjectName = p.ID, p.Name
	}
	if err := s.store.CreateAuditEvent(context.WithoutCancel(ctx), e); err != nil {
		s.logger.Error("recording audit event", "action", action, "error", err)
	}
}

// AuditLogin records a sign-in; the UI calls it, since signing in happens
// before there is a principal.
func (s *Service) AuditLogin(ctx context.Context, u store.User, method string) {
	s.auditAs(ctx, actor{id: u.ID, name: u.Username, typ: store.ActorUser}, "user.login", "user", u.Username, nil,
		map[string]any{"method": method})
}

// AuditFilter selects audit events (see store.AuditFilter).
type AuditFilter = store.AuditFilter

// ListAuditEvents reads the audit log, newest first (admin). It returns
// the cursor for the next page, or "".
func (s *Service) ListAuditEvents(ctx context.Context, f AuditFilter) ([]store.AuditEvent, string, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, "", err
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	events, err := s.store.ListAuditEvents(ctx, f)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(events) == f.Limit {
		next = events[len(events)-1].ID
	}
	return events, next, nil
}

// PruneAudit deletes audit events older than the retention period (0
// keeps them forever). It runs without a user.
func (s *Service) PruneAudit(ctx context.Context, keep time.Duration) (int64, error) {
	if keep <= 0 {
		return 0, nil
	}
	n, err := s.store.DeleteAuditEventsBefore(ctx, time.Now().Add(-keep))
	if err != nil && !errors.Is(err, context.Canceled) {
		return 0, err
	}
	return n, nil
}

// auditRetentionSetting holds how many days audit events are kept.
const auditRetentionSetting = "audit.retention_days"

// DefaultAuditRetentionDays is how long events are kept unless changed.
const DefaultAuditRetentionDays = 365

// AuditRetentionDays is how many days audit events are kept (0: forever).
// It needs no user; the retention loop reads it.
func (s *Service) AuditRetentionDays(ctx context.Context) (int, error) {
	set, err := s.store.GetSetting(ctx, auditRetentionSetting)
	if errors.Is(err, store.ErrNotFound) {
		return DefaultAuditRetentionDays, nil
	}
	if err != nil {
		return 0, err
	}
	days, err := strconv.Atoi(set.Value)
	if err != nil {
		return DefaultAuditRetentionDays, nil
	}
	return days, nil
}

// GetAuditRetention returns the audit retention (admin).
func (s *Service) GetAuditRetention(ctx context.Context) (int, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return 0, err
	}
	return s.AuditRetentionDays(ctx)
}

// SetAuditRetention changes how many days audit events are kept (admin).
func (s *Service) SetAuditRetention(ctx context.Context, days int) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	if days < 0 || days > 36500 {
		return invalid("retention_days", "must be between 0 (keep forever) and 36500")
	}
	before, err := s.AuditRetentionDays(ctx)
	if err != nil {
		return err
	}
	if _, err := s.store.PutSetting(ctx, auditRetentionSetting, strconv.Itoa(days)); err != nil {
		return err
	}
	s.audit(ctx, "settings.audit.update", "settings", "audit log", nil, map[string]any{"retention_days": days, "was": before})
	return nil
}

// PruneAuditLog applies the retention setting. It runs without a user.
func (s *Service) PruneAuditLog(ctx context.Context) (int64, error) {
	days, err := s.AuditRetentionDays(ctx)
	if err != nil {
		return 0, err
	}
	return s.PruneAudit(ctx, time.Duration(days)*24*time.Hour)
}
