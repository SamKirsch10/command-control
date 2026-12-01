package store

import (
	"context"
	"time"
)

// Audit actor types.
const (
	ActorUser    = "user"    // signed in with a session
	ActorToken   = "token"   // a user's API token
	ActorSystem  = "system"  // command-control itself
	ActorWorker  = "worker"  // a remote worker
	ActorTrigger = "trigger" // a schedule, webhook or chain rule
)

// AuditEvent is one entry of the audit log (SEC-AU1). Names are copies, so
// events stay readable after what they name is deleted.
type AuditEvent struct {
	ID           string
	At           time.Time
	ActorID      string
	ActorName    string
	ActorType    string
	Action       string // such as "job.update"
	ResourceType string
	ResourceName string
	ProjectID    string
	ProjectName  string
	SourceIP     string
	// Details never hold secret values.
	Details map[string]any
}

// AuditFilter selects audit events; empty fields match everything. Action
// matches the action or its prefix ("job" matches "job.update").
type AuditFilter struct {
	Actor, Project, Action, Resource string
	Before                           string // event ID, for paging
	Limit                            int
}

// AuditQueries appends to and reads the audit log. There is no update.
type AuditQueries interface {
	CreateAuditEvent(ctx context.Context, e AuditEvent) error
	ListAuditEvents(ctx context.Context, f AuditFilter) ([]AuditEvent, error)
	// DeleteAuditEventsBefore deletes events older than cutoff (retention).
	DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time) (int64, error)
}
