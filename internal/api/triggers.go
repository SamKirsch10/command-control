package api

import (
	"context"
	"encoding/json"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// The OpenAPI trigger specs mirror the triggers package's JSON, so
// converting is a round trip.
func convert[T any](in any, what string) (T, error) {
	var out T
	b, err := json.Marshal(in)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return out, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: what + ": " + err.Error()}
	}
	return out, nil
}

func listLimit(l *int, def int) int {
	if l == nil || *l <= 0 {
		return def
	}
	return min(*l, 500)
}

// --- schedules

func toSchedule(v service.ScheduleView) (apigen.Schedule, error) {
	spec, err := convert[apigen.ScheduleSpec](v.Spec, "spec")
	if err != nil {
		return apigen.Schedule{}, err
	}
	out := apigen.Schedule{
		Id: v.ID, Name: v.Name, Description: v.Description, Spec: spec, NextFireAt: v.NextFireAt, LastFireAt: v.LastFireAt,
		Origin: toOrigin(v.OriginRepository, v.Origin), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
	if len(v.Upcoming) > 0 {
		out.Upcoming = &v.Upcoming
	}
	return out, nil
}

func (h *handlers) ListSchedules(ctx context.Context, req apigen.ListSchedulesRequestObject) (apigen.ListSchedulesResponseObject, error) {
	list, err := h.svc.ListSchedules(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Schedule, 0, len(list))
	for _, v := range list {
		s, err := toSchedule(v)
		if err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return apigen.ListSchedules200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateSchedule(ctx context.Context, req apigen.CreateScheduleRequestObject) (apigen.CreateScheduleResponseObject, error) {
	spec, err := convert[triggers.ScheduleSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, err := h.svc.CreateSchedule(ctx, req.Project, service.ScheduleInput{Name: req.Body.Name, Description: deref(req.Body.Description), Spec: spec})
	if err != nil {
		return nil, err
	}
	s, err := toSchedule(v)
	return apigen.CreateSchedule201JSONResponse(s), err
}

func (h *handlers) GetSchedule(ctx context.Context, req apigen.GetScheduleRequestObject) (apigen.GetScheduleResponseObject, error) {
	v, err := h.svc.GetSchedule(ctx, req.Project, req.Schedule)
	if err != nil {
		return nil, err
	}
	s, err := toSchedule(v)
	return apigen.GetSchedule200JSONResponse(s), err
}

func (h *handlers) UpdateSchedule(ctx context.Context, req apigen.UpdateScheduleRequestObject) (apigen.UpdateScheduleResponseObject, error) {
	spec, err := convert[triggers.ScheduleSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, err := h.svc.UpdateSchedule(ctx, req.Project, req.Schedule, service.ScheduleInput{Description: deref(req.Body.Description), Spec: spec})
	if err != nil {
		return nil, err
	}
	s, err := toSchedule(v)
	return apigen.UpdateSchedule200JSONResponse(s), err
}

func (h *handlers) DeleteSchedule(ctx context.Context, req apigen.DeleteScheduleRequestObject) (apigen.DeleteScheduleResponseObject, error) {
	if err := h.svc.DeleteSchedule(ctx, req.Project, req.Schedule); err != nil {
		return nil, err
	}
	return apigen.DeleteSchedule204Response{}, nil
}

func (h *handlers) DetachSchedule(ctx context.Context, req apigen.DetachScheduleRequestObject) (apigen.DetachScheduleResponseObject, error) {
	if err := h.svc.DetachSchedule(ctx, req.Project, req.Schedule); err != nil {
		return nil, err
	}
	v, err := h.svc.GetSchedule(ctx, req.Project, req.Schedule)
	if err != nil {
		return nil, err
	}
	s, err := toSchedule(v)
	return apigen.DetachSchedule200JSONResponse(s), err
}

func (h *handlers) ListScheduleEvents(ctx context.Context, req apigen.ListScheduleEventsRequestObject) (apigen.ListScheduleEventsResponseObject, error) {
	events, err := h.svc.ScheduleEvents(ctx, req.Project, req.Schedule, listLimit(req.Params.Limit, 50))
	if err != nil {
		return nil, err
	}
	items := make([]apigen.ScheduleEvent, len(events))
	for i, e := range events {
		items[i] = apigen.ScheduleEvent{Id: e.ID, FireAt: e.FireAt, Status: apigen.ScheduleEventStatus(e.Status), ExecutionId: e.ExecutionID, Message: e.Message}
	}
	return apigen.ListScheduleEvents200JSONResponse{Items: items}, nil
}

// --- webhooks

func toWebhook(v service.WebhookView) (apigen.Webhook, error) {
	spec, err := convert[apigen.WebhookSpec](v.Spec, "spec")
	if err != nil {
		return apigen.Webhook{}, err
	}
	return apigen.Webhook{
		Id: v.ID, Name: v.Name, Description: v.Description, Spec: spec, Url: v.Path,
		Origin: toOrigin(v.OriginRepository, v.Origin), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}, nil
}

func createdWebhook(v service.WebhookView, secret string) (apigen.CreatedWebhook, error) {
	w, err := toWebhook(v)
	return apigen.CreatedWebhook{Webhook: w, Secret: optional(secret)}, err
}

func (h *handlers) ListWebhooks(ctx context.Context, req apigen.ListWebhooksRequestObject) (apigen.ListWebhooksResponseObject, error) {
	list, err := h.svc.ListWebhooks(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Webhook, 0, len(list))
	for _, v := range list {
		w, err := toWebhook(v)
		if err != nil {
			return nil, err
		}
		items = append(items, w)
	}
	return apigen.ListWebhooks200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateWebhook(ctx context.Context, req apigen.CreateWebhookRequestObject) (apigen.CreateWebhookResponseObject, error) {
	spec, err := convert[triggers.WebhookSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, secret, err := h.svc.CreateWebhook(ctx, req.Project, service.WebhookInput{Name: req.Body.Name, Description: deref(req.Body.Description), Spec: spec})
	if err != nil {
		return nil, err
	}
	out, err := createdWebhook(v, secret)
	return apigen.CreateWebhook201JSONResponse(out), err
}

func (h *handlers) GetWebhook(ctx context.Context, req apigen.GetWebhookRequestObject) (apigen.GetWebhookResponseObject, error) {
	v, err := h.svc.GetWebhook(ctx, req.Project, req.Webhook)
	if err != nil {
		return nil, err
	}
	w, err := toWebhook(v)
	return apigen.GetWebhook200JSONResponse(w), err
}

func (h *handlers) UpdateWebhook(ctx context.Context, req apigen.UpdateWebhookRequestObject) (apigen.UpdateWebhookResponseObject, error) {
	spec, err := convert[triggers.WebhookSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, secret, err := h.svc.UpdateWebhook(ctx, req.Project, req.Webhook, service.WebhookInput{Description: deref(req.Body.Description), Spec: spec})
	if err != nil {
		return nil, err
	}
	out, err := createdWebhook(v, secret)
	return apigen.UpdateWebhook200JSONResponse(out), err
}

func (h *handlers) DeleteWebhook(ctx context.Context, req apigen.DeleteWebhookRequestObject) (apigen.DeleteWebhookResponseObject, error) {
	if err := h.svc.DeleteWebhook(ctx, req.Project, req.Webhook); err != nil {
		return nil, err
	}
	return apigen.DeleteWebhook204Response{}, nil
}

func (h *handlers) DetachWebhook(ctx context.Context, req apigen.DetachWebhookRequestObject) (apigen.DetachWebhookResponseObject, error) {
	if err := h.svc.DetachWebhook(ctx, req.Project, req.Webhook); err != nil {
		return nil, err
	}
	v, err := h.svc.GetWebhook(ctx, req.Project, req.Webhook)
	if err != nil {
		return nil, err
	}
	w, err := toWebhook(v)
	return apigen.DetachWebhook200JSONResponse(w), err
}

func (h *handlers) RotateHookSecret(ctx context.Context, req apigen.RotateHookSecretRequestObject) (apigen.RotateHookSecretResponseObject, error) {
	secret, err := h.svc.RotateHookSecret(ctx, req.Project, req.Webhook)
	if err != nil {
		return nil, err
	}
	return apigen.RotateHookSecret200JSONResponse{WebhookSecret: secret}, nil
}

func (h *handlers) ListWebhookDeliveries(ctx context.Context, req apigen.ListWebhookDeliveriesRequestObject) (apigen.ListWebhookDeliveriesResponseObject, error) {
	ds, err := h.svc.WebhookDeliveries(ctx, req.Project, req.Webhook, listLimit(req.Params.Limit, 50))
	if err != nil {
		return nil, err
	}
	items := make([]apigen.WebhookDelivery, len(ds))
	for i, d := range ds {
		items[i] = apigen.WebhookDelivery{Id: d.ID, ReceivedAt: d.ReceivedAt, Status: apigen.WebhookDeliveryStatus(d.Status),
			HttpStatus: d.HTTPStatus, ExecutionId: d.ExecutionID, Message: d.Message}
	}
	return apigen.ListWebhookDeliveries200JSONResponse{Items: items}, nil
}

// --- chain rules

func toChainRule(v service.ChainRuleView) (apigen.ChainRule, error) {
	spec, err := convert[apigen.ChainRuleSpec](v.Spec, "spec")
	if err != nil {
		return apigen.ChainRule{}, err
	}
	return apigen.ChainRule{
		Id: v.ID, Name: v.Name, Spec: spec, Origin: toOrigin(v.OriginRepository, v.Origin), CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}, nil
}

func (h *handlers) ListChainRules(ctx context.Context, req apigen.ListChainRulesRequestObject) (apigen.ListChainRulesResponseObject, error) {
	list, err := h.svc.ListChainRules(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.ChainRule, 0, len(list))
	for _, v := range list {
		r, err := toChainRule(v)
		if err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	return apigen.ListChainRules200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateChainRule(ctx context.Context, req apigen.CreateChainRuleRequestObject) (apigen.CreateChainRuleResponseObject, error) {
	spec, err := convert[triggers.ChainRuleSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, err := h.svc.CreateChainRule(ctx, req.Project, service.ChainRuleInput{Name: req.Body.Name, Spec: spec})
	if err != nil {
		return nil, err
	}
	r, err := toChainRule(v)
	return apigen.CreateChainRule201JSONResponse(r), err
}

func (h *handlers) GetChainRule(ctx context.Context, req apigen.GetChainRuleRequestObject) (apigen.GetChainRuleResponseObject, error) {
	v, err := h.svc.GetChainRule(ctx, req.Project, req.Rule)
	if err != nil {
		return nil, err
	}
	r, err := toChainRule(v)
	return apigen.GetChainRule200JSONResponse(r), err
}

func (h *handlers) UpdateChainRule(ctx context.Context, req apigen.UpdateChainRuleRequestObject) (apigen.UpdateChainRuleResponseObject, error) {
	spec, err := convert[triggers.ChainRuleSpec](req.Body.Spec, "spec")
	if err != nil {
		return nil, err
	}
	v, err := h.svc.UpdateChainRule(ctx, req.Project, req.Rule, service.ChainRuleInput{Spec: spec})
	if err != nil {
		return nil, err
	}
	r, err := toChainRule(v)
	return apigen.UpdateChainRule200JSONResponse(r), err
}

func (h *handlers) DeleteChainRule(ctx context.Context, req apigen.DeleteChainRuleRequestObject) (apigen.DeleteChainRuleResponseObject, error) {
	if err := h.svc.DeleteChainRule(ctx, req.Project, req.Rule); err != nil {
		return nil, err
	}
	return apigen.DeleteChainRule204Response{}, nil
}

func (h *handlers) DetachChainRule(ctx context.Context, req apigen.DetachChainRuleRequestObject) (apigen.DetachChainRuleResponseObject, error) {
	if err := h.svc.DetachChainRule(ctx, req.Project, req.Rule); err != nil {
		return nil, err
	}
	v, err := h.svc.GetChainRule(ctx, req.Project, req.Rule)
	if err != nil {
		return nil, err
	}
	r, err := toChainRule(v)
	return apigen.DetachChainRule200JSONResponse(r), err
}
