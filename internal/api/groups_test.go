package api_test

import (
	"context"
	"testing"

	"github.com/samkirsch10/command-control/pkg/client"
)

func TestGroupsAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	alice := e.user("alice", false)

	if r, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"}); r.StatusCode() != 201 {
		t.Fatalf("project: %s", r.Body)
	}
	if r, _ := alice.CreateGroupWithResponse(ctx, client.CreateGroupJSONRequestBody{Name: "ops"}); r.StatusCode() != 403 {
		t.Fatalf("non-admin create: %d", r.StatusCode())
	}
	g, _ := admin.CreateGroupWithResponse(ctx, client.CreateGroupJSONRequestBody{Name: "ops", Description: ptr("Operations")})
	if g.StatusCode() != 201 || g.JSON201.Source != client.GroupSourceLocal {
		t.Fatalf("create: %d %s", g.StatusCode(), g.Body)
	}
	if r, _ := admin.AddGroupMemberWithResponse(ctx, "ops", "alice"); r.StatusCode() != 204 {
		t.Fatalf("add member: %d %s", r.StatusCode(), r.Body)
	}
	if r, _ := admin.SetGroupRoleBindingWithResponse(ctx, "web", g.JSON201.Id, client.SetGroupRoleBindingJSONRequestBody{Role: client.RoleEditor}); r.StatusCode() != 200 ||
		r.JSON200.Group != "ops" {
		t.Fatalf("bind: %d %s", r.StatusCode(), r.Body)
	}

	// alice sees the project through her group, with the group's role.
	me, _ := alice.GetMeWithResponse(ctx)
	if me.JSON200.Groups == nil || len(*me.JSON200.Groups) != 1 || deref(me.JSON200.Admin) {
		t.Fatalf("me = %s", me.Body)
	}
	if r, _ := alice.ListProjectsWithResponse(ctx, &client.ListProjectsParams{}); len(r.JSON200.Items) != 1 {
		t.Fatalf("alice's projects = %s", r.Body)
	}
	if r, _ := alice.CreateJobWithResponse(ctx, "web", client.CreateJobJSONRequestBody{Name: "j",
		Spec: client.JobSpec{Targets: client.JobTargets{Inventory: "none"}, Steps: []client.JobStep{{Command: ptr("true")}}}}); r.StatusCode() != 400 {
		// 400 (no such inventory) means the editor role let her through.
		t.Fatalf("editor through group: %d %s", r.StatusCode(), r.Body)
	}

	d, _ := admin.GetGroupWithResponse(ctx, "ops")
	if d.StatusCode() != 200 || len(d.JSON200.Members) != 1 || len(d.JSON200.RoleBindings) != 1 || d.JSON200.RoleBindings[0].Project != "web" {
		t.Fatalf("detail: %s", d.Body)
	}
	isAdmin := true
	if r, _ := admin.UpdateGroupWithResponse(ctx, "ops", client.UpdateGroupJSONRequestBody{IsAdmin: &isAdmin}); r.StatusCode() != 200 {
		t.Fatalf("update: %s", r.Body)
	}
	if me, _ := alice.GetMeWithResponse(ctx); !deref(me.JSON200.Admin) {
		t.Fatalf("admin through group: %s", me.Body)
	}
	if r, _ := admin.DeleteGroupWithResponse(ctx, "ops"); r.StatusCode() != 204 {
		t.Fatalf("delete: %d", r.StatusCode())
	}
	if r, _ := alice.ListProjectsWithResponse(ctx, &client.ListProjectsParams{}); len(r.JSON200.Items) != 0 {
		t.Fatalf("projects after the group is gone = %s", r.Body)
	}
}
