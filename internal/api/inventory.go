package api

import (
	"context"
	"time"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func mapOrNil(m *apigen.StringMap) map[string]string {
	if m == nil {
		return nil
	}
	return *m
}

func toCredential(c store.Credential) apigen.Credential {
	fields := apigen.StringMap(c.Fields)
	if fields == nil {
		fields = apigen.StringMap{}
	}
	keys := c.SecretKeys
	if keys == nil {
		keys = []string{}
	}
	return apigen.Credential{
		Id: c.ID, Name: c.Name, Type: c.Type, Description: c.Description, Fields: fields, SecretsSet: keys,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

func toInventory(v service.InventoryView) apigen.Inventory {
	out := apigen.Inventory{
		Id: v.ID, Name: v.Name, Kind: apigen.InventoryKind(v.Kind), Description: v.Description,
		HostKeyPolicy: apigen.HostKeyPolicy(v.HostKeyPolicy), DefaultUsername: v.DefaultUsername,
		DefaultPort: v.DefaultPort, DefaultCredential: optional(v.DefaultCredential), NodeCount: v.NodeCount,
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt, Origin: toOrigin(v.OriginRepository, v.Origin),
	}
	if v.Kind != store.InventoryStatic {
		out.Source = toAPISource(v.Source)
	}
	if v.SyncStatus != "" {
		out.Sync = &struct {
			At        *time.Time                 `json:"at,omitempty"`
			Commit    *string                    `json:"commit,omitempty"`
			Error     *string                    `json:"error,omitempty"`
			Execution *string                    `json:"execution,omitempty"`
			Status    apigen.InventorySyncStatus `json:"status"`
		}{At: v.SyncedAt, Commit: optional(v.SyncedCommit), Error: optional(v.SyncError), Execution: optional(v.SyncExecutionID), Status: apigen.InventorySyncStatus(v.SyncStatus)}
	}
	return out
}

func toNode(v service.NodeView) apigen.Node {
	tags := v.Tags
	if tags == nil {
		tags = []string{}
	}
	attrs := apigen.StringMap(v.Attributes)
	if attrs == nil {
		attrs = apigen.StringMap{}
	}
	return apigen.Node{
		Id: v.ID, Name: v.Name, Hostname: v.Hostname, Port: v.Port, Username: v.Username,
		Tags: tags, Attributes: attrs, Credential: optional(v.Credential), HostKey: optional(v.HostKey),
		Effective: apigen.NodeEffective{
			Username: v.EffectiveUsername, Port: v.EffectivePort, Credential: optional(v.EffectiveCredential),
		},
		CreatedAt: v.CreatedAt, UpdatedAt: v.UpdatedAt,
	}
}

// --- credentials

func (h *handlers) ListCredentialTypes(ctx context.Context, _ apigen.ListCredentialTypesRequestObject) (apigen.ListCredentialTypesResponseObject, error) {
	if p, _ := auth.FromContext(ctx); p == nil {
		return nil, &service.Error{Kind: service.KindUnauthenticated, Code: "unauthenticated", Message: "authentication required"}
	}
	types := service.CredentialTypes()
	items := make([]apigen.CredentialType, len(types))
	for i, t := range types {
		fields := make([]apigen.CredentialTypeField, len(t.Fields))
		for j, f := range t.Fields {
			fields[j] = apigen.CredentialTypeField{
				Name: f.Name, Label: f.Label, Help: optional(f.Help), Secret: f.Secret, Required: f.Required, Multiline: f.Multiline,
			}
			if len(f.Choices) > 0 {
				choices := f.Choices
				fields[j].Choices = &choices
			}
		}
		items[i] = apigen.CredentialType{Name: t.Name, Label: t.Label, Description: t.Description, FreeformSecrets: t.FreeformSecrets, Fields: fields}
	}
	return apigen.ListCredentialTypes200JSONResponse{Items: items}, nil
}

func (h *handlers) ListCredentials(ctx context.Context, req apigen.ListCredentialsRequestObject) (apigen.ListCredentialsResponseObject, error) {
	creds, err := h.svc.ListCredentials(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Credential, len(creds))
	for i, c := range creds {
		items[i] = toCredential(c)
	}
	return apigen.ListCredentials200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateCredential(ctx context.Context, req apigen.CreateCredentialRequestObject) (apigen.CreateCredentialResponseObject, error) {
	c, err := h.svc.CreateCredential(ctx, req.Project, service.CredentialInput{
		Name: req.Body.Name, Type: req.Body.Type, Description: deref(req.Body.Description),
		Fields: mapOrNil(req.Body.Fields), Secrets: mapOrNil(req.Body.Secrets),
	})
	if err != nil {
		return nil, err
	}
	return apigen.CreateCredential201JSONResponse(toCredential(c)), nil
}

func (h *handlers) GetCredential(ctx context.Context, req apigen.GetCredentialRequestObject) (apigen.GetCredentialResponseObject, error) {
	c, err := h.svc.GetCredential(ctx, req.Project, req.Credential)
	if err != nil {
		return nil, err
	}
	return apigen.GetCredential200JSONResponse(toCredential(c)), nil
}

func (h *handlers) UpdateCredential(ctx context.Context, req apigen.UpdateCredentialRequestObject) (apigen.UpdateCredentialResponseObject, error) {
	c, err := h.svc.UpdateCredential(ctx, req.Project, req.Credential, service.CredentialUpdate{
		Description: req.Body.Description, Fields: mapOrNil(req.Body.Fields), Secrets: mapOrNil(req.Body.Secrets),
	})
	if err != nil {
		return nil, err
	}
	return apigen.UpdateCredential200JSONResponse(toCredential(c)), nil
}

func (h *handlers) DeleteCredential(ctx context.Context, req apigen.DeleteCredentialRequestObject) (apigen.DeleteCredentialResponseObject, error) {
	if err := h.svc.DeleteCredential(ctx, req.Project, req.Credential); err != nil {
		return nil, err
	}
	return apigen.DeleteCredential204Response{}, nil
}

// --- inventories

func (h *handlers) ListInventories(ctx context.Context, req apigen.ListInventoriesRequestObject) (apigen.ListInventoriesResponseObject, error) {
	invs, err := h.svc.ListInventories(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Inventory, len(invs))
	for i, v := range invs {
		items[i] = toInventory(v)
	}
	return apigen.ListInventories200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateInventory(ctx context.Context, req apigen.CreateInventoryRequestObject) (apigen.CreateInventoryResponseObject, error) {
	b := req.Body
	src, err := fromAPISource(b.Source)
	if err != nil {
		return nil, err
	}
	v, err := h.svc.CreateInventory(ctx, req.Project, service.InventoryInput{
		Name: b.Name, Description: deref(b.Description), HostKeyPolicy: string(deref(b.HostKeyPolicy)),
		DefaultUsername: deref(b.DefaultUsername), DefaultPort: deref(b.DefaultPort), DefaultCredential: deref(b.DefaultCredential),
		Kind: string(deref(b.Kind)), Source: src,
	})
	if err != nil {
		return nil, err
	}
	return apigen.CreateInventory201JSONResponse(toInventory(v)), nil
}

func (h *handlers) GetInventory(ctx context.Context, req apigen.GetInventoryRequestObject) (apigen.GetInventoryResponseObject, error) {
	v, err := h.svc.GetInventory(ctx, req.Project, req.Inventory)
	if err != nil {
		return nil, err
	}
	return apigen.GetInventory200JSONResponse(toInventory(v)), nil
}

func (h *handlers) UpdateInventory(ctx context.Context, req apigen.UpdateInventoryRequestObject) (apigen.UpdateInventoryResponseObject, error) {
	b := req.Body
	in := service.InventoryUpdate{
		Description: b.Description, DefaultUsername: b.DefaultUsername, DefaultPort: b.DefaultPort, DefaultCredential: b.DefaultCredential,
	}
	if b.HostKeyPolicy != nil {
		p := string(*b.HostKeyPolicy)
		in.HostKeyPolicy = &p
	}
	if b.Source != nil {
		src, err := fromAPISource(b.Source)
		if err != nil {
			return nil, err
		}
		in.Source = &src
	}
	v, err := h.svc.UpdateInventory(ctx, req.Project, req.Inventory, in)
	if err != nil {
		return nil, err
	}
	return apigen.UpdateInventory200JSONResponse(toInventory(v)), nil
}

func (h *handlers) DeleteInventory(ctx context.Context, req apigen.DeleteInventoryRequestObject) (apigen.DeleteInventoryResponseObject, error) {
	if err := h.svc.DeleteInventory(ctx, req.Project, req.Inventory); err != nil {
		return nil, err
	}
	return apigen.DeleteInventory204Response{}, nil
}

// --- nodes

func (h *handlers) ListNodes(ctx context.Context, req apigen.ListNodesRequestObject) (apigen.ListNodesResponseObject, error) {
	nodes, next, err := h.svc.ListNodesPage(ctx, req.Project, req.Inventory, deref(req.Params.Filter),
		store.Page{After: deref(req.Params.Cursor), Limit: deref(req.Params.Limit)})
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Node, len(nodes))
	for i, n := range nodes {
		items[i] = toNode(n)
	}
	return apigen.ListNodes200JSONResponse{Items: items, NextCursor: optional(next)}, nil
}

func (h *handlers) CreateNode(ctx context.Context, req apigen.CreateNodeRequestObject) (apigen.CreateNodeResponseObject, error) {
	b := req.Body
	v, err := h.svc.CreateNode(ctx, req.Project, req.Inventory, service.NodeInput{
		Name: b.Name, Hostname: b.Hostname, Port: b.Port, Username: deref(b.Username), Tags: deref(b.Tags),
		Attributes: mapOrNil(b.Attributes), Credential: deref(b.Credential), HostKey: deref(b.HostKey),
	})
	if err != nil {
		return nil, err
	}
	return apigen.CreateNode201JSONResponse(toNode(v)), nil
}

func (h *handlers) GetNode(ctx context.Context, req apigen.GetNodeRequestObject) (apigen.GetNodeResponseObject, error) {
	v, err := h.svc.GetNode(ctx, req.Project, req.Inventory, req.Node)
	if err != nil {
		return nil, err
	}
	return apigen.GetNode200JSONResponse(toNode(v)), nil
}

func (h *handlers) UpdateNode(ctx context.Context, req apigen.UpdateNodeRequestObject) (apigen.UpdateNodeResponseObject, error) {
	b := req.Body
	in := service.NodeUpdate{
		Hostname: b.Hostname, Port: b.Port, Username: b.Username, Tags: b.Tags, Credential: b.Credential, HostKey: b.HostKey,
	}
	if b.Attributes != nil {
		attrs := map[string]string(*b.Attributes)
		in.Attributes = &attrs
	}
	v, err := h.svc.UpdateNode(ctx, req.Project, req.Inventory, req.Node, in)
	if err != nil {
		return nil, err
	}
	return apigen.UpdateNode200JSONResponse(toNode(v)), nil
}

func (h *handlers) DeleteNode(ctx context.Context, req apigen.DeleteNodeRequestObject) (apigen.DeleteNodeResponseObject, error) {
	if err := h.svc.DeleteNode(ctx, req.Project, req.Inventory, req.Node); err != nil {
		return nil, err
	}
	return apigen.DeleteNode204Response{}, nil
}
