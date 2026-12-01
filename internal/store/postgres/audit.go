// Code shared verbatim by the sqlite and postgres packages (only the package
// clause and gen import differ); dialect specifics live in cols.go.
// TestSharedAdaptersInSync (store/opener) fails if the copies drift apart.

package postgres

import (
	"context"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

func (q queries) CreateAuditEvent(ctx context.Context, e store.AuditEvent) error {
	if e.ID == "" {
		e.ID = store.NewID()
	}
	if e.At.IsZero() {
		e.At = store.Now()
	}
	return mapErr(q.q.CreateAuditEvent(ctx, gen.CreateAuditEventParams{
		ID: e.ID, At: timeCol(e.At), ActorID: e.ActorID, ActorName: e.ActorName, ActorType: e.ActorType, Action: e.Action,
		ResourceType: e.ResourceType, ResourceName: e.ResourceName, ProjectID: e.ProjectID, ProjectName: e.ProjectName,
		SourceIp: e.SourceIP, Details: jsonCol(e.Details, "{}"),
	}), "record audit event")
}

func (q queries) ListAuditEvents(ctx context.Context, f store.AuditFilter) ([]store.AuditEvent, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	rows, err := q.q.ListAuditEvents(ctx, gen.ListAuditEventsParams{Before: f.Before, Actor: f.Actor, Project: f.Project,
		ActionPrefix: f.Action, Resource: f.Resource, MaxRows: intCol(f.Limit)})
	if err != nil {
		return nil, mapErr(err, "list audit events")
	}
	out := make([]store.AuditEvent, 0, len(rows))
	for _, r := range rows {
		var c conv
		e := store.AuditEvent{ID: r.ID, At: c.time(r.At), ActorID: r.ActorID, ActorName: r.ActorName, ActorType: r.ActorType,
			Action: r.Action, ResourceType: r.ResourceType, ResourceName: r.ResourceName, ProjectID: r.ProjectID,
			ProjectName: r.ProjectName, SourceIP: r.SourceIp, Details: decodeCol[map[string]any](&c, r.Details, "details")}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, e)
	}
	return out, nil
}

func (q queries) DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := q.q.DeleteAuditEventsBefore(ctx, timeCol(cutoff))
	return n, mapErr(err, "delete audit events")
}
