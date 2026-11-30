package service

import (
	"context"
	"testing"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestSignInOIDC(t *testing.T) {
	f := newFixture(t)
	admin, _, _, _, _ := f.projectWithRoles()
	ctx := context.Background()
	id := auth.OIDCIdentity{Issuer: "https://idp", Subject: "s-1", Username: "Jane.Doe@Example.com", Name: "Jane Doe", Groups: []string{"ops", "devs"}}

	u, err := f.svc.SignInOIDC(ctx, id)
	if err != nil || u.Username != "jane.doe-example.com" || u.DisplayName != "Jane Doe" || u.PasswordHash != "" {
		t.Fatalf("first sign-in = %+v %v", u, err)
	}
	again, err := f.svc.SignInOIDC(ctx, id)
	if err != nil || again.ID != u.ID {
		t.Fatalf("second sign-in = %+v %v", again, err)
	}
	gs, _ := f.store.ListUserGroups(ctx, u.ID)
	if len(gs) != 2 || gs[0].Source != store.GroupOIDC {
		t.Fatalf("groups = %+v", gs)
	}

	// The claim decides membership: leaving "devs" there leaves it here.
	id.Groups = []string{"ops"}
	if _, err := f.svc.SignInOIDC(ctx, id); err != nil {
		t.Fatal(err)
	}
	if gs, _ := f.store.ListUserGroups(ctx, u.ID); len(gs) != 1 || gs[0].Name != "ops" {
		t.Fatalf("after leaving devs: %+v", gs)
	}
	// No groups claim at all leaves memberships alone.
	id.Groups = nil
	if _, err := f.svc.SignInOIDC(ctx, id); err != nil {
		t.Fatal(err)
	}
	if gs, _ := f.store.ListUserGroups(ctx, u.ID); len(gs) != 1 {
		t.Fatalf("without a claim: %+v", gs)
	}

	// A local account with the same username isn't taken over.
	_, err = f.svc.SignInOIDC(ctx, auth.OIDCIdentity{Issuer: "https://idp", Subject: "s-2", Username: "root"})
	if AsError(err).Code != "username_taken" {
		t.Fatalf("takeover: %v", err)
	}

	// Disabled accounts can't sign in.
	disabled := true
	if _, err := f.svc.UpdateUser(admin, u.ID, UpdateUserInput{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.SignInOIDC(ctx, auth.OIDCIdentity{Issuer: "https://idp", Subject: "s-1", Username: "jane"})
	wantKind(t, err, KindForbidden)
}

func TestGroups(t *testing.T) {
	f := newFixture(t)
	admin, pa, editor, _, viewer := f.projectWithRoles()
	ctx := context.Background()
	u, _ := f.store.GetUserByUsername(ctx, "vi") // a viewer in project web

	_, err := f.svc.CreateGroup(pa, GroupInput{Name: "ops"})
	wantKind(t, err, KindForbidden)
	_, err = f.svc.CreateGroup(admin, GroupInput{Name: "Bad Name"})
	wantKind(t, err, KindValidation)
	ops, err := f.svc.CreateGroup(admin, GroupInput{Name: "ops", Description: "Operations"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddGroupMember(admin, "ops", "vi"); err != nil {
		t.Fatal(err)
	}

	// The group's role beats the member's own viewer role.
	_, err = f.svc.SetGroupRoleBinding(editor, "web", "ops", store.RoleEditor)
	wantKind(t, err, KindForbidden)
	if b, err := f.svc.SetGroupRoleBinding(pa, "web", ops.ID, store.RoleEditor); err != nil || b.GroupName != "ops" {
		t.Fatalf("bind: %+v %v", b, err)
	}
	_, access, _ := f.svc.ProjectAccess(viewer, "web")
	if access.Role != store.RoleEditor {
		t.Fatalf("viewer's effective role = %q", access.Role)
	}
	if bs, _ := f.svc.ListGroupRoleBindings(viewer, "web"); len(bs) != 1 {
		t.Fatalf("group bindings = %+v", bs)
	}

	// Admin groups make members global admins (on their next request).
	admins, _ := f.svc.CreateGroup(admin, GroupInput{Name: "admins", IsAdmin: true})
	if err := f.svc.AddGroupMember(admin, admins.Name, "vi"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.store.IsUserGroupAdmin(ctx, u.ID); !ok {
		t.Fatal("not an admin through the group")
	}

	// OIDC groups' membership can't be edited by hand.
	oidcGroup, _ := f.store.CreateGroup(ctx, store.NewGroup{Name: "corp/devs", Source: store.GroupOIDC})
	if err := f.svc.AddGroupMember(admin, oidcGroup.ID, "vi"); AsError(err).Code != "oidc_group" {
		t.Fatalf("editing an OIDC group: %v", err)
	}
	if v, err := f.svc.GetGroup(admin, "corp/devs"); err != nil || v.ID != oidcGroup.ID {
		t.Fatalf("by name: %+v %v", v, err)
	}

	v, err := f.svc.GetGroup(admin, "ops")
	if err != nil || len(v.Members) != 1 || len(v.Bindings) != 1 || v.Bindings[0].ProjectName != "web" {
		t.Fatalf("GetGroup = %+v %v", v, err)
	}
	if err := f.svc.DeleteGroupRoleBinding(pa, "web", "ops"); err != nil {
		t.Fatal(err)
	}
	if _, access, _ := f.svc.ProjectAccess(viewer, "web"); access.Role != store.RoleViewer {
		t.Fatalf("after unbinding: %q", access.Role)
	}
	if err := f.svc.DeleteGroup(admin, "ops"); err != nil {
		t.Fatal(err)
	}
}
