package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

// mapErr converts driver errors into store errors. SQLSTATE class 23 is
// "integrity constraint violation" (unique, foreign key, check, ...).
func mapErr(err error, what string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23") {
		return fmt.Errorf("%s: %w: %s", what, store.ErrConflict, pgErr.Message)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func rowsOrNotFound(n int64, err error, what string) error {
	if err != nil {
		return mapErr(err, what)
	}
	if n == 0 {
		return fmt.Errorf("%s: %w", what, store.ErrNotFound)
	}
	return nil
}

func nullTime(t *time.Time) sql.NullTime {
	if t == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *t, Valid: true}
}

func fromNullTime(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

// --- users

func toUser(r gen.User) store.User {
	return store.User{
		ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, PasswordHash: r.PasswordHash,
		IsAdmin: r.IsAdmin, Disabled: r.Disabled, SessionEpoch: r.SessionEpoch,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), LastLoginAt: fromNullTime(r.LastLoginAt),
		OIDCIssuer: r.OidcIssuer.String, OIDCSubject: r.OidcSubject.String, Theme: r.Theme,
		Timezone: r.Timezone,
	}
}

func user(r gen.User, err error, what string) (store.User, error) {
	if err != nil {
		return store.User{}, mapErr(err, what)
	}
	return toUser(r), nil
}

func (q queries) CreateUser(ctx context.Context, u store.NewUser) (store.User, error) {
	now := store.Now()
	r, err := q.q.CreateUser(ctx, gen.CreateUserParams{
		ID: store.NewID(), Username: u.Username, DisplayName: u.DisplayName,
		PasswordHash: u.PasswordHash, IsAdmin: u.IsAdmin, CreatedAt: now, UpdatedAt: now,
	})
	return user(r, err, "create user "+u.Username)
}

func (q queries) GetUser(ctx context.Context, id string) (store.User, error) {
	r, err := q.q.GetUser(ctx, id)
	return user(r, err, "user "+id)
}

func (q queries) GetUserByUsername(ctx context.Context, username string) (store.User, error) {
	r, err := q.q.GetUserByUsername(ctx, username)
	return user(r, err, "user "+username)
}

func (q queries) ListUsers(ctx context.Context, page store.Page) ([]store.User, error) {
	rows, err := q.q.ListUsers(ctx, gen.ListUsersParams{After: page.After, MaxRows: int32(store.NormalizeLimit(page.Limit))})
	if err != nil {
		return nil, mapErr(err, "list users")
	}
	out := make([]store.User, 0, len(rows))
	for _, r := range rows {
		out = append(out, toUser(r))
	}
	return out, nil
}

func (q queries) UpdateUser(ctx context.Context, u store.User) (store.User, error) {
	r, err := q.q.UpdateUser(ctx, gen.UpdateUserParams{
		ID: u.ID, DisplayName: u.DisplayName, IsAdmin: u.IsAdmin, Disabled: u.Disabled, UpdatedAt: store.Now(),
	})
	return user(r, err, "update user "+u.ID)
}

func (q queries) SetUserPassword(ctx context.Context, id, passwordHash string) (store.User, error) {
	r, err := q.q.SetUserPassword(ctx, gen.SetUserPasswordParams{ID: id, PasswordHash: passwordHash, UpdatedAt: store.Now()})
	return user(r, err, "set password for user "+id)
}

func (q queries) SetUserTheme(ctx context.Context, id, theme string) (store.User, error) {
	r, err := q.q.SetUserTheme(ctx, gen.SetUserThemeParams{ID: id, Theme: theme, UpdatedAt: store.Now()})
	return user(r, err, "set theme for user "+id)
}

func (q queries) SetUserTimezone(ctx context.Context, id, timezone string) (store.User, error) {
	r, err := q.q.SetUserTimezone(ctx, gen.SetUserTimezoneParams{ID: id, Timezone: timezone, UpdatedAt: store.Now()})
	return user(r, err, "set time zone for user "+id)
}

func (q queries) BumpSessionEpoch(ctx context.Context, id string) (store.User, error) {
	r, err := q.q.BumpSessionEpoch(ctx, gen.BumpSessionEpochParams{ID: id, UpdatedAt: store.Now()})
	return user(r, err, "revoke sessions for user "+id)
}

func (q queries) RecordUserLogin(ctx context.Context, id string, at time.Time) error {
	n, err := q.q.RecordUserLogin(ctx, gen.RecordUserLoginParams{ID: id, LastLoginAt: nullTime(&at)})
	return rowsOrNotFound(n, err, "record login for user "+id)
}

func (q queries) DeleteUser(ctx context.Context, id string) error {
	n, err := q.q.DeleteUser(ctx, id)
	return rowsOrNotFound(n, err, "delete user "+id)
}

func (q queries) CountUsers(ctx context.Context) (int64, error) {
	n, err := q.q.CountUsers(ctx)
	return n, mapErr(err, "count users")
}

func (q queries) CountActiveAdmins(ctx context.Context) (int64, error) {
	n, err := q.q.CountActiveAdmins(ctx)
	return n, mapErr(err, "count admins")
}

// --- API tokens

func toAPIToken(r gen.ApiToken) store.APIToken {
	return store.APIToken{
		ID: r.ID, UserID: r.UserID, Name: r.Name, SecretHash: r.SecretHash,
		ExpiresAt: fromNullTime(r.ExpiresAt), LastUsedAt: fromNullTime(r.LastUsedAt), CreatedAt: r.CreatedAt.UTC(),
	}
}

func (q queries) CreateAPIToken(ctx context.Context, t store.NewAPIToken) (store.APIToken, error) {
	r, err := q.q.CreateAPIToken(ctx, gen.CreateAPITokenParams{
		ID: t.ID, UserID: t.UserID, Name: t.Name, SecretHash: t.SecretHash,
		ExpiresAt: nullTime(t.ExpiresAt), CreatedAt: store.Now(),
	})
	if err != nil {
		return store.APIToken{}, mapErr(err, "create API token "+t.Name)
	}
	return toAPIToken(r), nil
}

func (q queries) GetAPIToken(ctx context.Context, id string) (store.APIToken, error) {
	r, err := q.q.GetAPIToken(ctx, id)
	if err != nil {
		return store.APIToken{}, mapErr(err, "API token "+id)
	}
	return toAPIToken(r), nil
}

func (q queries) ListAPITokens(ctx context.Context, userID string) ([]store.APIToken, error) {
	rows, err := q.q.ListAPITokens(ctx, userID)
	if err != nil {
		return nil, mapErr(err, "list API tokens")
	}
	out := make([]store.APIToken, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAPIToken(r))
	}
	return out, nil
}

func (q queries) DeleteAPIToken(ctx context.Context, userID, id string) error {
	n, err := q.q.DeleteAPIToken(ctx, gen.DeleteAPITokenParams{ID: id, UserID: userID})
	return rowsOrNotFound(n, err, "delete API token "+id)
}

func (q queries) TouchAPIToken(ctx context.Context, id string, at time.Time) error {
	n, err := q.q.TouchAPIToken(ctx, gen.TouchAPITokenParams{ID: id, LastUsedAt: nullTime(&at)})
	return rowsOrNotFound(n, err, "touch API token "+id)
}

// --- projects

func toProject(r gen.Project) store.Project {
	return store.Project{
		ID: r.ID, Name: r.Name, Description: r.Description, MaxConcurrent: int(r.MaxConcurrent),
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
}

func toProjects(rows []gen.Project) []store.Project {
	out := make([]store.Project, 0, len(rows))
	for _, r := range rows {
		out = append(out, toProject(r))
	}
	return out
}

func (q queries) CreateProject(ctx context.Context, p store.NewProject) (store.Project, error) {
	now := store.Now()
	r, err := q.q.CreateProject(ctx, gen.CreateProjectParams{
		ID: store.NewID(), Name: p.Name, Description: p.Description, MaxConcurrent: int32(p.MaxConcurrent), CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return store.Project{}, mapErr(err, "create project "+p.Name)
	}
	return toProject(r), nil
}

func (q queries) GetProject(ctx context.Context, id string) (store.Project, error) {
	r, err := q.q.GetProject(ctx, id)
	if err != nil {
		return store.Project{}, mapErr(err, "project "+id)
	}
	return toProject(r), nil
}

func (q queries) GetProjectByName(ctx context.Context, name string) (store.Project, error) {
	r, err := q.q.GetProjectByName(ctx, name)
	if err != nil {
		return store.Project{}, mapErr(err, "project "+name)
	}
	return toProject(r), nil
}

func (q queries) ListProjects(ctx context.Context, page store.Page) ([]store.Project, error) {
	rows, err := q.q.ListProjects(ctx, gen.ListProjectsParams{After: page.After, MaxRows: int32(store.NormalizeLimit(page.Limit))})
	if err != nil {
		return nil, mapErr(err, "list projects")
	}
	return toProjects(rows), nil
}

func (q queries) ListProjectsForUser(ctx context.Context, userID string, page store.Page) ([]store.Project, error) {
	rows, err := q.q.ListProjectsForUser(ctx, gen.ListProjectsForUserParams{
		UserID: userID, After: page.After, MaxRows: int32(store.NormalizeLimit(page.Limit)),
	})
	if err != nil {
		return nil, mapErr(err, "list projects for user")
	}
	return toProjects(rows), nil
}

func (q queries) UpdateProject(ctx context.Context, p store.Project) (store.Project, error) {
	r, err := q.q.UpdateProject(ctx, gen.UpdateProjectParams{
		ID: p.ID, Description: p.Description, MaxConcurrent: int32(p.MaxConcurrent), UpdatedAt: store.Now(),
	})
	if err != nil {
		return store.Project{}, mapErr(err, "update project "+p.ID)
	}
	return toProject(r), nil
}

func (q queries) DeleteProject(ctx context.Context, id string) error {
	n, err := q.q.DeleteProject(ctx, id)
	return rowsOrNotFound(n, err, "delete project "+id)
}

// --- role bindings

func toRoleBinding(r gen.RoleBinding) store.RoleBinding {
	return store.RoleBinding{ID: r.ID, ProjectID: r.ProjectID, UserID: r.UserID, Role: r.Role, CreatedAt: r.CreatedAt.UTC()}
}

func (q queries) CreateRoleBinding(ctx context.Context, b store.NewRoleBinding) (store.RoleBinding, error) {
	r, err := q.q.CreateRoleBinding(ctx, gen.CreateRoleBindingParams{
		ID: store.NewID(), ProjectID: b.ProjectID, UserID: b.UserID, Role: b.Role, CreatedAt: store.Now(),
	})
	if err != nil {
		return store.RoleBinding{}, mapErr(err, "create role binding")
	}
	return toRoleBinding(r), nil
}

func (q queries) GetRoleBinding(ctx context.Context, id string) (store.RoleBinding, error) {
	r, err := q.q.GetRoleBinding(ctx, id)
	if err != nil {
		return store.RoleBinding{}, mapErr(err, "role binding "+id)
	}
	return toRoleBinding(r), nil
}

func (q queries) ListProjectRoleBindings(ctx context.Context, projectID string) ([]store.RoleBinding, error) {
	rows, err := q.q.ListProjectRoleBindings(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list role bindings")
	}
	out := make([]store.RoleBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.RoleBinding{
			ID: r.ID, ProjectID: r.ProjectID, UserID: r.UserID, Role: r.Role, CreatedAt: r.CreatedAt.UTC(),
			Username: r.Username, ProjectName: r.ProjectName,
		})
	}
	return out, nil
}

func (q queries) ListUserRoleBindings(ctx context.Context, userID string) ([]store.RoleBinding, error) {
	rows, err := q.q.ListUserRoleBindings(ctx, userID)
	if err != nil {
		return nil, mapErr(err, "list role bindings")
	}
	out := make([]store.RoleBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.RoleBinding{
			ID: r.ID, ProjectID: r.ProjectID, UserID: r.UserID, Role: r.Role, CreatedAt: r.CreatedAt.UTC(),
			Username: r.Username, ProjectName: r.ProjectName,
		})
	}
	return out, nil
}

func (q queries) GetUserProjectRole(ctx context.Context, userID, projectID string) (string, error) {
	roles, err := q.q.ListUserProjectRoles(ctx, gen.ListUserProjectRolesParams{UserID: userID, ProjectID: projectID})
	if err != nil {
		return "", mapErr(err, "role binding")
	}
	if role := store.HighestRole(roles); role != "" {
		return role, nil
	}
	return "", fmt.Errorf("role binding: %w", store.ErrNotFound)
}

func (q queries) DeleteRoleBinding(ctx context.Context, id string) error {
	n, err := q.q.DeleteRoleBinding(ctx, id)
	return rowsOrNotFound(n, err, "delete role binding "+id)
}

// userRow converts a user row for code shared with the sqlite package.
func userRow(r gen.User) (store.User, error) { return toUser(r), nil }
