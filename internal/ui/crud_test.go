package ui

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// signIn creates a user with a role in project "web" (creating it) and
// returns a signed-in browser.
func (e *env) signIn(username, role string, admin bool) *http.Client {
	e.t.Helper()
	ctx := context.Background()
	u, err := service.CreateUserUnchecked(ctx, e.st, service.CreateUserInput{Username: username, Password: username + "-password-123", IsAdmin: admin})
	if err != nil {
		e.t.Fatal(err)
	}
	p, err := e.st.GetProjectByName(ctx, "web")
	if err != nil {
		if p, err = e.st.CreateProject(ctx, store.NewProject{Name: "web"}); err != nil {
			e.t.Fatal(err)
		}
	}
	if role != "" {
		if _, err := e.st.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: p.ID, UserID: u.ID, Role: role}); err != nil {
			e.t.Fatal(err)
		}
	}
	b := e.browser()
	if resp, _ := e.do(b, "POST", "/login", url.Values{"username": {username}, "password": {username + "-password-123"}}); resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("sign in %s: %d", username, resp.StatusCode)
	}
	return b
}

func wantRedirect(t *testing.T, resp *http.Response, body, location string) {
	t.Helper()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != location {
		t.Fatalf("got %d → %q, want redirect to %q\n%s", resp.StatusCode, resp.Header.Get("Location"), location, body)
	}
}

func TestInventoryAndCredentialCRUD(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)

	// The section pages show their "New" buttons to a project-admin.
	_, body := e.do(pa, "GET", "/projects/web/inventories", nil)
	if !strings.Contains(body, "New inventory") || !strings.Contains(body, `href="/projects/web/inventories" aria-current="page"`) {
		t.Fatalf("inventories page:\n%s", body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/credentials", nil); !strings.Contains(body, "New credential") {
		t.Fatalf("credentials page:\n%s", body)
	}

	// Credentials: pick a type, then create.
	_, body = e.do(pa, "GET", "/projects/web/credentials/new", nil)
	if !strings.Contains(body, "?type=ssh-password") {
		t.Fatalf("type picker:\n%s", body)
	}
	resp, body := e.do(pa, "POST", "/projects/web/credentials/new", url.Values{
		"type": {"ssh-password"}, "name": {"deploy"}, "field.username": {"deploy"}, "secret.password": {"hunter2-secret"},
	})
	wantRedirect(t, resp, body, "/projects/web/credentials/deploy")
	_, body = e.do(pa, "GET", "/projects/web/credentials/deploy", nil)
	if strings.Contains(body, "hunter2-secret") || !strings.Contains(body, "Leave blank to keep it") || !strings.Contains(body, `value="deploy"`) {
		t.Fatalf("credential page:\n%s", body)
	}

	// Validation errors re-render the form without echoing secrets.
	resp, body = e.do(pa, "POST", "/projects/web/credentials/new", url.Values{
		"type": {"ssh-key"}, "name": {"bad key"}, "secret.private_key": {"not a key"},
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "Please fix") || strings.Contains(body, "not a key") {
		t.Fatalf("invalid credential: %d\n%s", resp.StatusCode, body)
	}

	// Inventory.
	resp, body = e.do(pa, "POST", "/projects/web/inventories/new", url.Values{
		"name": {"prod"}, "default_port": {"22"}, "host_key_policy": {"tofu"}, "default_credential": {"deploy"},
	})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")

	// Nodes.
	resp, body = e.do(pa, "POST", "/projects/web/inventories/prod/nodes/new", url.Values{"name": {"web-01"}, "hostname": {"10.0.1.11"}, "port": {"abc"}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "must be a number") || !strings.Contains(body, `value="10.0.1.11"`) {
		t.Fatalf("bad port: %d\n%s", resp.StatusCode, body)
	}
	for _, n := range []url.Values{
		{"name": {"web-01"}, "hostname": {"10.0.1.11"}, "tags": {"web, nginx"}, "attributes": {"env=prod\nregion=us-east-1"}},
		{"name": {"web-02"}, "hostname": {"10.0.1.12"}, "tags": {"web"}, "attributes": {"env=staging"}, "username": {"ubuntu"}, "port": {"2222"}},
		{"name": {"db-01"}, "hostname": {"10.0.2.21"}, "tags": {"db"}},
	} {
		resp, body := e.do(pa, "POST", "/projects/web/inventories/prod/nodes/new", n)
		wantRedirect(t, resp, body, "/projects/web/inventories/prod")
	}
	_, body = e.do(pa, "GET", "/projects/web/inventories/prod", nil)
	if !strings.Contains(body, "3 of 3 nodes") || !strings.Contains(body, "env=prod") || !strings.Contains(body, `title="inherited">deploy`) {
		t.Fatalf("inventory page:\n%s", body)
	}

	// The htmx filter returns just the table; plain requests redirect.
	req, _ := http.NewRequest("GET", e.srv.URL+"/projects/web/inventories/prod/nodes?filter="+url.QueryEscape("tags:web && env=prod"), nil)
	req.Header.Set("HX-Request", "true")
	hx, err := pa.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	partial := readBody(t, hx)
	if strings.Contains(partial, "<html") || !strings.Contains(partial, "1 of 3 nodes") || strings.Contains(partial, "web-02") {
		t.Fatalf("filter partial:\n%s", partial)
	}
	req.URL.RawQuery = "filter=" + url.QueryEscape("tags:web &")
	hx, _ = pa.Do(req)
	if partial := readBody(t, hx); !strings.Contains(partial, "Invalid filter: column 10") {
		t.Fatalf("bad filter partial:\n%s", partial)
	}
	resp, _ = e.do(pa, "GET", "/projects/web/inventories/prod/nodes?filter=x", nil)
	wantRedirect(t, resp, "", "/projects/web/inventories/prod?filter=x")

	// Edit a node: clearing the port resets it to the inventory default.
	_, body = e.do(pa, "GET", "/projects/web/inventories/prod/nodes/web-02/edit", nil)
	if !strings.Contains(body, `value="2222"`) || !strings.Contains(body, "env=staging") {
		t.Fatalf("edit form:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/inventories/prod/nodes/web-02/edit", url.Values{
		"hostname": {"web-02.internal"}, "port": {""}, "username": {"ubuntu"}, "tags": {"web canary"}, "attributes": {"env=staging"},
	})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")
	n, err := e.ui.svc.GetNode(e.asUser(t, "pa"), "web", "prod", "web-02")
	if err != nil || n.Port != nil || n.Hostname != "web-02.internal" || strings.Join(n.Tags, ",") != "web,canary" {
		t.Fatalf("updated node = %+v, %v", n, err)
	}

	// Inventory settings.
	resp, body = e.do(pa, "POST", "/projects/web/inventories/prod/edit", url.Values{
		"description": {"Production"}, "default_port": {"2200"}, "host_key_policy": {"strict"}, "default_credential": {""},
	})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")

	// Credential update keeps the secret when the input is blank.
	resp, body = e.do(pa, "POST", "/projects/web/credentials/deploy", url.Values{"description": {"Deploy user"}, "field.username": {"root"}})
	wantRedirect(t, resp, body, "/projects/web/credentials")
	c, _ := e.ui.svc.GetCredential(e.asUser(t, "pa"), "web", "deploy")
	if c.Fields["username"] != "root" || c.Description != "Deploy user" || strings.Join(c.SecretKeys, ",") != "password" {
		t.Fatalf("updated credential = %+v", c)
	}

	// Deleting: confirm page, then POST.
	_, body = e.do(pa, "GET", "/projects/web/inventories/prod/nodes/db-01/delete", nil)
	if !strings.Contains(body, "Remove node db-01?") {
		t.Fatalf("confirm page:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/inventories/prod/nodes/db-01/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")
	resp, body = e.do(pa, "POST", "/projects/web/inventories/prod/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/inventories")
	resp, body = e.do(pa, "POST", "/projects/web/credentials/deploy/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web/credentials")
}

func TestCredentialInUseShowsConflict(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.do(pa, "POST", "/projects/web/credentials/new", url.Values{"type": {"generic"}, "name": {"aws"}, "freeform": {"AWS_KEY=abc"}})
	e.do(pa, "POST", "/projects/web/inventories/new", url.Values{"name": {"prod"}, "default_port": {"22"}, "host_key_policy": {"tofu"}, "default_credential": {"aws"}})
	resp, body := e.do(pa, "POST", "/projects/web/credentials/aws/delete", url.Values{})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "is used by 1 inventory or node") {
		t.Fatalf("delete in-use credential: %d\n%s", resp.StatusCode, body)
	}
	_, body = e.do(pa, "GET", "/projects/web/credentials/aws", nil)
	if strings.Contains(body, "abc") || !strings.Contains(body, "Remove <code>AWS_KEY</code>") {
		t.Fatalf("generic credential page:\n%s", body)
	}
}

func TestViewerIsReadOnly(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.do(pa, "POST", "/projects/web/inventories/new", url.Values{"name": {"prod"}, "default_port": {"22"}, "host_key_policy": {"tofu"}})
	e.do(pa, "POST", "/projects/web/credentials/new", url.Values{"type": {"generic"}, "name": {"aws"}, "freeform": {"AWS_KEY=abc"}})
	viewer := e.signIn("vic", store.RoleViewer, false)

	_, body := e.do(viewer, "GET", "/projects/web/inventories", nil)
	if strings.Contains(body, "New inventory") || !strings.Contains(body, "prod") {
		t.Fatalf("viewer inventories page:\n%s", body)
	}
	if _, body = e.do(viewer, "GET", "/projects/web/credentials", nil); strings.Contains(body, "New credential") || !strings.Contains(body, "aws") {
		t.Fatalf("viewer credentials page:\n%s", body)
	}
	_, body = e.do(viewer, "GET", "/projects/web/inventories/prod", nil)
	if strings.Contains(body, "Add node") {
		t.Fatal("viewer sees Add node")
	}
	_, body = e.do(viewer, "GET", "/projects/web/credentials/aws", nil)
	if strings.Contains(body, "<form method=\"post\" class=\"form\">") || !strings.Contains(body, "Only project admins") {
		t.Fatalf("viewer credential page:\n%s", body)
	}
	for _, path := range []string{"/projects/web/inventories/new", "/projects/web/inventories/prod/edit", "/projects/web/credentials/new"} {
		if resp, _ := e.do(viewer, "GET", path, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("viewer GET %s = %d", path, resp.StatusCode)
		}
	}
	resp, _ := e.do(viewer, "POST", "/projects/web/inventories/new", url.Values{"name": {"x"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("viewer POST create = %d", resp.StatusCode)
	}

	outsider := e.signIn("olga", "", false)
	if resp, _ := e.do(outsider, "GET", "/projects/web", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("outsider project page = %d", resp.StatusCode)
	}
}

func (e *env) asUser(t *testing.T, username string) context.Context {
	t.Helper()
	return withUser(t, e.st, username)
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var b strings.Builder
	if _, err := io.Copy(&b, resp.Body); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestProjectSidebar(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.do(pa, "POST", "/projects/web/inventories/new", url.Values{"name": {"prod"}, "default_port": {"22"}, "host_key_policy": {"tofu"}})
	current := func(path string) string {
		t.Helper()
		resp, body := e.do(pa, "GET", path, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		i := strings.Index(body, `aria-current="page"`)
		if i < 0 {
			t.Fatalf("%s has no current section:\n%s", path, body)
		}
		start := strings.LastIndex(body[:i], `href="`) + len(`href="`)
		return body[start : start+strings.Index(body[start:], `"`)]
	}
	for path, want := range map[string]string{
		"/projects/web":                  "/projects/web",
		"/projects/web/jobs/new":         "/projects/web",
		"/projects/web/run-command":      "/projects/web",
		"/projects/web/executions":       "/projects/web/executions",
		"/projects/web/inventories":      "/projects/web/inventories",
		"/projects/web/inventories/prod": "/projects/web/inventories",
		"/projects/web/credentials/new":  "/projects/web/credentials",
		"/projects/web/repositories/new": "/projects/web/repositories",
		"/projects/web/host-keys":        "/projects/web/host-keys",
		"/projects/web/members":          "/projects/web/members",
	} {
		if got := current(path); got != want {
			t.Errorf("%s: current section %s, want %s", path, got, want)
		}
	}
	_, body := e.do(pa, "GET", "/projects/web/inventories/prod", nil)
	if !strings.Contains(body, `<a href="/projects/web/inventories">Inventories</a>`) {
		t.Error("inventory crumbs lack the section")
	}
	if _, body = e.do(pa, "GET", "/projects/web/members", nil); !strings.Contains(body, "<h1>Members</h1>") || !strings.Contains(body, "pa") {
		t.Fatalf("members page:\n%s", body)
	}
	outsider := e.signIn("out", "", false)
	resp, body := e.do(outsider, "GET", "/projects/web/members", nil)
	if resp.StatusCode != 404 || strings.Contains(body, "project-nav") {
		t.Fatalf("outsider: %d, sidebar shown: %v", resp.StatusCode, strings.Contains(body, "project-nav"))
	}
}

// A node's page shows its settings and attributes in full; JSON values are
// indented and WinRM nodes don't claim the SSH port.
func TestNodePage(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	attrs := "ansible_connection=winrm\nos=windows\n"
	for i := range 9 {
		attrs += fmt.Sprintf("extra_%d=v%d\n", i, i)
	}
	attrs += `disks=[{"name":"C:","size":"64G"}]`
	resp, body := e.do(pa, "POST", "/projects/web/inventories/prod/nodes/new", url.Values{
		"name": {"win-01"}, "hostname": {"10.0.3.5"}, "tags": {"windows"}, "attributes": {attrs},
	})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")

	_, body = e.do(pa, "GET", "/projects/web/inventories/prod", nil)
	if !strings.Contains(body, `href="/projects/web/inventories/prod/nodes/win-01"`) || !strings.Contains(body, "12 attributes</a>") ||
		!strings.Contains(body, "winrm default") {
		t.Fatalf("inventory page:\n%s", body)
	}
	resp, body = e.do(pa, "GET", "/projects/web/inventories/prod/nodes/win-01", nil)
	for _, want := range []string{
		"10.0.3.5", "winrm default", `data-filter-rows="#attribute-rows"`, `data-filter-text="os windows"`,
		"&#34;name&#34;: &#34;C:&#34;,\n", // indented JSON
		`href="/projects/web/inventories/prod?filter=tags%3Awindows"`, `href="/projects/web/inventories/prod/nodes/win-01/edit"`,
	} {
		if resp.StatusCode != 200 || !strings.Contains(body, want) {
			t.Fatalf("node page lacks %q: %d\n%s", want, resp.StatusCode, body)
		}
	}
	if resp, _ = e.do(pa, "GET", "/projects/web/inventories/prod/nodes/nope", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing node: %d", resp.StatusCode)
	}
}
