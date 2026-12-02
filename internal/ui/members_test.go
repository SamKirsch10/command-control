package ui

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestMembersPage(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	root := e.signIn("root", "", true)
	viewer := e.signIn("vic", store.RoleViewer, false)
	ctx := context.Background()
	p, _ := e.st.GetProjectByName(ctx, "web")
	if _, err := service.CreateUserUnchecked(ctx, e.st, service.CreateUserInput{Username: "bob", Password: "bob-password-123"}); err != nil {
		t.Fatal(err)
	}
	ops, err := e.ui.svc.CreateGroup(e.asUser(t, "root"), service.GroupInput{Name: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	role := func(username string) string {
		t.Helper()
		r, _ := e.st.GetUserProjectRole(ctx, mustUser(t, e, username).ID, p.ID)
		return r
	}

	// A project admin gets the forms, without name suggestions.
	_, body := e.do(pa, "GET", "/projects/web/members", nil)
	if !strings.Contains(body, "Add a person") || !strings.Contains(body, "Add a group") || strings.Contains(body, "<datalist") {
		t.Fatalf("members page:\n%s", body)
	}
	// A global admin also gets suggestions.
	if _, body = e.do(root, "GET", "/projects/web/members", nil); !strings.Contains(body, `<option value="bob">`) || !strings.Contains(body, `<option value="ops" label="local">`) {
		t.Fatalf("admin's members page lacks suggestions:\n%s", body)
	}
	// A viewer sees the list only, and can't post.
	if _, body = e.do(viewer, "GET", "/projects/web/members", nil); strings.Contains(body, "Add a person") || strings.Contains(body, "Remove") {
		t.Fatal("a viewer sees the member forms")
	}
	if resp, _ := e.do(viewer, "POST", "/projects/web/members/users", url.Values{"username": {"bob"}, "role": {"editor"}}); resp.StatusCode != 403 {
		t.Fatalf("viewer adding a member: %d", resp.StatusCode)
	}

	// Add a person: unknown names are a form error that keeps the input.
	resp, body := e.do(pa, "POST", "/projects/web/members/users", url.Values{"username": {"nobody"}, "role": {"operator"}})
	if resp.StatusCode != 400 || !strings.Contains(body, `class="field-error">user nobody`) || !strings.Contains(body, `value="nobody"`) ||
		!strings.Contains(body, `<option value="operator" selected>`) {
		t.Fatalf("unknown user: %d\n%s", resp.StatusCode, body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/members/users", url.Values{"username": {"Bob "}, "role": {"operator"}})
	wantRedirect(t, resp, body, "/projects/web/members")
	if role("bob") != store.RoleOperator {
		t.Fatalf("bob's role = %q", role("bob"))
	}
	resp, body = e.do(pa, "POST", "/projects/web/members/users/bob", url.Values{"role": {"editor"}})
	wantRedirect(t, resp, body, "/projects/web/members")
	if role("bob") != store.RoleEditor {
		t.Fatalf("bob's role after change = %q", role("bob"))
	}
	if resp, _ = e.do(pa, "POST", "/projects/web/members/users/bob", url.Values{"role": {"owner"}}); resp.StatusCode != 400 {
		t.Fatalf("invalid role: %d", resp.StatusCode)
	}

	// Add a group, by kind and name.
	resp, body = e.do(pa, "POST", "/projects/web/members/groups", url.Values{"source": {"oidc"}, "group": {"ops"}, "role": {"viewer"}})
	if resp.StatusCode != 400 || !strings.Contains(body, `no single sign-on group &#34;ops&#34;`) {
		t.Fatalf("wrong kind of group: %d\n%s", resp.StatusCode, body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/members/groups", url.Values{"source": {"local"}, "group": {"ops"}, "role": {"viewer"}})
	wantRedirect(t, resp, body, "/projects/web/members")
	resp, body = e.do(pa, "POST", "/projects/web/members/groups/"+ops.ID, url.Values{"role": {"operator"}})
	wantRedirect(t, resp, body, "/projects/web/members")
	if bs, _ := e.st.ListProjectGroupRoleBindings(ctx, p.ID); len(bs) != 1 || bs[0].Role != store.RoleOperator {
		t.Fatalf("group bindings = %+v", bs)
	}
	_, body = e.do(pa, "GET", "/projects/web/members", nil)
	if !strings.Contains(body, `action="/projects/web/members/groups/`+ops.ID+`"`) {
		t.Fatalf("members page doesn't list the group:\n%s", body)
	}

	// Remove, after confirming.
	if _, body = e.do(pa, "GET", "/projects/web/members/users/bob/remove", nil); !strings.Contains(body, "Remove bob from web?") {
		t.Fatalf("confirm page:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/members/users/bob/remove", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/members")
	if role("bob") != "" {
		t.Fatal("bob still has a role")
	}
	if _, body = e.do(pa, "GET", "/projects/web/members/groups/"+ops.ID+"/remove", nil); !strings.Contains(body, "Remove group ops from web?") {
		t.Fatalf("group confirm page:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/members/groups/"+ops.ID+"/remove", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/members")
	if bs, _ := e.st.ListProjectGroupRoleBindings(ctx, p.ID); len(bs) != 0 {
		t.Fatalf("group bindings after remove = %+v", bs)
	}

	// Removing yourself goes home: the project is gone from view.
	resp, body = e.do(pa, "POST", "/projects/web/members/users/pa/remove", url.Values{})
	wantRedirect(t, resp, body, "/")
}

func mustUser(t *testing.T, e *env, username string) store.User {
	t.Helper()
	u, err := e.st.GetUserByUsername(context.Background(), username)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// Saves on the Members page confirm themselves once (D-109).
func TestMembersFlash(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.signIn("bob", "", false)
	if _, err := e.st.CreateGroup(context.Background(), store.NewGroup{Name: "authentik Admins", Source: store.GroupOIDC}); err != nil {
		t.Fatal(err)
	}
	flashOf := func(body string) string {
		i := strings.Index(body, `<p class="flash" role="status">`)
		if i < 0 {
			return ""
		}
		rest := body[i+len(`<p class="flash" role="status">`):]
		return rest[:strings.Index(rest, "</p>")]
	}
	resp, body := e.do(pa, "POST", "/projects/web/members/groups", url.Values{"source": {"oidc"}, "group": {"authentik Admins"}, "role": {"editor"}})
	wantRedirect(t, resp, body, "/projects/web/members")
	_, body = e.do(pa, "GET", "/projects/web/members", nil)
	if got := flashOf(body); got != "Members of group authentik Admins are now an editor in web." {
		t.Fatalf("flash = %q", got)
	}
	if _, body = e.do(pa, "GET", "/projects/web/members", nil); flashOf(body) != "" {
		t.Fatal("the flash showed twice")
	}
	e.do(pa, "POST", "/projects/web/members/users", url.Values{"username": {"bob"}, "role": {"operator"}})
	if _, body = e.do(pa, "GET", "/projects/web/members", nil); flashOf(body) != "bob is now an operator in web." {
		t.Fatalf("user flash = %q", flashOf(body))
	}
	e.do(pa, "POST", "/projects/web/members/users/bob/remove", url.Values{})
	if _, body = e.do(pa, "GET", "/projects/web/members", nil); flashOf(body) != "Removed bob from web." {
		t.Fatalf("remove flash = %q", flashOf(body))
	}
	// A failed add shows its error and no flash.
	if _, body = e.do(pa, "POST", "/projects/web/members/users", url.Values{"username": {"nobody"}, "role": {"viewer"}}); flashOf(body) != "" {
		t.Fatal("a failed add flashed")
	}
}

func TestDoneMessage(t *testing.T) {
	for title, want := range map[string]string{
		"Delete job Deploy web app?": "Deleted job Deploy web app.",
		"Remove bob from web?":       "Removed bob from web.",
		"Revoke worker dmz-1?":       "Revoked worker dmz-1.",
		"Forget the host key?":       "Forgot the host key.",
		"Something else entirely?":   "",
	} {
		if got := doneMessage(title); got != want {
			t.Errorf("doneMessage(%q) = %q, want %q", title, got, want)
		}
	}
}
