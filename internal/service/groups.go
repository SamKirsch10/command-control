package service

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// groupNameRe names local groups; OIDC groups keep their claim's names.
var groupNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,62}[a-z0-9])?$`)

// GroupInput creates a local group.
type GroupInput struct {
	Name        string
	Description string
	IsAdmin     bool
}

// GroupUpdate changes a group's non-nil fields.
type GroupUpdate struct {
	Description *string
	IsAdmin     *bool
}

// GroupView is a group with its members and project roles.
type GroupView struct {
	store.Group
	Members  []store.User
	Bindings []store.GroupRoleBinding
}

// groupByRef finds a group by ID, or by name (local groups first).
func (s *Service) groupByRef(ctx context.Context, ref string) (store.Group, error) {
	if g, err := s.store.GetGroup(ctx, ref); err == nil || !errors.Is(err, store.ErrNotFound) {
		return g, err
	}
	for _, src := range []string{store.GroupLocal, store.GroupOIDC} {
		if g, err := s.store.GetGroupByName(ctx, src, ref); err == nil || !errors.Is(err, store.ErrNotFound) {
			return g, err
		}
	}
	return store.Group{}, notFound("group " + ref)
}

// ListGroups lists every group (admin).
func (s *Service) ListGroups(ctx context.Context) ([]store.Group, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	return s.store.ListGroups(ctx)
}

// GetGroup returns a group with its members and project roles (admin).
func (s *Service) GetGroup(ctx context.Context, ref string) (GroupView, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return GroupView{}, err
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return GroupView{}, err
	}
	v := GroupView{Group: g}
	if v.Members, err = s.store.ListGroupMembers(ctx, g.ID); err != nil {
		return GroupView{}, err
	}
	if v.Bindings, err = s.store.ListGroupRoleBindings(ctx, g.ID); err != nil {
		return GroupView{}, err
	}
	v.MemberCount = int64(len(v.Members))
	return v, nil
}

// CreateGroup creates a local group (admin).
func (s *Service) CreateGroup(ctx context.Context, in GroupInput) (store.Group, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Group{}, err
	}
	name := strings.TrimSpace(in.Name)
	var v validator
	v.check(groupNameRe.MatchString(name), "name", "must be 1-64 lowercase letters, digits, '.', '_' or '-'")
	v.check(utf8.RuneCountInString(in.Description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	if err := v.err(); err != nil {
		return store.Group{}, err
	}
	g, err := s.store.CreateGroup(ctx, store.NewGroup{Name: name, Description: strings.TrimSpace(in.Description), Source: store.GroupLocal, IsAdmin: in.IsAdmin})
	if errors.Is(err, store.ErrConflict) {
		return store.Group{}, conflict("group_exists", "group "+name+" already exists")
	}
	if err == nil {
		s.audit(ctx, "group.create", "group", g.Name, nil, map[string]any{"admin": g.IsAdmin})
	}
	return g, err
}

// UpdateGroup changes a group's description or admin role (admin). OIDC
// groups can be changed too; only their membership follows the claim.
func (s *Service) UpdateGroup(ctx context.Context, ref string, in GroupUpdate) (store.Group, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Group{}, err
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return store.Group{}, err
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > maxDescription {
			return store.Group{}, invalid("description", "must be at most %d characters", maxDescription)
		}
		g.Description = strings.TrimSpace(*in.Description)
	}
	if in.IsAdmin != nil {
		g.IsAdmin = *in.IsAdmin
	}
	g, err = s.store.UpdateGroup(ctx, g)
	if err == nil {
		s.audit(ctx, "group.update", "group", g.Name, nil, map[string]any{"admin": g.IsAdmin, "source": g.Source})
	}
	return g, err
}

// DeleteGroup deletes a group and its project roles (admin). An OIDC group
// comes back, without roles, the next time a member signs in.
func (s *Service) DeleteGroup(ctx context.Context, ref string) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return err
	}
	if err := s.store.DeleteGroup(ctx, g.ID); err != nil {
		return err
	}
	s.audit(ctx, "group.delete", "group", g.Name, nil, map[string]any{"source": g.Source})
	return nil
}

func (s *Service) localGroupAndUser(ctx context.Context, ref, username string) (store.Group, store.User, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Group{}, store.User{}, err
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return store.Group{}, store.User{}, err
	}
	if g.Source != store.GroupLocal {
		return store.Group{}, store.User{}, conflict("oidc_group", "group "+g.Name+" comes from single sign-on; its members follow the identity provider")
	}
	u, err := s.store.GetUserByUsername(ctx, auth.NormalizeUsername(username))
	if errors.Is(err, store.ErrNotFound) {
		return store.Group{}, store.User{}, notFound("user " + username)
	}
	return g, u, err
}

// AddGroupMember adds a user to a local group (admin).
func (s *Service) AddGroupMember(ctx context.Context, ref, username string) error {
	g, u, err := s.localGroupAndUser(ctx, ref, username)
	if err != nil {
		return err
	}
	if err := s.store.AddGroupMember(ctx, g.ID, u.ID); err != nil {
		return err
	}
	s.audit(ctx, "group.member_add", "group", g.Name, nil, map[string]any{"user": u.Username})
	return nil
}

// RemoveGroupMember removes a user from a local group (admin).
func (s *Service) RemoveGroupMember(ctx context.Context, ref, username string) error {
	g, u, err := s.localGroupAndUser(ctx, ref, username)
	if err != nil {
		return err
	}
	err = s.store.RemoveGroupMember(ctx, g.ID, u.ID)
	if errors.Is(err, store.ErrNotFound) {
		return notFound(u.Username + " in group " + g.Name)
	}
	if err == nil {
		s.audit(ctx, "group.member_remove", "group", g.Name, nil, map[string]any{"user": u.Username})
	}
	return err
}

// ListGroupRoleBindings lists the groups that have roles in a project.
func (s *Service) ListGroupRoleBindings(ctx context.Context, project string) ([]store.GroupRoleBinding, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	return s.store.ListProjectGroupRoleBindings(ctx, p.ID)
}

// SetGroupRoleBinding gives a group a role in a project, replacing any it
// had (project-admin). The group is named by ID or name.
func (s *Service) SetGroupRoleBinding(ctx context.Context, project, ref, role string) (store.GroupRoleBinding, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRoleBindingsManage)
	if err != nil {
		return store.GroupRoleBinding{}, err
	}
	if !auth.ValidRole(role) {
		return store.GroupRoleBinding{}, invalid("role", "must be one of %s", strings.Join(auth.Roles, ", "))
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return store.GroupRoleBinding{}, err
	}
	b, err := s.store.SetGroupRoleBinding(ctx, p.ID, g.ID, role)
	b.ProjectName, b.GroupName, b.GroupSource = p.Name, g.Name, g.Source
	if err == nil {
		s.audit(ctx, "group_role_binding.set", "group", g.Name, &p, map[string]any{"role": role})
	}
	return b, err
}

// DeleteGroupRoleBinding removes a group's role in a project (project-admin).
func (s *Service) DeleteGroupRoleBinding(ctx context.Context, project, ref string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRoleBindingsManage)
	if err != nil {
		return err
	}
	g, err := s.groupByRef(ctx, ref)
	if err != nil {
		return err
	}
	err = s.store.DeleteGroupRoleBinding(ctx, p.ID, g.ID)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("role binding for group " + g.Name)
	}
	if err == nil {
		s.audit(ctx, "group_role_binding.delete", "group", g.Name, &p, nil)
	}
	return err
}

// MyGroups lists the caller's groups.
func (s *Service) MyGroups(ctx context.Context) ([]store.Group, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListUserGroups(ctx, p.User.ID)
}

// GroupForProject finds a group by source and name for giving it a role in
// a project (project-admin). Names are only unique per source.
func (s *Service) GroupForProject(ctx context.Context, project, source, name string) (store.Group, error) {
	if _, _, err := s.authorizeProject(ctx, project, auth.PermRoleBindingsManage); err != nil {
		return store.Group{}, err
	}
	if source != store.GroupLocal && source != store.GroupOIDC {
		return store.Group{}, invalid("source", "must be %s or %s", store.GroupLocal, store.GroupOIDC)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return store.Group{}, invalid("group", "is required")
	}
	g, err := s.store.GetGroupByName(ctx, source, name)
	if errors.Is(err, store.ErrNotFound) {
		what := "local group "
		if source == store.GroupOIDC {
			what = "single sign-on group "
		}
		return store.Group{}, invalid("group", "no %s%q", what, name)
	}
	return g, err
}
