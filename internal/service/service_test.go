package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

func init() { auth.UseFastHashingForTests() }

type fixture struct {
	t     *testing.T
	store store.Store
	svc   *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, store: s, svc: New(s, secrets.EphemeralKeyring(), nil)}
}

// as returns a context authenticated as the named user, creating it if needed.
func (f *fixture) as(username string, admin bool) context.Context {
	f.t.Helper()
	ctx := context.Background()
	u, err := f.store.GetUserByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		u, err = CreateUserUnchecked(ctx, f.store, CreateUserInput{Username: username, Password: username + "-password-123", IsAdmin: admin})
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return auth.WithPrincipal(ctx, &auth.Principal{User: u, Admin: u.IsAdmin, Method: "session"})
}

func wantKind(t *testing.T, err error, kind Kind) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want kind %d", kind)
	}
	if got := AsError(err).Kind; got != kind {
		t.Fatalf("err = %v (kind %d), want kind %d", err, got, kind)
	}
}

func TestUnauthenticated(t *testing.T) {
	f := newFixture(t)
	_, _, err := f.svc.Me(context.Background())
	wantKind(t, err, KindUnauthenticated)
	_, _, err = f.svc.ListProjects(context.Background(), store.Page{})
	wantKind(t, err, KindUnauthenticated)
}

func TestUserManagement(t *testing.T) {
	f := newFixture(t)
	admin := f.as("root", true)
	alice := f.as("alice", false)

	_, err := f.svc.CreateUser(alice, CreateUserInput{Username: "x", Password: "long-enough-password"})
	wantKind(t, err, KindForbidden)

	u, err := f.svc.CreateUser(admin, CreateUserInput{Username: "  Bob ", DisplayName: " Bob B ", Password: "bob-password-123"})
	if err != nil || u.Username != "bob" || u.DisplayName != "Bob B" {
		t.Fatalf("CreateUser = %+v, %v", u, err)
	}
	_, err = f.svc.CreateUser(admin, CreateUserInput{Username: "bob", Password: "bob-password-123"})
	wantKind(t, err, KindConflict)

	_, err = f.svc.CreateUser(admin, CreateUserInput{Username: "-bad name", Password: "short"})
	wantKind(t, err, KindValidation)
	if d := AsError(err).Details; len(d) != 2 || d[0].Field != "username" || d[1].Field != "password" {
		t.Fatalf("details = %+v", d)
	}

	list, next, err := f.svc.ListUsers(admin, store.Page{Limit: 2})
	if err != nil || len(list) != 2 || next == "" {
		t.Fatalf("ListUsers page 1 = %d users, next %q, %v", len(list), next, err)
	}
	list, next, _ = f.svc.ListUsers(admin, store.Page{After: next, Limit: 2})
	if len(list) != 1 || next != "" {
		t.Fatalf("ListUsers page 2 = %d users, next %q", len(list), next)
	}
	_, _, err = f.svc.ListUsers(alice, store.Page{})
	wantKind(t, err, KindForbidden)

	// Users can read themselves but not others.
	me, _, _ := f.svc.Me(alice)
	if _, err := f.svc.GetUser(alice, me.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.GetUser(alice, u.ID)
	wantKind(t, err, KindForbidden)

	name := "Robert"
	if got, err := f.svc.UpdateUser(admin, u.ID, UpdateUserInput{DisplayName: &name}); err != nil || got.DisplayName != "Robert" {
		t.Fatalf("UpdateUser = %+v, %v", got, err)
	}

	reset, err := f.svc.SetUserPassword(admin, u.ID, "new-bob-password")
	if err != nil || reset.SessionEpoch != 1 {
		t.Fatalf("SetUserPassword = %+v, %v", reset, err)
	}
	if err := f.svc.DeleteUser(admin, u.ID); err != nil {
		t.Fatal(err)
	}
	wantKind(t, f.svc.DeleteUser(admin, u.ID), KindNotFound)
}

func TestLastAdminProtection(t *testing.T) {
	f := newFixture(t)
	root := f.as("root", true)
	rootUser, _, _ := f.svc.Me(root)
	no, yes := false, true

	_, err := f.svc.UpdateUser(root, rootUser.ID, UpdateUserInput{IsAdmin: &no})
	wantKind(t, err, KindConflict)
	_, err = f.svc.UpdateUser(root, rootUser.ID, UpdateUserInput{Disabled: &yes})
	wantKind(t, err, KindConflict)
	wantKind(t, f.svc.DeleteUser(root, rootUser.ID), KindConflict)

	// With a second admin, the first can step down.
	other := f.as("other", true)
	otherUser, _, _ := f.svc.Me(other)
	if _, err := f.svc.UpdateUser(root, rootUser.ID, UpdateUserInput{IsAdmin: &no}); err != nil {
		t.Fatal(err)
	}
	// Now "other" is the last admin and can't be deleted.
	other2 := f.as("third", true)
	if err := f.svc.DeleteUser(other2, otherUser.ID); err != nil {
		t.Fatalf("deleting one of two admins: %v", err)
	}
}

func TestChangePasswordAndTokens(t *testing.T) {
	f := newFixture(t)
	alice := f.as("alice", false)

	_, err := f.svc.ChangePassword(alice, "wrong", "brand-new-password")
	wantKind(t, err, KindValidation)
	_, err = f.svc.ChangePassword(alice, "alice-password-123", "alice-password-123")
	wantKind(t, err, KindValidation)
	u, err := f.svc.ChangePassword(alice, "alice-password-123", "brand-new-password")
	if err != nil || u.SessionEpoch != 1 {
		t.Fatalf("ChangePassword = %+v, %v", u, err)
	}
	if ok, _ := auth.VerifyPassword(u.PasswordHash, "brand-new-password"); !ok {
		t.Fatal("new password not stored")
	}

	exp := time.Now().Add(time.Hour)
	tok, secret, err := f.svc.CreateMyToken(alice, " ci ", &exp)
	if err != nil || tok.Name != "ci" || secret == "" {
		t.Fatalf("CreateMyToken = %+v %q %v", tok, secret, err)
	}
	_, _, err = f.svc.CreateMyToken(alice, "ci", nil)
	wantKind(t, err, KindConflict)
	past := time.Now().Add(-time.Hour)
	_, _, err = f.svc.CreateMyToken(alice, "old", &past)
	wantKind(t, err, KindValidation)
	_, _, err = f.svc.CreateMyToken(alice, "", nil)
	wantKind(t, err, KindValidation)

	bob := f.as("bob", false)
	wantKind(t, f.svc.DeleteMyToken(bob, tok.ID), KindNotFound)
	if list, _ := f.svc.ListMyTokens(alice); len(list) != 1 {
		t.Fatalf("ListMyTokens = %+v", list)
	}
	if err := f.svc.DeleteMyToken(alice, tok.ID); err != nil {
		t.Fatal(err)
	}
}

func TestProjectAuthorization(t *testing.T) {
	f := newFixture(t)
	admin := f.as("root", true)

	if _, err := f.svc.CreateProject(admin, "web", "Web tier"); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.CreateProject(admin, "web", "")
	wantKind(t, err, KindConflict)
	_, err = f.svc.CreateProject(admin, "Not Valid", "")
	wantKind(t, err, KindValidation)
	if _, err := f.svc.CreateProject(admin, "db", ""); err != nil {
		t.Fatal(err)
	}

	pa, viewer, outsider := f.as("pa", false), f.as("vic", false), f.as("olga", false)
	_, err = f.svc.CreateProject(pa, "nope", "")
	wantKind(t, err, KindForbidden)

	if _, err := f.svc.SetRoleBinding(admin, "web", "pa", store.RoleProjectAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetRoleBinding(pa, "web", "VIC", store.RoleViewer); err != nil {
		t.Fatalf("project-admin binding a viewer: %v", err)
	}

	// Visibility: members see their projects; outsiders get not-found.
	if list, _, _ := f.svc.ListProjects(viewer, store.Page{}); len(list) != 1 || list[0].Name != "web" {
		t.Fatalf("viewer's projects = %+v", list)
	}
	if list, _, _ := f.svc.ListProjects(admin, store.Page{}); len(list) != 2 {
		t.Fatalf("admin's projects = %+v", list)
	}
	_, err = f.svc.GetProject(outsider, "web")
	wantKind(t, err, KindNotFound)
	_, err = f.svc.GetProject(viewer, "missing")
	wantKind(t, err, KindNotFound)

	// Viewers can see bindings but not change anything.
	if b, err := f.svc.ListRoleBindings(viewer, "web"); err != nil || len(b) != 2 {
		t.Fatalf("ListRoleBindings = %+v, %v", b, err)
	}
	desc := "changed"
	_, err = f.svc.UpdateProject(viewer, "web", &desc)
	wantKind(t, err, KindForbidden)
	_, err = f.svc.SetRoleBinding(viewer, "web", "olga", store.RoleViewer)
	wantKind(t, err, KindForbidden)
	_, err = f.svc.SetRoleBinding(outsider, "web", "olga", store.RoleViewer)
	wantKind(t, err, KindNotFound)

	if p, err := f.svc.UpdateProject(pa, "web", &desc); err != nil || p.Description != "changed" {
		t.Fatalf("UpdateProject = %+v, %v", p, err)
	}

	// SetRoleBinding replaces an existing role.
	if b, err := f.svc.SetRoleBinding(pa, "web", "vic", store.RoleOperator); err != nil || b.Role != store.RoleOperator || b.Username != "vic" {
		t.Fatalf("replace binding = %+v, %v", b, err)
	}
	_, err = f.svc.SetRoleBinding(pa, "web", "vic", "god")
	wantKind(t, err, KindValidation)
	_, err = f.svc.SetRoleBinding(pa, "web", "nobody", store.RoleViewer)
	wantKind(t, err, KindNotFound)

	if err := f.svc.DeleteRoleBinding(pa, "web", "vic"); err != nil {
		t.Fatal(err)
	}
	wantKind(t, f.svc.DeleteRoleBinding(pa, "web", "vic"), KindNotFound)
	_, err = f.svc.GetProject(viewer, "web")
	wantKind(t, err, KindNotFound)

	wantKind(t, f.svc.DeleteProject(pa, "web"), KindForbidden)
	if err := f.svc.DeleteProject(admin, "web"); err != nil {
		t.Fatal(err)
	}
}

func TestDisableAndDemoteBumpSessionEpoch(t *testing.T) {
	f := newFixture(t)
	root := f.as("root", true)
	aliceCtx := f.as("alice", false)
	aliceUser, _, _ := f.svc.Me(aliceCtx)
	authn, err := auth.New(f.store, auth.Options{
		SessionKey: []byte("0123456789abcdef0123456789abcdef"), SessionTTL: time.Hour, SessionMaxAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := authn.SessionCookie(aliceUser)

	// Disabling bumps session_epoch, so even if re-enabled the old cookie stays dead.
	yes, no := true, false
	u, err := f.svc.UpdateUser(root, aliceUser.ID, UpdateUserInput{Disabled: &yes})
	if err != nil || u.SessionEpoch != aliceUser.SessionEpoch+1 {
		t.Fatalf("disable: %+v, %v", u, err)
	}
	u, err = f.svc.UpdateUser(root, aliceUser.ID, UpdateUserInput{Disabled: &no})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(cookie)
	if p, ck, err := authn.Authenticate(req); p != nil || err != nil || ck == nil || ck.MaxAge >= 0 {
		t.Fatalf("stale cookie accepted after disable+reenable: %+v, %+v, %v", p, ck, err)
	}

	// Demoting an admin also bumps session_epoch.
	if _, err := f.svc.UpdateUser(root, u.ID, UpdateUserInput{IsAdmin: &yes}); err != nil {
		t.Fatal(err)
	}
	u2, err := f.svc.UpdateUser(root, u.ID, UpdateUserInput{IsAdmin: &no})
	if err != nil || u2.SessionEpoch != u.SessionEpoch+1 {
		t.Fatalf("demote: %+v, %v", u2, err)
	}
}

func TestChangePasswordRateLimit(t *testing.T) {
	f := newFixture(t)
	alice := f.as("alice", false)
	for range 10 {
		_, err := f.svc.ChangePassword(alice, "wrong-password", "brand-new-password")
		wantKind(t, err, KindValidation)
	}
	_, err := f.svc.ChangePassword(alice, "alice-password-123", "brand-new-password")
	wantKind(t, err, KindRateLimited)
}
