package ui

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func TestUsersAndGroupsPages(t *testing.T) {
	e := newEnv(t)
	root := e.signIn("root", "", true)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	ctx := context.Background()
	user := func(name string) store.User {
		t.Helper()
		u, err := e.st.GetUserByUsername(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	if resp, _ := e.do(pa, "GET", "/admin/users", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin: %d", resp.StatusCode)
	}
	if _, body := e.do(pa, "GET", "/projects/web", nil); strings.Contains(body, "Users &amp; groups") {
		t.Fatal("non-admins see the menu entry")
	}
	_, body := e.do(root, "GET", "/admin/users", nil)
	for _, want := range []string{"<h1>Users &amp; groups</h1>", ">pa</a>", `<span class="tag">you</span>`, "New user", "New local group"} {
		if !strings.Contains(body, want) {
			t.Fatalf("users page lacks %q:\n%s", want, body)
		}
	}

	// Create a user: errors stay on the form; success goes to their page.
	resp, body := e.do(root, "POST", "/admin/users", url.Values{"username": {"dave"}, "display_name": {"Dave"}, "password": {"short"}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `value="dave"`) || !strings.Contains(body, "password") {
		t.Fatalf("short password: %d", resp.StatusCode)
	}
	resp, body = e.do(root, "POST", "/admin/users", url.Values{"username": {"dave"}, "display_name": {"Dave"}, "password": {"dave-password-123"}})
	dave := user("dave")
	wantRedirect(t, resp, body, "/admin/users/"+dave.ID)
	if _, body = e.do(root, "GET", "/admin/users/"+dave.ID, nil); !strings.Contains(body, "Created user dave.") || !strings.Contains(body, "Make global admin") {
		t.Fatalf("dave's page:\n%s", body)
	}

	// Make admin from the list, then disable and enable on their page.
	resp, body = e.do(root, "POST", "/admin/users/"+dave.ID+"/admin", url.Values{"admin": {"1"}, "back": {"list"}})
	wantRedirect(t, resp, body, "/admin/users")
	if !user("dave").IsAdmin {
		t.Fatal("dave isn't an admin")
	}
	if _, body = e.do(root, "GET", "/admin/users", nil); !strings.Contains(body, "dave is now a global admin.") {
		t.Fatal("no confirmation")
	}
	e.do(root, "POST", "/admin/users/"+dave.ID+"/disabled", url.Values{"disabled": {"1"}})
	if !user("dave").Disabled {
		t.Fatal("dave isn't disabled")
	}
	e.do(root, "POST", "/admin/users/"+dave.ID+"/disabled", url.Values{"disabled": {"0"}})
	e.do(root, "POST", "/admin/users/"+dave.ID+"/name", url.Values{"display_name": {"Dave D"}})
	if u := user("dave"); u.Disabled || u.DisplayName != "Dave D" {
		t.Fatalf("dave = %+v", u)
	}
	before := user("dave").SessionEpoch
	resp, body = e.do(root, "POST", "/admin/users/"+dave.ID+"/password", url.Values{"password": {"x"}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short password: %d", resp.StatusCode)
	}
	e.do(root, "POST", "/admin/users/"+dave.ID+"/password", url.Values{"password": {"another-password-1"}})
	if user("dave").SessionEpoch == before {
		t.Fatal("setting a password didn't sign dave out")
	}

	// Your own page has no admin or disable buttons.
	if _, body = e.do(root, "GET", "/admin/users/"+user("root").ID, nil); strings.Contains(body, "Remove global admin") || strings.Contains(body, "Delete this user") {
		t.Fatal("you can demote or delete yourself from your own page")
	}

	// A local admin group makes its members admins.
	resp, body = e.do(root, "POST", "/admin/groups", url.Values{"name": {"platform"}, "description": {"Platform team"}})
	g, err := e.st.GetGroupByName(ctx, store.GroupLocal, "platform")
	if err != nil {
		t.Fatal(err)
	}
	wantRedirect(t, resp, body, "/admin/groups/"+g.ID)
	resp, body = e.do(root, "POST", "/admin/groups/"+g.ID+"/members", url.Values{"username": {"nobody"}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `value="nobody"`) {
		t.Fatalf("unknown member: %d", resp.StatusCode)
	}
	e.do(root, "POST", "/admin/groups/"+g.ID+"/members", url.Values{"username": {"pa"}})
	e.do(root, "POST", "/admin/groups/"+g.ID+"/admin", url.Values{"admin": {"1"}})
	if _, body = e.do(root, "GET", "/admin/groups/"+g.ID, nil); !strings.Contains(body, "admin group") || !strings.Contains(body, ">pa</a>") {
		t.Fatalf("group page:\n%s", body)
	}
	if _, body = e.do(root, "GET", "/admin/users", nil); !strings.Contains(body, "through platform") {
		t.Fatal("the users list doesn't show admin through the group")
	}
	if resp, _ := e.do(pa, "GET", "/admin/users", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("pa, now an admin through the group: %d", resp.StatusCode)
	}
	resp, body = e.do(root, "POST", "/admin/groups/"+g.ID+"/members/pa/remove", url.Values{})
	wantRedirect(t, resp, body, "/admin/groups/"+g.ID)

	// Single sign-on groups' members come from the provider.
	sso, _ := e.st.CreateGroup(ctx, store.NewGroup{Name: "authentik Admins", Source: store.GroupOIDC})
	if _, body = e.do(root, "GET", "/admin/groups/"+sso.ID, nil); strings.Contains(body, "Add member") || !strings.Contains(body, "identity provider decides") {
		t.Fatalf("SSO group page:\n%s", body)
	}

	// Deletes, after confirming.
	if _, body = e.do(root, "GET", "/admin/users/"+dave.ID+"/delete", nil); !strings.Contains(body, "Delete user dave?") {
		t.Fatalf("confirm:\n%s", body)
	}
	resp, body = e.do(root, "POST", "/admin/users/"+dave.ID+"/delete", url.Values{})
	wantRedirect(t, resp, body, "/admin/users")
	if _, err := e.st.GetUserByUsername(ctx, "dave"); err == nil {
		t.Fatal("dave survived")
	}
	resp, body = e.do(root, "POST", "/admin/groups/"+g.ID+"/delete", url.Values{})
	wantRedirect(t, resp, body, "/admin/users#groups")
	if _, body = e.do(root, "GET", "/admin/users", nil); !strings.Contains(body, "Deleted group platform.") {
		t.Fatal("no delete confirmation")
	}
}
