package api

import (
	"context"
	"encoding/json"
	"time"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func toRepository(v service.RepositoryView) apigen.Repository {
	hook := BasePath + "/repositories/" + v.ID + "/sync-hook"
	return apigen.Repository{
		Id: v.ID, Name: v.Name, Description: v.Description, Url: v.URL, Ref: v.Ref, Credential: optional(v.Credential),
		ResourceDir: v.ResourceDir, SyncInterval: jobs.FormatDuration(v.SyncInterval), LastCommit: v.LastCommit,
		LastSyncAt: v.LastSyncAt, LastSyncStatus: optional(v.LastSyncStatus), LastSyncError: optional(v.LastSyncError),
		WebhookUrl: &hook, CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

func toRepositorySync(s store.RepositorySync) apigen.RepositorySync {
	return apigen.RepositorySync{
		Id: s.ID, Trigger: s.Trigger, Status: apigen.RepositorySyncStatus(s.Status), Commit: s.Commit,
		PreviousCommit: optional(s.PreviousCommit), Author: optional(s.Author), Message: optional(s.Message),
		Created: nilIfEmpty(s.Summary.Created), Updated: nilIfEmpty(s.Summary.Updated), Deleted: nilIfEmpty(s.Summary.Deleted), Adopted: nilIfEmpty(s.Summary.Adopted),
		Error: optional(s.Error), StartedAt: s.StartedAt, FinishedAt: s.FinishedAt,
	}
}

func nilIfEmpty(s []string) *[]string {
	if len(s) == 0 {
		return nil
	}
	return &s
}

func parseInterval(s *string) (time.Duration, error) {
	if s == nil {
		return 0, nil
	}
	if *s == "0" || *s == "0s" {
		return -1, nil // no interval syncs
	}
	d, err := time.ParseDuration(*s)
	if err != nil {
		return 0, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: "sync_interval: " + err.Error()}
	}
	return d, nil
}

func (h *handlers) ListRepositories(ctx context.Context, req apigen.ListRepositoriesRequestObject) (apigen.ListRepositoriesResponseObject, error) {
	rs, err := h.svc.ListRepositories(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Repository, len(rs))
	for i, r := range rs {
		items[i] = toRepository(r)
	}
	return apigen.ListRepositories200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateRepository(ctx context.Context, req apigen.CreateRepositoryRequestObject) (apigen.CreateRepositoryResponseObject, error) {
	b := req.Body
	interval, err := parseInterval(b.SyncInterval)
	if err != nil {
		return nil, err
	}
	r, secret, err := h.svc.CreateRepository(ctx, req.Project, service.RepositoryInput{
		Name: b.Name, Description: deref(b.Description), URL: b.Url, Ref: deref(b.Ref), Credential: deref(b.Credential),
		ResourceDir: deref(b.ResourceDir), SyncInterval: interval,
	})
	if err != nil {
		return nil, err
	}
	return apigen.CreateRepository201JSONResponse{Repository: toRepository(r), WebhookSecret: secret}, nil
}

func (h *handlers) GetRepository(ctx context.Context, req apigen.GetRepositoryRequestObject) (apigen.GetRepositoryResponseObject, error) {
	r, err := h.svc.GetRepository(ctx, req.Project, req.Repository)
	if err != nil {
		return nil, err
	}
	return apigen.GetRepository200JSONResponse(toRepository(r)), nil
}

func (h *handlers) UpdateRepository(ctx context.Context, req apigen.UpdateRepositoryRequestObject) (apigen.UpdateRepositoryResponseObject, error) {
	b := req.Body
	in := service.RepositoryUpdate{Description: b.Description, URL: b.Url, Ref: b.Ref, Credential: b.Credential, ResourceDir: b.ResourceDir}
	if b.SyncInterval != nil {
		d, err := parseInterval(b.SyncInterval)
		if err != nil {
			return nil, err
		}
		in.SyncInterval = &d
	}
	r, err := h.svc.UpdateRepository(ctx, req.Project, req.Repository, in)
	if err != nil {
		return nil, err
	}
	return apigen.UpdateRepository200JSONResponse(toRepository(r)), nil
}

func (h *handlers) DeleteRepository(ctx context.Context, req apigen.DeleteRepositoryRequestObject) (apigen.DeleteRepositoryResponseObject, error) {
	if err := h.svc.DeleteRepository(ctx, req.Project, req.Repository); err != nil {
		return nil, err
	}
	return apigen.DeleteRepository204Response{}, nil
}

func (h *handlers) SyncRepository(ctx context.Context, req apigen.SyncRepositoryRequestObject) (apigen.SyncRepositoryResponseObject, error) {
	sync := h.svc.SyncRepository
	if req.Params.Adopt != nil && *req.Params.Adopt {
		sync = h.svc.AdoptRepository
	}
	s, err := sync(ctx, req.Project, req.Repository)
	if err != nil {
		return nil, err
	}
	return apigen.SyncRepository200JSONResponse(toRepositorySync(s)), nil
}

func (h *handlers) ListRepositorySyncs(ctx context.Context, req apigen.ListRepositorySyncsRequestObject) (apigen.ListRepositorySyncsResponseObject, error) {
	limit := 20
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	syncs, err := h.svc.ListRepositorySyncs(ctx, req.Project, req.Repository, limit)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.RepositorySync, len(syncs))
	for i, s := range syncs {
		items[i] = toRepositorySync(s)
	}
	return apigen.ListRepositorySyncs200JSONResponse{Items: items}, nil
}

func (h *handlers) RotateWebhookSecret(ctx context.Context, req apigen.RotateWebhookSecretRequestObject) (apigen.RotateWebhookSecretResponseObject, error) {
	secret, err := h.svc.RotateWebhookSecret(ctx, req.Project, req.Repository)
	if err != nil {
		return nil, err
	}
	return apigen.RotateWebhookSecret200JSONResponse{WebhookSecret: secret}, nil
}

func (h *handlers) DetachJob(ctx context.Context, req apigen.DetachJobRequestObject) (apigen.DetachJobResponseObject, error) {
	v, err := h.svc.DetachJob(ctx, req.Project, req.Job)
	if err != nil {
		return nil, err
	}
	j, err := toJob(v)
	if err != nil {
		return nil, err
	}
	return apigen.DetachJob200JSONResponse(j), nil
}

func (h *handlers) DetachInventory(ctx context.Context, req apigen.DetachInventoryRequestObject) (apigen.DetachInventoryResponseObject, error) {
	v, err := h.svc.DetachInventory(ctx, req.Project, req.Inventory)
	if err != nil {
		return nil, err
	}
	return apigen.DetachInventory200JSONResponse(toInventory(v)), nil
}

func (h *handlers) RefreshInventory(ctx context.Context, req apigen.RefreshInventoryRequestObject) (apigen.RefreshInventoryResponseObject, error) {
	ex, err := h.svc.RefreshInventory(ctx, req.Project, req.Inventory)
	if err != nil {
		return nil, err
	}
	return apigen.RefreshInventory202JSONResponse(toExecution(ex)), nil
}

func toOrigin(repo string, o store.Origin) *apigen.Origin {
	if !o.FromGit() {
		return nil
	}
	return &apigen.Origin{Repository: repo, Path: o.Path, Commit: o.Commit}
}

// fromAPISource and toAPISource convert inventory sources through JSON.
func fromAPISource(s *apigen.InventorySource) (inventory.Source, error) {
	var out inventory.Source
	if s == nil {
		return out, nil
	}
	b, err := json.Marshal(s)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return out, &service.Error{Kind: service.KindValidation, Code: "validation_failed", Message: "source: " + err.Error()}
	}
	return out, nil
}

func toAPISource(s inventory.Source) *apigen.InventorySource {
	var out apigen.InventorySource
	b, _ := json.Marshal(s)
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return &out
}
