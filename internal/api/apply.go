package api

import (
	"context"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/service"
)

func (h *handlers) ApplyResources(ctx context.Context, req apigen.ApplyResourcesRequestObject) (apigen.ApplyResourcesResponseObject, error) {
	files := make([]service.ApplyFile, len(req.Body.Files))
	for i, f := range req.Body.Files {
		files[i] = service.ApplyFile{Path: f.Path, Content: []byte(f.Content)}
	}
	dryRun := deref(req.Body.DryRun)
	results, err := h.svc.Apply(ctx, req.Project, files, dryRun)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.ApplyItem, len(results))
	for i, r := range results {
		items[i] = apigen.ApplyItem{Kind: r.Kind, Name: r.Name, Action: apigen.ApplyItemAction(r.Action),
			Before: optional(r.Before), After: optional(r.After), Secret: optional(r.Secret)}
	}
	return apigen.ApplyResources200JSONResponse{Items: items, Applied: !dryRun}, nil
}
