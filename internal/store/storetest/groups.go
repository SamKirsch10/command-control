package storetest

import (
	"context"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func testGroups(t *testing.T, s store.Store) {
	ctx := context.Background()
	alice := mustUser(t, s, "alice", false)
	bob := mustUser(t, s, "bob", false)
	web := mustProject(t, s, "web")
	db := mustProject(t, s, "db")

	ops, err := s.CreateGroup(ctx, store.NewGroup{Name: "ops", Source: store.GroupLocal, Description: "Operations"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateGroup(ctx, store.NewGroup{Name: "ops", Source: store.GroupLocal})
	wantErr(t, err, store.ErrConflict, "duplicate group")
	// The same name from another source is a different group.
	oidcOps, err := s.CreateGroup(ctx, store.NewGroup{Name: "ops", Source: store.GroupOIDC})
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetGroupByName(ctx, store.GroupOIDC, "ops"); g.ID != oidcOps.ID {
		t.Fatalf("GetGroupByName = %+v", g)
	}

	for range 2 { // idempotent
		if err := s.AddGroupMember(ctx, ops.ID, alice.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddGroupMember(ctx, oidcOps.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.ListGroupMembers(ctx, ops.ID); len(m) != 1 || m[0].Username != "alice" {
		t.Fatalf("members = %+v", m)
	}
	if gs, _ := s.ListGroups(ctx); len(gs) != 2 || gs[0].MemberCount != 1 {
		t.Fatalf("ListGroups = %+v", gs)
	}
	if gs, _ := s.ListUserGroups(ctx, alice.ID); len(gs) != 2 {
		t.Fatalf("ListUserGroups = %+v", gs)
	}

	// Roles: the highest of the user's own and their groups'.
	if _, err := s.GetUserProjectRole(ctx, alice.ID, web.ID); err == nil {
		t.Fatal("alice has a role before any binding")
	}
	if _, err := s.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: web.ID, UserID: alice.ID, Role: store.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGroupRoleBinding(ctx, web.ID, ops.ID, store.RoleOperator); err != nil {
		t.Fatal(err)
	}
	if b, err := s.SetGroupRoleBinding(ctx, web.ID, ops.ID, store.RoleEditor); err != nil || b.Role != store.RoleEditor {
		t.Fatalf("replace binding: %+v %v", b, err)
	}
	if _, err := s.SetGroupRoleBinding(ctx, db.ID, oidcOps.ID, store.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.GetUserProjectRole(ctx, alice.ID, web.ID); r != store.RoleEditor {
		t.Fatalf("alice in web = %q", r)
	}
	if r, _ := s.GetUserProjectRole(ctx, alice.ID, db.ID); r != store.RoleViewer {
		t.Fatalf("alice in db (group only) = %q", r)
	}
	if ps, _ := s.ListProjectsForUser(ctx, alice.ID, store.Page{Limit: 10}); len(ps) != 2 {
		t.Fatalf("alice's projects = %+v", ps)
	}
	if ps, _ := s.ListProjectsForUser(ctx, bob.ID, store.Page{Limit: 10}); len(ps) != 0 {
		t.Fatalf("bob's projects = %+v", ps)
	}
	if bs, _ := s.ListProjectGroupRoleBindings(ctx, web.ID); len(bs) != 1 || bs[0].GroupName != "ops" || bs[0].GroupSource != store.GroupLocal {
		t.Fatalf("project group bindings = %+v", bs)
	}
	if bs, _ := s.ListGroupRoleBindings(ctx, oidcOps.ID); len(bs) != 1 || bs[0].ProjectName != "db" {
		t.Fatalf("group bindings = %+v", bs)
	}

	// Admin groups.
	if ok, _ := s.IsUserGroupAdmin(ctx, alice.ID); ok {
		t.Fatal("admin before any admin group")
	}
	ops.IsAdmin = true
	if ops, err = s.UpdateGroup(ctx, ops); err != nil || !ops.IsAdmin {
		t.Fatalf("UpdateGroup = %+v %v", ops, err)
	}
	if ok, _ := s.IsUserGroupAdmin(ctx, alice.ID); !ok {
		t.Fatal("admin group not seen")
	}
	if err := s.RemoveGroupMember(ctx, ops.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	wantErr(t, s.RemoveGroupMember(ctx, ops.ID, alice.ID), store.ErrNotFound, "remove twice")
	if ok, _ := s.IsUserGroupAdmin(ctx, alice.ID); ok {
		t.Fatal("still admin after leaving the group")
	}

	// OIDC identities.
	if _, err := s.GetUserByOIDC(ctx, "https://idp", "sub-1"); err == nil {
		t.Fatal("found an unlinked identity")
	}
	if err := s.SetUserOIDC(ctx, bob.ID, "https://idp", "sub-1"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.GetUserByOIDC(ctx, "https://idp", "sub-1"); err != nil || u.ID != bob.ID || u.OIDCSubject != "sub-1" {
		t.Fatalf("GetUserByOIDC = %+v %v", u, err)
	}
	wantErr(t, s.SetUserOIDC(ctx, alice.ID, "https://idp", "sub-1"), store.ErrConflict, "identity linked twice")

	// Deleting a group removes its bindings and memberships.
	if err := s.DeleteGroup(ctx, oidcOps.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetUserProjectRole(ctx, alice.ID, db.ID); err == nil {
		t.Fatal("role survived its group")
	}
}
