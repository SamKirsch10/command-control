package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func mustUser(t *testing.T, s store.Store, username string, admin bool) store.User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), store.NewUser{Username: username, PasswordHash: "hash-" + username, IsAdmin: admin})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", username, err)
	}
	return u
}

func mustProject(t *testing.T, s store.Store, name string) store.Project {
	t.Helper()
	p, err := s.CreateProject(context.Background(), store.NewProject{Name: name})
	if err != nil {
		t.Fatalf("CreateProject(%s): %v", name, err)
	}
	return p
}

func wantErr(t *testing.T, err, target error, what string) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("%s: err = %v, want %v", what, err, target)
	}
}

func testUsers(t *testing.T, s store.Store) {
	ctx := context.Background()

	alice, err := s.CreateUser(ctx, store.NewUser{Username: "alice", DisplayName: "Alice", PasswordHash: "h1", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	if alice.ID == "" || alice.SessionEpoch != 0 || alice.Disabled || alice.LastLoginAt != nil || alice.CreatedAt.IsZero() {
		t.Fatalf("CreateUser returned %+v", alice)
	}
	_, err = s.CreateUser(ctx, store.NewUser{Username: "alice"})
	wantErr(t, err, store.ErrConflict, "duplicate username")

	got, err := s.GetUserByUsername(ctx, "alice")
	if err != nil || got.ID != alice.ID || got.DisplayName != "Alice" || !got.IsAdmin {
		t.Fatalf("GetUserByUsername = %+v, %v", got, err)
	}
	_, err = s.GetUser(ctx, "nope")
	wantErr(t, err, store.ErrNotFound, "GetUser(missing)")

	bob := mustUser(t, s, "bob", false)
	carol := mustUser(t, s, "carol", false)

	// Pagination is by ID (ULIDs, so creation order).
	page1, err := s.ListUsers(ctx, store.Page{Limit: 2})
	if err != nil || len(page1) != 2 || page1[0].ID != alice.ID || page1[1].ID != bob.ID {
		t.Fatalf("ListUsers page 1 = %+v, %v", page1, err)
	}
	page2, err := s.ListUsers(ctx, store.Page{After: page1[1].ID, Limit: 2})
	if err != nil || len(page2) != 1 || page2[0].ID != carol.ID {
		t.Fatalf("ListUsers page 2 = %+v, %v", page2, err)
	}

	bob.DisplayName, bob.IsAdmin, bob.Disabled = "Bobby", true, true
	updated, err := s.UpdateUser(ctx, bob)
	if err != nil || updated.DisplayName != "Bobby" || !updated.IsAdmin || !updated.Disabled {
		t.Fatalf("UpdateUser = %+v, %v", updated, err)
	}
	if n, err := s.CountActiveAdmins(ctx); err != nil || n != 1 {
		t.Fatalf("CountActiveAdmins = %d, %v (disabled admins don't count)", n, err)
	}
	if n, err := s.CountUsers(ctx); err != nil || n != 3 {
		t.Fatalf("CountUsers = %d, %v", n, err)
	}

	if alice.Theme != store.ThemeSystem {
		t.Fatalf("new user's theme = %q", alice.Theme)
	}
	if th, err := s.SetUserTheme(ctx, alice.ID, store.ThemeDark); err != nil || th.Theme != store.ThemeDark {
		t.Fatalf("SetUserTheme = %+v, %v", th, err)
	}
	if got, _ := s.GetUser(ctx, alice.ID); got.Theme != store.ThemeDark {
		t.Fatalf("theme after reload = %q", got.Theme)
	}
	if alice.Timezone != "UTC" {
		t.Fatalf("new user's time zone = %q", alice.Timezone)
	}
	if tz, err := s.SetUserTimezone(ctx, alice.ID, "America/New_York"); err != nil || tz.Timezone != "America/New_York" {
		t.Fatalf("SetUserTimezone = %+v, %v", tz, err)
	}
	if got, _ := s.GetUser(ctx, alice.ID); got.Timezone != "America/New_York" {
		t.Fatalf("time zone after reload = %q", got.Timezone)
	}
	pw, err := s.SetUserPassword(ctx, alice.ID, "h2")
	if err != nil || pw.PasswordHash != "h2" || pw.SessionEpoch != 1 {
		t.Fatalf("SetUserPassword = %+v, %v", pw, err)
	}
	bumped, err := s.BumpSessionEpoch(ctx, alice.ID)
	if err != nil || bumped.SessionEpoch != 2 {
		t.Fatalf("BumpSessionEpoch = %+v, %v", bumped, err)
	}

	at := store.Now()
	if err := s.RecordUserLogin(ctx, alice.ID, at); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetUser(ctx, alice.ID)
	if got.LastLoginAt == nil || !got.LastLoginAt.Equal(at) {
		t.Fatalf("LastLoginAt = %v, want %v", got.LastLoginAt, at)
	}
	wantErr(t, s.RecordUserLogin(ctx, "nope", at), store.ErrNotFound, "RecordUserLogin(missing)")

	if err := s.DeleteUser(ctx, carol.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteUser(ctx, carol.ID), store.ErrNotFound, "DeleteUser twice")
}

func testAPITokens(t *testing.T, s store.Store) {
	ctx := context.Background()
	alice := mustUser(t, s, "alice", false)
	bob := mustUser(t, s, "bob", false)

	exp := store.Now().Add(24 * time.Hour)
	tok, err := s.CreateAPIToken(ctx, store.NewAPIToken{ID: store.NewID(), UserID: alice.ID, Name: "ci", SecretHash: "abc", ExpiresAt: &exp})
	if err != nil {
		t.Fatal(err)
	}
	if tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(exp) || tok.LastUsedAt != nil {
		t.Fatalf("CreateAPIToken = %+v", tok)
	}
	_, err = s.CreateAPIToken(ctx, store.NewAPIToken{ID: store.NewID(), UserID: alice.ID, Name: "ci", SecretHash: "x"})
	wantErr(t, err, store.ErrConflict, "duplicate token name for same user")
	if _, err := s.CreateAPIToken(ctx, store.NewAPIToken{ID: store.NewID(), UserID: bob.ID, Name: "ci", SecretHash: "y"}); err != nil {
		t.Fatalf("same name for another user: %v", err)
	}
	_, err = s.CreateAPIToken(ctx, store.NewAPIToken{ID: store.NewID(), UserID: "nope", Name: "x", SecretHash: "z"})
	wantErr(t, err, store.ErrConflict, "token for missing user")

	used := store.Now()
	if err := s.TouchAPIToken(ctx, tok.ID, used); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAPIToken(ctx, tok.ID)
	if err != nil || got.SecretHash != "abc" || got.LastUsedAt == nil || !got.LastUsedAt.Equal(used) {
		t.Fatalf("GetAPIToken = %+v, %v", got, err)
	}

	list, err := s.ListAPITokens(ctx, alice.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListAPITokens = %+v, %v", list, err)
	}
	wantErr(t, s.DeleteAPIToken(ctx, bob.ID, tok.ID), store.ErrNotFound, "delete another user's token")
	if err := s.DeleteAPIToken(ctx, alice.ID, tok.ID); err != nil {
		t.Fatal(err)
	}

	// Deleting a user cascades to their tokens.
	if err := s.DeleteUser(ctx, bob.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListAPITokens(ctx, bob.ID); len(list) != 0 {
		t.Fatalf("tokens survived user deletion: %+v", list)
	}
}

func testProjects(t *testing.T, s store.Store) {
	ctx := context.Background()
	web, err := s.CreateProject(ctx, store.NewProject{Name: "web", Description: "Web tier"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateProject(ctx, store.NewProject{Name: "web"})
	wantErr(t, err, store.ErrConflict, "duplicate project name")
	db := mustProject(t, s, "db")
	mustProject(t, s, "ops")

	got, err := s.GetProjectByName(ctx, "web")
	if err != nil || got.ID != web.ID || got.Description != "Web tier" {
		t.Fatalf("GetProjectByName = %+v, %v", got, err)
	}
	all, err := s.ListProjects(ctx, store.Page{})
	if err != nil || len(all) != 3 {
		t.Fatalf("ListProjects = %+v, %v", all, err)
	}

	web.Description = "Frontends"
	if u, err := s.UpdateProject(ctx, web); err != nil || u.Description != "Frontends" || u.Name != "web" {
		t.Fatalf("UpdateProject = %+v, %v", u, err)
	}

	u := mustUser(t, s, "dana", false)
	if _, err := s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: db.ID, UserID: u.ID, Role: store.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	mine, err := s.ListProjectsForUser(ctx, u.ID, store.Page{})
	if err != nil || len(mine) != 1 || mine[0].ID != db.ID {
		t.Fatalf("ListProjectsForUser = %+v, %v", mine, err)
	}

	if err := s.DeleteProject(ctx, db.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteProject(ctx, db.ID), store.ErrNotFound, "DeleteProject twice")
	if mine, _ := s.ListProjectsForUser(ctx, u.ID, store.Page{}); len(mine) != 0 {
		t.Fatalf("bindings survived project deletion: %+v", mine)
	}
}

func testRoleBindings(t *testing.T, s store.Store) {
	ctx := context.Background()
	web := mustProject(t, s, "web")
	ops := mustProject(t, s, "ops")
	alice := mustUser(t, s, "alice", false)
	bob := mustUser(t, s, "bob", false)

	b, err := s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: web.ID, UserID: alice.ID, Role: store.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: web.ID, UserID: alice.ID, Role: store.RoleViewer})
	wantErr(t, err, store.ErrConflict, "second binding for same user and project")
	_, err = s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: web.ID, UserID: bob.ID, Role: "superuser"})
	wantErr(t, err, store.ErrConflict, "invalid role")
	_, err = s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: "nope", UserID: bob.ID, Role: store.RoleViewer})
	wantErr(t, err, store.ErrConflict, "binding to missing project")

	mustBind := func(p store.Project, u store.User, role string) {
		if _, err := s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: p.ID, UserID: u.ID, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	mustBind(web, bob, store.RoleOperator)
	mustBind(ops, alice, store.RoleProjectAdmin)

	role, err := s.GetUserProjectRole(ctx, alice.ID, web.ID)
	if err != nil || role != store.RoleEditor {
		t.Fatalf("GetUserProjectRole = %q, %v", role, err)
	}
	_, err = s.GetUserProjectRole(ctx, bob.ID, ops.ID)
	wantErr(t, err, store.ErrNotFound, "role in unbound project")

	byProject, err := s.ListProjectRoleBindings(ctx, web.ID)
	if err != nil || len(byProject) != 2 || byProject[0].Username != "alice" || byProject[1].Username != "bob" || byProject[0].ProjectName != "web" {
		t.Fatalf("ListProjectRoleBindings = %+v, %v", byProject, err)
	}
	byUser, err := s.ListUserRoleBindings(ctx, alice.ID)
	if err != nil || len(byUser) != 2 || byUser[0].ProjectName != "ops" || byUser[1].ProjectName != "web" {
		t.Fatalf("ListUserRoleBindings = %+v, %v", byUser, err)
	}

	got, err := s.GetRoleBinding(ctx, b.ID)
	if err != nil || got.Role != store.RoleEditor || got.ProjectID != web.ID {
		t.Fatalf("GetRoleBinding = %+v, %v", got, err)
	}
	if err := s.DeleteRoleBinding(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.DeleteRoleBinding(ctx, b.ID), store.ErrNotFound, "DeleteRoleBinding twice")

	// Deleting a user cascades to their bindings.
	if err := s.DeleteUser(ctx, bob.ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.ListProjectRoleBindings(ctx, web.ID); len(left) != 0 {
		t.Fatalf("bindings survived user deletion: %+v", left)
	}
}
