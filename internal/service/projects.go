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

// CreateProject creates a project (admin only). Optional maxConcurrent
// limits active non-system executions in the project (D-033).
func (s *Service) CreateProject(ctx context.Context, name, description string, maxConcurrent ...int) (store.Project, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.Project{}, err
	}
	mc := 0
	if len(maxConcurrent) > 0 {
		mc = maxConcurrent[0]
	}
	name = strings.TrimSpace(name)
	var v validator
	v.check(projectNameRe.MatchString(name), "name",
		"must be 1-63 lowercase letters, digits or '-', starting and ending with a letter or digit")
	v.check(utf8.RuneCountInString(description) <= maxDescription, "description", "must be at most %d characters", maxDescription)
	v.check(mc >= 0, "max_concurrent", "must be zero or positive")
	if err := v.err(); err != nil {
		return store.Project{}, err
	}
	p, err := s.store.CreateProject(ctx, store.NewProject{Name: name, Description: strings.TrimSpace(description), MaxConcurrent: mc})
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

// UpdateProject changes a project's description and/or concurrency limit (project-admin).
func (s *Service) UpdateProject(ctx context.Context, name string, description *string, maxConcurrent ...*int) (store.Project, error) {
	p, _, err := s.authorizeProject(ctx, name, auth.PermProjectEdit)
	if err != nil {
		return store.Project{}, err
	}
	var mc *int
	if len(maxConcurrent) > 0 {
		mc = maxConcurrent[0]
	}
	if description == nil && mc == nil {
		return p, nil
	}
	if description != nil {
		if utf8.RuneCountInString(*description) > maxDescription {
			return store.Project{}, invalid("description", "must be at most %d characters", maxDescription)
		}
		p.Description = strings.TrimSpace(*description)
	}
	if mc != nil {
		if *mc < 0 {
			return store.Project{}, invalid("max_concurrent", "must be zero or positive")
		}
		p.MaxConcurrent = *mc
	}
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
	repos, _ := s.store.ListRepositories(ctx, p.ID)
	execIDs, _ := s.store.ListProjectExecutionIDs(ctx, p.ID)
	if err := s.store.DeleteProject(ctx, p.ID); err != nil {
		return err
	}
	for _, id := range execIDs {
		if s.logs != nil {
			if err := s.logs.Delete(ctx, id); err != nil {
				s.logger.Warn("deleting project execution logs", "project", p.Name, "execution", id, "error", err)
			}
		} else {
			_ = s.store.DeleteLog(ctx, id)
		}
	}
	if s.mirrors != nil {
		for _, r := range repos {
			if err := s.mirrors.Remove(r.ID); err != nil {
				s.logger.Warn("removing project repository mirror", "project", p.Name, "repository", r.Name, "error", err)
			}
		}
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
