package api

import (
	"context"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// handlers implements apigen.StrictServerInterface.
type handlers struct {
	svc   *service.Service
	authn *auth.Authenticator
}

var _ apigen.StrictServerInterface = (*handlers)(nil)

func page(limit *int, cursor *string) store.Page {
	var p store.Page
	if limit != nil {
		p.Limit = *limit
	}
	if cursor != nil {
		p.After = *cursor
	}
	return p
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toUser(u store.User) apigen.User {
	out := apigen.User{
		Id: u.ID, Username: u.Username, DisplayName: u.DisplayName, IsAdmin: u.IsAdmin, Disabled: u.Disabled,
		CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt, LastLoginAt: u.LastLoginAt,
	}
	if u.Theme != "" {
		th := apigen.Theme(u.Theme)
		out.Theme = &th
	}
	out.Timezone = optional(u.Timezone)
	return out
}

func toProject(p store.Project) apigen.Project {
	mc := p.MaxConcurrent
	return apigen.Project{Id: p.ID, Name: p.Name, Description: p.Description, MaxConcurrent: &mc, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func toRoleBinding(b store.RoleBinding) apigen.RoleBinding {
	return apigen.RoleBinding{Project: b.ProjectName, Username: b.Username, Role: apigen.Role(b.Role), CreatedAt: b.CreatedAt}
}

func toRoleBindings(bs []store.RoleBinding) []apigen.RoleBinding {
	out := make([]apigen.RoleBinding, len(bs))
	for i, b := range bs {
		out[i] = toRoleBinding(b)
	}
	return out
}

func toAPIToken(t store.APIToken) apigen.APIToken {
	return apigen.APIToken{Id: t.ID, Name: t.Name, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt}
}

// --- me

func (h *handlers) GetMe(ctx context.Context, _ apigen.GetMeRequestObject) (apigen.GetMeResponseObject, error) {
	u, bindings, err := h.svc.Me(ctx)
	if err != nil {
		return nil, err
	}
	out := apigen.Me{User: toUser(u), RoleBindings: toRoleBindings(bindings)}
	if err := h.meExtras(ctx, &out); err != nil {
		return nil, err
	}
	return apigen.GetMe200JSONResponse(out), nil
}

func (h *handlers) UpdateMe(ctx context.Context, req apigen.UpdateMeRequestObject) (apigen.UpdateMeResponseObject, error) {
	if req.Body.Theme != nil {
		if _, err := h.svc.SetMyTheme(ctx, string(*req.Body.Theme)); err != nil {
			return nil, err
		}
	}
	if req.Body.Timezone != nil {
		if _, err := h.svc.SetMyTimezone(ctx, *req.Body.Timezone); err != nil {
			return nil, err
		}
	}
	u, bindings, err := h.svc.Me(ctx)
	if err != nil {
		return nil, err
	}
	// The principal was loaded before the change.
	if req.Body.Theme != nil {
		u.Theme = string(*req.Body.Theme)
	}
	if req.Body.Timezone != nil {
		u.Timezone = *req.Body.Timezone
	}
	out := apigen.Me{User: toUser(u), RoleBindings: toRoleBindings(bindings)}
	if err := h.meExtras(ctx, &out); err != nil {
		return nil, err
	}
	return apigen.UpdateMe200JSONResponse(out), nil
}

func (h *handlers) ChangeMyPassword(ctx context.Context, req apigen.ChangeMyPasswordRequestObject) (apigen.ChangeMyPasswordResponseObject, error) {
	u, err := h.svc.ChangePassword(ctx, req.Body.CurrentPassword, req.Body.NewPassword)
	if err != nil {
		return nil, err
	}
	var resp apigen.ChangeMyPassword204Response
	// Keep the caller's own browser session alive across the epoch bump.
	if p, _ := auth.FromContext(ctx); p != nil && p.Method == "session" {
		if r := requestFrom(ctx); r != nil {
			c := h.authn.RenewedSessionCookie(r, u).String()
			resp.Headers.SetCookie = &c
		}
	}
	return resp, nil
}

func (h *handlers) RevokeMySessions(ctx context.Context, _ apigen.RevokeMySessionsRequestObject) (apigen.RevokeMySessionsResponseObject, error) {
	u, _, err := h.svc.Me(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := h.svc.RevokeUserSessions(ctx, u.ID); err != nil {
		return nil, err
	}
	return apigen.RevokeMySessions204Response{}, nil
}

func (h *handlers) ListMyTokens(ctx context.Context, _ apigen.ListMyTokensRequestObject) (apigen.ListMyTokensResponseObject, error) {
	tokens, err := h.svc.ListMyTokens(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.APIToken, len(tokens))
	for i, t := range tokens {
		items[i] = toAPIToken(t)
	}
	return apigen.ListMyTokens200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateMyToken(ctx context.Context, req apigen.CreateMyTokenRequestObject) (apigen.CreateMyTokenResponseObject, error) {
	t, secret, err := h.svc.CreateMyToken(ctx, req.Body.Name, req.Body.ExpiresAt)
	if err != nil {
		return nil, err
	}
	return apigen.CreateMyToken201JSONResponse{Token: toAPIToken(t), Secret: secret}, nil
}

func (h *handlers) DeleteMyToken(ctx context.Context, req apigen.DeleteMyTokenRequestObject) (apigen.DeleteMyTokenResponseObject, error) {
	if err := h.svc.DeleteMyToken(ctx, req.TokenId); err != nil {
		return nil, err
	}
	return apigen.DeleteMyToken204Response{}, nil
}

// --- users

func (h *handlers) ListUsers(ctx context.Context, req apigen.ListUsersRequestObject) (apigen.ListUsersResponseObject, error) {
	users, next, err := h.svc.ListUsers(ctx, page(req.Params.Limit, req.Params.Cursor))
	if err != nil {
		return nil, err
	}
	items := make([]apigen.User, len(users))
	for i, u := range users {
		items[i] = toUser(u)
	}
	return apigen.ListUsers200JSONResponse{Items: items, NextCursor: optional(next)}, nil
}

func (h *handlers) CreateUser(ctx context.Context, req apigen.CreateUserRequestObject) (apigen.CreateUserResponseObject, error) {
	in := service.CreateUserInput{Username: req.Body.Username, Password: req.Body.Password}
	if req.Body.DisplayName != nil {
		in.DisplayName = *req.Body.DisplayName
	}
	if req.Body.IsAdmin != nil {
		in.IsAdmin = *req.Body.IsAdmin
	}
	u, err := h.svc.CreateUser(ctx, in)
	if err != nil {
		return nil, err
	}
	return apigen.CreateUser201JSONResponse(toUser(u)), nil
}

func (h *handlers) GetUser(ctx context.Context, req apigen.GetUserRequestObject) (apigen.GetUserResponseObject, error) {
	u, err := h.svc.GetUser(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	return apigen.GetUser200JSONResponse(toUser(u)), nil
}

func (h *handlers) UpdateUser(ctx context.Context, req apigen.UpdateUserRequestObject) (apigen.UpdateUserResponseObject, error) {
	u, err := h.svc.UpdateUser(ctx, req.UserId, service.UpdateUserInput{
		DisplayName: req.Body.DisplayName, IsAdmin: req.Body.IsAdmin, Disabled: req.Body.Disabled,
	})
	if err != nil {
		return nil, err
	}
	return apigen.UpdateUser200JSONResponse(toUser(u)), nil
}

func (h *handlers) DeleteUser(ctx context.Context, req apigen.DeleteUserRequestObject) (apigen.DeleteUserResponseObject, error) {
	if err := h.svc.DeleteUser(ctx, req.UserId); err != nil {
		return nil, err
	}
	return apigen.DeleteUser204Response{}, nil
}

func (h *handlers) SetUserPassword(ctx context.Context, req apigen.SetUserPasswordRequestObject) (apigen.SetUserPasswordResponseObject, error) {
	if _, err := h.svc.SetUserPassword(ctx, req.UserId, req.Body.Password); err != nil {
		return nil, err
	}
	return apigen.SetUserPassword204Response{}, nil
}

func (h *handlers) RevokeUserSessions(ctx context.Context, req apigen.RevokeUserSessionsRequestObject) (apigen.RevokeUserSessionsResponseObject, error) {
	if _, err := h.svc.RevokeUserSessions(ctx, req.UserId); err != nil {
		return nil, err
	}
	return apigen.RevokeUserSessions204Response{}, nil
}

// --- projects

func (h *handlers) ListProjects(ctx context.Context, req apigen.ListProjectsRequestObject) (apigen.ListProjectsResponseObject, error) {
	projects, next, err := h.svc.ListProjects(ctx, page(req.Params.Limit, req.Params.Cursor))
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Project, len(projects))
	for i, p := range projects {
		items[i] = toProject(p)
	}
	return apigen.ListProjects200JSONResponse{Items: items, NextCursor: optional(next)}, nil
}

func (h *handlers) CreateProject(ctx context.Context, req apigen.CreateProjectRequestObject) (apigen.CreateProjectResponseObject, error) {
	var desc string
	if req.Body.Description != nil {
		desc = *req.Body.Description
	}
	var mc int
	if req.Body.MaxConcurrent != nil {
		mc = *req.Body.MaxConcurrent
	}
	p, err := h.svc.CreateProject(ctx, req.Body.Name, desc, mc)
	if err != nil {
		return nil, err
	}
	return apigen.CreateProject201JSONResponse(toProject(p)), nil
}

func (h *handlers) GetProject(ctx context.Context, req apigen.GetProjectRequestObject) (apigen.GetProjectResponseObject, error) {
	p, err := h.svc.GetProject(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	return apigen.GetProject200JSONResponse(toProject(p)), nil
}

func (h *handlers) UpdateProject(ctx context.Context, req apigen.UpdateProjectRequestObject) (apigen.UpdateProjectResponseObject, error) {
	p, err := h.svc.UpdateProject(ctx, req.Project, req.Body.Description, req.Body.MaxConcurrent)
	if err != nil {
		return nil, err
	}
	return apigen.UpdateProject200JSONResponse(toProject(p)), nil
}

func (h *handlers) DeleteProject(ctx context.Context, req apigen.DeleteProjectRequestObject) (apigen.DeleteProjectResponseObject, error) {
	if err := h.svc.DeleteProject(ctx, req.Project); err != nil {
		return nil, err
	}
	return apigen.DeleteProject204Response{}, nil
}

func (h *handlers) ListRoleBindings(ctx context.Context, req apigen.ListRoleBindingsRequestObject) (apigen.ListRoleBindingsResponseObject, error) {
	bindings, err := h.svc.ListRoleBindings(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	return apigen.ListRoleBindings200JSONResponse{Items: toRoleBindings(bindings)}, nil
}

func (h *handlers) SetRoleBinding(ctx context.Context, req apigen.SetRoleBindingRequestObject) (apigen.SetRoleBindingResponseObject, error) {
	b, err := h.svc.SetRoleBinding(ctx, req.Project, req.Username, string(req.Body.Role))
	if err != nil {
		return nil, err
	}
	return apigen.SetRoleBinding200JSONResponse(toRoleBinding(b)), nil
}

func (h *handlers) DeleteRoleBinding(ctx context.Context, req apigen.DeleteRoleBindingRequestObject) (apigen.DeleteRoleBindingResponseObject, error) {
	if err := h.svc.DeleteRoleBinding(ctx, req.Project, req.Username); err != nil {
		return nil, err
	}
	return apigen.DeleteRoleBinding204Response{}, nil
}
