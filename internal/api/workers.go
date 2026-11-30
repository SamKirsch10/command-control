package api

import (
	"context"
	"time"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func (h *handlers) ListWorkers(ctx context.Context, _ apigen.ListWorkersRequestObject) (apigen.ListWorkersResponseObject, error) {
	ws, err := h.svc.ListWorkers(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Worker, len(ws))
	for i, w := range ws {
		caps := make([]apigen.WorkerCapabilities, len(w.Capabilities))
		for j, c := range w.Capabilities {
			caps[j] = apigen.WorkerCapabilities(c)
		}
		items[i] = apigen.Worker{
			Id: optional(w.ID), Name: w.Name, Labels: apigen.StringMap(nonNil(w.Labels)), Capabilities: caps,
			Capacity: w.Capacity, Version: optional(w.Version), Embedded: w.Embedded, Connected: w.Connected, Since: w.Since,
			LastSeenAt: w.LastSeen, Running: w.Running, CertExpiresAt: w.CertExpiresAt, RevokedAt: w.RevokedAt,
		}
		if len(w.PinnedLabels) > 0 {
			pinned := apigen.StringMap(w.PinnedLabels)
			items[i].PinnedLabels = &pinned
		}
	}
	return apigen.ListWorkers200JSONResponse{Items: items}, nil
}

func (h *handlers) RevokeWorker(ctx context.Context, req apigen.RevokeWorkerRequestObject) (apigen.RevokeWorkerResponseObject, error) {
	if err := h.svc.RevokeWorker(ctx, req.Worker); err != nil {
		return nil, err
	}
	return apigen.RevokeWorker204Response{}, nil
}

func (h *handlers) DeleteWorker(ctx context.Context, req apigen.DeleteWorkerRequestObject) (apigen.DeleteWorkerResponseObject, error) {
	if err := h.svc.DeleteWorker(ctx, req.Worker); err != nil {
		return nil, err
	}
	return apigen.DeleteWorker204Response{}, nil
}

func toJoinToken(t store.JoinToken) apigen.JoinToken {
	return apigen.JoinToken{
		Id: t.ID, Description: t.Description, Labels: apigen.StringMap(nonNil(t.Labels)), MaxUses: t.MaxUses, Uses: t.Uses,
		ExpiresAt: t.ExpiresAt, CreatedBy: optional(t.CreatedByName), CreatedAt: t.CreatedAt, RevokedAt: t.RevokedAt,
	}
}

func (h *handlers) ListJoinTokens(ctx context.Context, _ apigen.ListJoinTokensRequestObject) (apigen.ListJoinTokensResponseObject, error) {
	toks, err := h.svc.ListJoinTokens(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.JoinToken, len(toks))
	for i, t := range toks {
		items[i] = toJoinToken(t)
	}
	return apigen.ListJoinTokens200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateJoinToken(ctx context.Context, req apigen.CreateJoinTokenRequestObject) (apigen.CreateJoinTokenResponseObject, error) {
	in := service.JoinTokenInput{MaxUses: 1}
	if b := req.Body; b != nil {
		in.Description = deref(b.Description)
		if b.Uses != nil {
			in.MaxUses = *b.Uses
		}
		if b.Labels != nil {
			in.Labels = *b.Labels
		}
		if b.Ttl != nil {
			d, err := time.ParseDuration(*b.Ttl)
			if err != nil {
				return nil, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: "ttl: " + err.Error()}
			}
			in.TTL = d
		}
	}
	token, t, err := h.svc.CreateJoinToken(ctx, in)
	if err != nil {
		return nil, err
	}
	return apigen.CreateJoinToken201JSONResponse{Token: token, JoinToken: toJoinToken(t)}, nil
}

func (h *handlers) RevokeJoinToken(ctx context.Context, req apigen.RevokeJoinTokenRequestObject) (apigen.RevokeJoinTokenResponseObject, error) {
	if err := h.svc.RevokeJoinToken(ctx, req.TokenId); err != nil {
		return nil, err
	}
	return apigen.RevokeJoinToken204Response{}, nil
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
