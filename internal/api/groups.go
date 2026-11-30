package api

import (
	"context"

	apigen "github.com/samkirsch10/command-control/internal/api/gen"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func toGroup(g store.Group) apigen.Group {
	return apigen.Group{Id: g.ID, Name: g.Name, Source: apigen.GroupSource(g.Source), Description: g.Description, IsAdmin: g.IsAdmin,
		MemberCount: g.MemberCount, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
}

func toGroupRoleBinding(b store.GroupRoleBinding) apigen.GroupRoleBinding {
	return apigen.GroupRoleBinding{Project: b.ProjectName, Group: b.GroupName, GroupId: b.GroupID,
		GroupSource: apigen.GroupRoleBindingGroupSource(b.GroupSource), Role: apigen.Role(b.Role), CreatedAt: b.CreatedAt}
}

func (h *handlers) ListGroups(ctx context.Context, _ apigen.ListGroupsRequestObject) (apigen.ListGroupsResponseObject, error) {
	gs, err := h.svc.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.Group, len(gs))
	for i, g := range gs {
		items[i] = toGroup(g)
	}
	return apigen.ListGroups200JSONResponse{Items: items}, nil
}

func (h *handlers) CreateGroup(ctx context.Context, req apigen.CreateGroupRequestObject) (apigen.CreateGroupResponseObject, error) {
	g, err := h.svc.CreateGroup(ctx, service.GroupInput{Name: req.Body.Name, Description: deref(req.Body.Description), IsAdmin: deref(req.Body.IsAdmin)})
	if err != nil {
		return nil, err
	}
	return apigen.CreateGroup201JSONResponse(toGroup(g)), nil
}

func (h *handlers) GetGroup(ctx context.Context, req apigen.GetGroupRequestObject) (apigen.GetGroupResponseObject, error) {
	v, err := h.svc.GetGroup(ctx, req.Group)
	if err != nil {
		return nil, err
	}
	g := toGroup(v.Group)
	out := apigen.GetGroup200JSONResponse{Id: g.Id, Name: g.Name, Source: apigen.GroupDetailSource(g.Source), Description: g.Description,
		IsAdmin: g.IsAdmin, MemberCount: g.MemberCount, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt,
		Members: make([]string, len(v.Members)), RoleBindings: make([]apigen.GroupRoleBinding, len(v.Bindings))}
	for i, u := range v.Members {
		out.Members[i] = u.Username
	}
	for i, b := range v.Bindings {
		b.GroupName, b.GroupSource = v.Name, v.Source
		out.RoleBindings[i] = toGroupRoleBinding(b)
	}
	return out, nil
}

func (h *handlers) UpdateGroup(ctx context.Context, req apigen.UpdateGroupRequestObject) (apigen.UpdateGroupResponseObject, error) {
	g, err := h.svc.UpdateGroup(ctx, req.Group, service.GroupUpdate{Description: req.Body.Description, IsAdmin: req.Body.IsAdmin})
	if err != nil {
		return nil, err
	}
	return apigen.UpdateGroup200JSONResponse(toGroup(g)), nil
}

func (h *handlers) DeleteGroup(ctx context.Context, req apigen.DeleteGroupRequestObject) (apigen.DeleteGroupResponseObject, error) {
	if err := h.svc.DeleteGroup(ctx, req.Group); err != nil {
		return nil, err
	}
	return apigen.DeleteGroup204Response{}, nil
}

func (h *handlers) AddGroupMember(ctx context.Context, req apigen.AddGroupMemberRequestObject) (apigen.AddGroupMemberResponseObject, error) {
	if err := h.svc.AddGroupMember(ctx, req.Group, req.Username); err != nil {
		return nil, err
	}
	return apigen.AddGroupMember204Response{}, nil
}

func (h *handlers) RemoveGroupMember(ctx context.Context, req apigen.RemoveGroupMemberRequestObject) (apigen.RemoveGroupMemberResponseObject, error) {
	if err := h.svc.RemoveGroupMember(ctx, req.Group, req.Username); err != nil {
		return nil, err
	}
	return apigen.RemoveGroupMember204Response{}, nil
}

func (h *handlers) ListGroupRoleBindings(ctx context.Context, req apigen.ListGroupRoleBindingsRequestObject) (apigen.ListGroupRoleBindingsResponseObject, error) {
	bs, err := h.svc.ListGroupRoleBindings(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	items := make([]apigen.GroupRoleBinding, len(bs))
	for i, b := range bs {
		b.ProjectName = req.Project
		items[i] = toGroupRoleBinding(b)
	}
	return apigen.ListGroupRoleBindings200JSONResponse{Items: items}, nil
}

func (h *handlers) SetGroupRoleBinding(ctx context.Context, req apigen.SetGroupRoleBindingRequestObject) (apigen.SetGroupRoleBindingResponseObject, error) {
	b, err := h.svc.SetGroupRoleBinding(ctx, req.Project, req.Group, string(req.Body.Role))
	if err != nil {
		return nil, err
	}
	return apigen.SetGroupRoleBinding200JSONResponse(toGroupRoleBinding(b)), nil
}

func (h *handlers) DeleteGroupRoleBinding(ctx context.Context, req apigen.DeleteGroupRoleBindingRequestObject) (apigen.DeleteGroupRoleBindingResponseObject, error) {
	if err := h.svc.DeleteGroupRoleBinding(ctx, req.Project, req.Group); err != nil {
		return nil, err
	}
	return apigen.DeleteGroupRoleBinding204Response{}, nil
}

// meExtras adds the caller's groups and effective admin role to /me.
func (h *handlers) meExtras(ctx context.Context, out *apigen.Me) error {
	gs, err := h.svc.MyGroups(ctx)
	if err != nil {
		return err
	}
	groups := make([]apigen.Group, len(gs))
	for i, g := range gs {
		groups[i] = toGroup(g)
	}
	out.Groups = &groups
	if p, _ := auth.FromContext(ctx); p != nil {
		out.Admin = &p.Admin
	}
	return nil
}
