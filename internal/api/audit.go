package api

import (
	"context"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/service"
)

func (h *handlers) ListAuditEvents(ctx context.Context, req apigen.ListAuditEventsRequestObject) (apigen.ListAuditEventsResponseObject, error) {
	q := req.Params
	events, next, err := h.svc.ListAuditEvents(ctx, service.AuditFilter{Actor: deref(q.Actor), Action: deref(q.Action),
		Project: deref(q.Project), Resource: deref(q.Resource), Before: deref(q.Cursor), Limit: deref(q.Limit)})
	if err != nil {
		return nil, err
	}
	items := make([]apigen.AuditEvent, len(events))
	for i, e := range events {
		details := e.Details
		if details == nil {
			details = map[string]any{}
		}
		items[i] = apigen.AuditEvent{Id: e.ID, At: e.At, Actor: e.ActorName, ActorType: apigen.AuditEventActorType(e.ActorType),
			Action: e.Action, ResourceType: e.ResourceType, Resource: e.ResourceName, Project: e.ProjectName, SourceIp: e.SourceIP,
			Details: details}
	}
	return apigen.ListAuditEvents200JSONResponse{Items: items, NextCursor: optional(next)}, nil
}

func (h *handlers) GetAuditSettings(ctx context.Context, _ apigen.GetAuditSettingsRequestObject) (apigen.GetAuditSettingsResponseObject, error) {
	days, err := h.svc.GetAuditRetention(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.GetAuditSettings200JSONResponse{RetentionDays: days}, nil
}

func (h *handlers) UpdateAuditSettings(ctx context.Context, req apigen.UpdateAuditSettingsRequestObject) (apigen.UpdateAuditSettingsResponseObject, error) {
	if err := h.svc.SetAuditRetention(ctx, req.Body.RetentionDays); err != nil {
		return nil, err
	}
	return apigen.UpdateAuditSettings200JSONResponse{RetentionDays: req.Body.RetentionDays}, nil
}
