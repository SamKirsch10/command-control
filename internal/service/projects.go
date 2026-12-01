package service

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// ListProjects lists the projects the caller can see: all of them for
// admins, otherwise those they have a role in.
func (s *Service) ListProjects(ctx context.Context, page store.Page) ([]store.Project, string, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, "", err
	}
	var projects []store.Project
	if p.Admin {
		projects, err = s.store.ListProjects(ctx, page)
	} else {
		projects, err = s.store.ListProjectsForUser(ctx, p.User.ID, page)
	}
	if err != nil {
		return nil, "", err
	}
	var last string
	if len(projects) > 0 {
		last = projects[len(projects)-1].ID
	}
	return projects, nextCursor(last, len(projects), page.Limit), nil
}

// CreateProject creates a project (admin only).
func (s *Service) CreateProject(ctx context.Context, name, description string) (store.Project, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Project{}, err
	}
	name = strings.TrimSpace(name)
	var v validator
	v.check(projectNameRe.MatchString(name), "name",
		"must be 1-63 lowercase letters, digits or '-', starting and ending with a letter or digit")
	v.check(utf8.RuneCountInString(description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	if err := v.err(); err != nil {
		return store.Project{}, err
	}
	p, err := s.store.CreateProject(ctx, store.NewProject{Name: name, Description: strings.TrimSpace(description)})
	if errors.Is(err, store.ErrConflict) {
		return store.Project{}, conflict("project_exists", "project "+name+" already exists")
	}
	if err == nil {
		s.audit(ctx, "project.create", "project", p.Name, &p, nil)
	}
	return p, err
}

// GetProject returns a project the caller can view.
func (s *Service) GetProject(ctx context.Context, name string) (store.Project, error) {
	p, _, err := s.authorizeProject(ctx, name, auth.PermProjectView)
	return p, err
}

// UpdateProject changes a project's description (project-admin).
func (s *Service) UpdateProject(ctx context.Context, name string, description *string) (store.Project, error) {
	p, _, err := s.authorizeProject(ctx, name, auth.PermProjectEdit)
	if err != nil {
		return store.Project{}, err
	}
	if description == nil {
		return p, nil
	}
	if utf8.RuneCountInString(*description) > maxDescription {
		return store.Project{}, invalid("description", "must be at most %d characters", maxDescription)
	}
	p.Description = strings.TrimSpace(*description)
	p, err = s.store.UpdateProject(ctx, p)
	if err == nil {
		s.audit(ctx, "project.update", "project", p.Name, &p, nil)
	}
	return p, err
}

// DeleteProject deletes a project and everything in it (admin only).
func (s *Service) DeleteProject(ctx context.Context, name string) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	p, err := s.store.GetProjectByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("project " + name)
	}
	if err != nil {
		return err
	}
	if err := s.store.DeleteProject(ctx, p.ID); err != nil {
		return err
	}
	s.audit(ctx, "project.delete", "project", p.Name, &p, nil)
	return nil
}

// ListRoleBindings lists who has which role in a project (any project member).
func (s *Service) ListRoleBindings(ctx context.Context, project string) ([]store.RoleBinding, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermProjectView)
	if err != nil {
		return nil, err
	}
	return s.store.ListProjectRoleBindings(ctx, p.ID)
}

// SetRoleBinding gives a user a role in a project, replacing any role they
// had there (project-admin).
func (s *Service) SetRoleBinding(ctx context.Context, project, username, role string) (store.RoleBinding, error) {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRoleBindingsManage)
	if err != nil {
		return store.RoleBinding{}, err
	}
	if !auth.ValidRole(role) {
		return store.RoleBinding{}, invalid("role", "must be one of %s", strings.Join(auth.Roles, ", "))
	}
	username = auth.NormalizeUsername(username)

	var out store.RoleBinding
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if errors.Is(err, store.ErrNotFound) {
			return notFound("user " + username)
		}
		if err != nil {
			return err
		}
		if err := deleteBindingFor(ctx, q, p.ID, u.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		out, err = q.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: p.ID, UserID: u.ID, Role: role})
		out.Username, out.ProjectName = u.Username, p.Name
		return err
	})
	if err == nil {
		s.audit(ctx, "role_binding.set", "user", username, &p, map[string]any{"role": role})
	}
	return out, err
}

// DeleteRoleBinding removes a user's role in a project (project-admin).
func (s *Service) DeleteRoleBinding(ctx context.Context, project, username string) error {
	p, _, err := s.authorizeProject(ctx, project, auth.PermRoleBindingsManage)
	if err != nil {
		return err
	}
	username = auth.NormalizeUsername(username)
	err = s.store.WithTx(ctx, func(q store.Queries) error {
		u, err := q.GetUserByUsername(ctx, username)
		if errors.Is(err, store.ErrNotFound) {
			return notFound("user " + username)
		}
		if err != nil {
			return err
		}
		err = deleteBindingFor(ctx, q, p.ID, u.ID)
		if errors.Is(err, store.ErrNotFound) {
			return notFound("role binding for " + username)
		}
		return err
	})
	if err == nil {
		s.audit(ctx, "role_binding.delete", "user", username, &p, nil)
	}
	return err
}

func deleteBindingFor(ctx context.Context, q store.Queries, projectID, userID string) error {
	bindings, err := q.ListProjectRoleBindings(ctx, projectID)
	if err != nil {
		return err
	}
	for _, b := range bindings {
		if b.UserID == userID {
			return q.DeleteRoleBinding(ctx, b.ID)
		}
	}
	return store.ErrNotFound
}
