package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/api"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
	"github.com/samkirsch10/command-control/internal/worker"
	"github.com/samkirsch10/command-control/internal/workerapi"
	"github.com/samkirsch10/command-control/internal/workergw"
	"github.com/samkirsch10/command-control/pkg/client"
)

func init() { auth.UseFastHashingForTests() }

type env struct {
	t     *testing.T
	srv   *httptest.Server
	store store.Store
	authn *auth.Authenticator
	ring  *secrets.Keyring
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	authn, err := auth.New(st, auth.Options{
		SessionKey: []byte("0123456789abcdef0123456789abcdef"), SessionTTL: time.Hour, SessionMaxAge: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	ring := secrets.EphemeralKeyring()
	svc := service.New(st, ring, nil)
	logs, err := logstore.NewFS(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	hub := logstore.NewHub()
	eng := engine.New(st, ring, logs, hub, nil, nil)
	svc.UseExecution(eng, logs, hub)
	ca, err := pki.LoadOrCreate(ctx, st, ring, "", "")
	if err != nil {
		t.Fatal(err)
	}
	svc.UseWorkers(workergw.New(st, eng, ca, time.Hour, nil), eng)
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc.UseGit(mirrors, service.GitOptions{AllowLocalURLs: true})
	eng.UseSystem(svc, svc.SnapshotRepository)
	w, err := worker.New(config.Worker{Name: "test", Capacity: 2}, slog.New(slog.DiscardHandler), eng.Gateway(workerapi.WorkerInfo{Name: "test", Capabilities: []string{"ssh", "ansible-host", "ansible-container"}}))
	if err != nil {
		t.Fatal(err)
	}
	wctx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() { _ = w.Run(wctx); close(workerDone) }()
	t.Cleanup(func() { stopWorker(); <-workerDone })
	h, err := api.Handler(svc, authn, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(api.BasePath+"/", h)
	srv := httptest.NewServer(authn.Middleware(mux))
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, store: st, authn: authn, ring: ring}
}

// user creates a user and returns an API client authenticated with a fresh token.
func (e *env) user(username string, admin bool) *client.ClientWithResponses {
	e.t.Helper()
	ctx := context.Background()
	if _, err := service.CreateUserUnchecked(ctx, e.store, service.CreateUserInput{Username: username, Password: username + "-password-123", IsAdmin: admin}); err != nil {
		e.t.Fatal(err)
	}
	return e.client(e.tokenFor(username))
}

// tokenFor creates an API token for an existing user.
func (e *env) tokenFor(username string) string {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.store.GetUserByUsername(ctx, username)
	if err != nil {
		e.t.Fatal(err)
	}
	g, _ := auth.GenerateToken()
	if _, err := e.store.CreateAPIToken(ctx, store.NewAPIToken{ID: g.ID, UserID: u.ID, Name: "t-" + g.ID[16:], SecretHash: g.SecretHash}); err != nil {
		e.t.Fatal(err)
	}
	return g.Token
}

func (e *env) client(token string) *client.ClientWithResponses {
	e.t.Helper()
	c, err := client.NewClientWithResponses(e.srv.URL+api.BasePath, client.WithRequestEditorFn(func(ctx context.Context, r *http.Request) error {
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return nil
	}))
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func wantStatus(t *testing.T, resp *http.Response, body []byte, status int, code string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, status, body)
	}
	if code == "" {
		return
	}
	var e struct {
		Error struct{ Code string } `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Error.Code != code {
		t.Fatalf("error code = %q, want %q; body %s", e.Error.Code, code, body)
	}
}

func TestAuthRequired(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	resp, err := e.client("").GetMeWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, resp.HTTPResponse, resp.Body, 401, "unauthenticated")
	if resp.HTTPResponse.Header.Get("WWW-Authenticate") == "" {
		t.Error("missing WWW-Authenticate")
	}
	if resp.JSONDefault == nil {
		t.Fatal("client did not decode the error envelope")
	}

	resp, _ = e.client("cmdctl_bogus").GetMeWithResponse(ctx)
	wantStatus(t, resp.HTTPResponse, resp.Body, 401, "unauthenticated")
	if !strings.Contains(string(resp.Body), "invalid or expired API token") {
		t.Errorf("message = %s", resp.Body)
	}
}

func TestMeAndTokens(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.user("alice", false)

	me, err := alice.GetMeWithResponse(ctx)
	if err != nil || me.JSON200 == nil || me.JSON200.User.Username != "alice" || len(me.JSON200.RoleBindings) != 0 {
		t.Fatalf("GetMe = %+v, %v", me, err)
	}

	// The color scheme preference (D-107).
	if th := me.JSON200.User.Theme; th == nil || *th != client.ThemeSystem {
		t.Fatalf("default theme = %v", th)
	}
	dark := client.ThemeDark
	upd, err := alice.UpdateMeWithResponse(ctx, client.UpdateMeJSONRequestBody{Theme: &dark})
	if err != nil || upd.JSON200 == nil || *upd.JSON200.User.Theme != client.ThemeDark {
		t.Fatalf("UpdateMe = %s, %v", upd.Body, err)
	}
	if again, _ := alice.GetMeWithResponse(ctx); *again.JSON200.User.Theme != client.ThemeDark {
		t.Fatal("the theme didn't stick")
	}
	odd := client.Theme("sepia")
	badTheme, _ := alice.UpdateMeWithResponse(ctx, client.UpdateMeJSONRequestBody{Theme: &odd})
	wantStatus(t, badTheme.HTTPResponse, badTheme.Body, 400, "")

	// The time zone preference (D-116).
	if tz := me.JSON200.User.Timezone; tz == nil || *tz != "UTC" {
		t.Fatalf("default time zone = %v", tz)
	}
	berlin := "Europe/Berlin"
	upd, err = alice.UpdateMeWithResponse(ctx, client.UpdateMeJSONRequestBody{Timezone: &berlin})
	if err != nil || upd.JSON200 == nil || *upd.JSON200.User.Timezone != berlin || *upd.JSON200.User.Theme != client.ThemeDark {
		t.Fatalf("UpdateMe = %s, %v", upd.Body, err)
	}
	for _, bad := range []string{"Mars/Olympus", "Local", ""} {
		badTZ, _ := alice.UpdateMeWithResponse(ctx, client.UpdateMeJSONRequestBody{Timezone: &bad})
		wantStatus(t, badTZ.HTTPResponse, badTZ.Body, 400, "")
	}

	created, err := alice.CreateMyTokenWithResponse(ctx, client.CreateMyTokenJSONRequestBody{Name: "laptop"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("CreateMyToken = %s, %v", created.Body, err)
	}
	if !strings.HasPrefix(created.JSON201.Secret, auth.TokenPrefix) {
		t.Fatalf("secret = %q", created.JSON201.Secret)
	}
	// The new token works.
	viaNew, _ := e.client(created.JSON201.Secret).GetMeWithResponse(ctx)
	wantStatus(t, viaNew.HTTPResponse, viaNew.Body, 200, "")

	list, _ := alice.ListMyTokensWithResponse(ctx)
	if list.JSON200 == nil || len(list.JSON200.Items) != 2 {
		t.Fatalf("ListMyTokens = %s", list.Body)
	}
	if strings.Contains(string(list.Body), "secret") {
		t.Fatalf("token list leaks secrets: %s", list.Body)
	}

	dup, _ := alice.CreateMyTokenWithResponse(ctx, client.CreateMyTokenJSONRequestBody{Name: "laptop"})
	wantStatus(t, dup.HTTPResponse, dup.Body, 409, "token_name_taken")

	del, _ := alice.DeleteMyTokenWithResponse(ctx, created.JSON201.Token.Id)
	wantStatus(t, del.HTTPResponse, del.Body, 204, "")
	revoked, _ := e.client(created.JSON201.Secret).GetMeWithResponse(ctx)
	wantStatus(t, revoked.HTTPResponse, revoked.Body, 401, "unauthenticated")

	bad, _ := alice.ChangeMyPasswordWithResponse(ctx, client.ChangeMyPasswordJSONRequestBody{CurrentPassword: "nope", NewPassword: "another-password"})
	wantStatus(t, bad.HTTPResponse, bad.Body, 400, "validation_failed")
	if !strings.Contains(string(bad.Body), `"field":"current_password"`) {
		t.Errorf("details missing: %s", bad.Body)
	}
	ok, _ := alice.ChangeMyPasswordWithResponse(ctx, client.ChangeMyPasswordJSONRequestBody{CurrentPassword: "alice-password-123", NewPassword: "another-password"})
	wantStatus(t, ok.HTTPResponse, ok.Body, 204, "")
}

func TestUsersAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	alice := e.user("alice", false)

	forbidden, _ := alice.ListUsersWithResponse(ctx, nil)
	wantStatus(t, forbidden.HTTPResponse, forbidden.Body, 403, "forbidden")

	created, err := admin.CreateUserWithResponse(ctx, client.CreateUserJSONRequestBody{Username: "bob", Password: "bob-password-123"})
	if err != nil || created.JSON201 == nil || created.JSON201.Username != "bob" {
		t.Fatalf("CreateUser = %s, %v", created.Body, err)
	}
	invalid, _ := admin.CreateUserWithResponse(ctx, client.CreateUserJSONRequestBody{Username: "Bad Name", Password: "x"})
	wantStatus(t, invalid.HTTPResponse, invalid.Body, 400, "validation_failed")

	limit := 2
	page1, _ := admin.ListUsersWithResponse(ctx, &client.ListUsersParams{Limit: &limit})
	if page1.JSON200 == nil || len(page1.JSON200.Items) != 2 || page1.JSON200.NextCursor == nil {
		t.Fatalf("page 1 = %s", page1.Body)
	}
	page2, _ := admin.ListUsersWithResponse(ctx, &client.ListUsersParams{Limit: &limit, Cursor: page1.JSON200.NextCursor})
	if page2.JSON200 == nil || len(page2.JSON200.Items) != 1 || page2.JSON200.NextCursor != nil {
		t.Fatalf("page 2 = %s", page2.Body)
	}

	me, _ := admin.GetMeWithResponse(ctx)
	no := false
	last, _ := admin.UpdateUserWithResponse(ctx, me.JSON200.User.Id, client.UpdateUserJSONRequestBody{IsAdmin: &no})
	wantStatus(t, last.HTTPResponse, last.Body, 409, "last_admin")

	disabled := true
	dis, _ := admin.UpdateUserWithResponse(ctx, created.JSON201.Id, client.UpdateUserJSONRequestBody{Disabled: &disabled})
	if dis.JSON200 == nil || !dis.JSON200.Disabled {
		t.Fatalf("disable = %s", dis.Body)
	}

	del, _ := admin.DeleteUserWithResponse(ctx, created.JSON201.Id)
	wantStatus(t, del.HTTPResponse, del.Body, 204, "")
	gone, _ := admin.GetUserWithResponse(ctx, created.JSON201.Id)
	wantStatus(t, gone.HTTPResponse, gone.Body, 404, "not_found")
}

func TestProjectsAndRoleBindings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	alice := e.user("alice", false)
	e.user("bob", false)

	created, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"})
	if created.JSON201 == nil {
		t.Fatalf("CreateProject = %s", created.Body)
	}
	hidden, _ := alice.GetProjectWithResponse(ctx, "web")
	wantStatus(t, hidden.HTTPResponse, hidden.Body, 404, "not_found")

	bind, _ := admin.SetRoleBindingWithResponse(ctx, "web", "alice", client.SetRoleBindingJSONRequestBody{Role: client.RoleProjectAdmin})
	if bind.JSON200 == nil || bind.JSON200.Role != client.RoleProjectAdmin || bind.JSON200.Project != "web" {
		t.Fatalf("SetRoleBinding = %s", bind.Body)
	}
	viewer, _ := alice.SetRoleBindingWithResponse(ctx, "web", "bob", client.SetRoleBindingJSONRequestBody{Role: client.RoleViewer})
	wantStatus(t, viewer.HTTPResponse, viewer.Body, 200, "")

	badRole, _ := alice.SetRoleBindingWithResponse(ctx, "web", "bob", client.SetRoleBindingJSONRequestBody{Role: "god"})
	wantStatus(t, badRole.HTTPResponse, badRole.Body, 400, "validation_failed")

	list, _ := alice.ListRoleBindingsWithResponse(ctx, "web")
	if list.JSON200 == nil || len(list.JSON200.Items) != 2 {
		t.Fatalf("ListRoleBindings = %s", list.Body)
	}

	desc := "Web tier"
	upd, _ := alice.UpdateProjectWithResponse(ctx, "web", client.UpdateProjectJSONRequestBody{Description: &desc})
	if upd.JSON200 == nil || upd.JSON200.Description != "Web tier" {
		t.Fatalf("UpdateProject = %s", upd.Body)
	}
	mine, _ := alice.ListProjectsWithResponse(ctx, nil)
	if mine.JSON200 == nil || len(mine.JSON200.Items) != 1 {
		t.Fatalf("ListProjects = %s", mine.Body)
	}

	nope, _ := alice.DeleteProjectWithResponse(ctx, "web")
	wantStatus(t, nope.HTTPResponse, nope.Body, 403, "forbidden")
	gone, _ := admin.DeleteProjectWithResponse(ctx, "web")
	wantStatus(t, gone.HTTPResponse, gone.Body, 204, "")
}

func TestMalformedRequestsAndSpec(t *testing.T) {
	e := newEnv(t)
	e.user("root", true)

	// A token for raw requests.
	ctx := context.Background()
	u, _ := e.store.GetUserByUsername(ctx, "root")
	g, _ := auth.GenerateToken()
	_, _ = e.store.CreateAPIToken(ctx, store.NewAPIToken{ID: g.ID, UserID: u.ID, Name: "raw", SecretHash: g.SecretHash})

	do := func(method, path, body string) (*http.Response, []byte) {
		req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+g.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, b
	}

	resp, body := do("POST", "/api/v1/projects", "{not json")
	wantStatus(t, resp, body, 400, "bad_request")
	resp, body = do("POST", "/api/v1/projects", `{"name":"`+strings.Repeat("x", 2<<20)+`"}`)
	wantStatus(t, resp, body, http.StatusRequestEntityTooLarge, "body_too_large")
	resp, body = do("GET", "/api/v1/nope", "")
	wantStatus(t, resp, body, 404, "not_found")

	resp, body = do("GET", "/api/v1/openapi.json", "")
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"openapi":"3.0.3"`) {
		t.Fatalf("openapi.json = %d %.100s", resp.StatusCode, body)
	}
	resp, body = do("GET", "/api/v1/openapi.yaml", "")
	if resp.StatusCode != 200 || !strings.HasPrefix(string(body), "openapi: 3.0.3") {
		t.Fatalf("openapi.yaml = %d", resp.StatusCode)
	}
}

func TestCredentialsInventoriesAndNodes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.user("root", true)
	if r, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"}); r.JSON201 == nil {
		t.Fatalf("create project: %s", r.Body)
	}

	types, _ := admin.ListCredentialTypesWithResponse(ctx)
	if types.JSON200 == nil || len(types.JSON200.Items) != 6 || types.JSON200.Items[0].Name != "ssh-key" {
		t.Fatalf("credential types = %s", types.Body)
	}

	const secret = "correct-horse-battery-staple"
	created, _ := admin.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{
		Name: "deploy", Type: "ssh-password",
		Fields:  &client.StringMap{"username": "deploy"},
		Secrets: &client.StringMap{"password": secret},
	})
	if created.JSON201 == nil || strings.Join(created.JSON201.SecretsSet, ",") != "password" {
		t.Fatalf("create credential = %s", created.Body)
	}
	got, _ := admin.GetCredentialWithResponse(ctx, "web", "deploy")
	list, _ := admin.ListCredentialsWithResponse(ctx, "web")
	for _, body := range [][]byte{created.Body, got.Body, list.Body} {
		if strings.Contains(string(body), secret) || strings.Contains(string(body), "secret_data") {
			t.Fatalf("secret leaked in response: %s", body)
		}
	}
	bad, _ := admin.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{Name: "x", Type: "ssh-key"})
	wantStatus(t, bad.HTTPResponse, bad.Body, 400, "validation_failed")
	if !strings.Contains(string(bad.Body), `"field":"secrets.private_key"`) {
		t.Errorf("details: %s", bad.Body)
	}

	cred := "deploy"
	inv, _ := admin.CreateInventoryWithResponse(ctx, "web", client.CreateInventoryJSONRequestBody{Name: "prod", DefaultCredential: &cred})
	if inv.JSON201 == nil || inv.JSON201.HostKeyPolicy != client.HostKeyPolicyTofu || deref(inv.JSON201.DefaultCredential) != "deploy" {
		t.Fatalf("create inventory = %s", inv.Body)
	}
	for _, n := range []client.CreateNodeJSONRequestBody{
		{Name: "web-01", Hostname: "10.0.1.11", Tags: &[]string{"web"}, Attributes: &client.StringMap{"env": "prod"}},
		{Name: "web-02", Hostname: "10.0.1.12", Tags: &[]string{"web"}, Attributes: &client.StringMap{"env": "staging"}},
		{Name: "db-01", Hostname: "10.0.2.21", Tags: &[]string{"db"}},
	} {
		if r, _ := admin.CreateNodeWithResponse(ctx, "web", "prod", n); r.JSON201 == nil {
			t.Fatalf("create node: %s", r.Body)
		}
	}
	filter := "tags:web && env=prod"
	nodes, _ := admin.ListNodesWithResponse(ctx, "web", "prod", &client.ListNodesParams{Filter: &filter})
	if nodes.JSON200 == nil || len(nodes.JSON200.Items) != 1 {
		t.Fatalf("filtered nodes = %s", nodes.Body)
	}
	n := nodes.JSON200.Items[0]
	if n.Name != "web-01" || n.Effective.Username != "deploy" || n.Effective.Port != 22 || deref(n.Effective.Credential) != "deploy" || n.Port != nil {
		t.Fatalf("node = %+v", n)
	}
	badFilter := "tags:web &"
	bf, _ := admin.ListNodesWithResponse(ctx, "web", "prod", &client.ListNodesParams{Filter: &badFilter})
	wantStatus(t, bf.HTTPResponse, bf.Body, 400, "validation_failed")
	if !strings.Contains(string(bf.Body), "column 10") {
		t.Errorf("filter error lacks position: %s", bf.Body)
	}

	port := 2222
	upd, _ := admin.UpdateNodeWithResponse(ctx, "web", "prod", "web-01", client.UpdateNodeJSONRequestBody{Port: &port, Tags: &[]string{"web", "canary"}})
	if upd.JSON200 == nil || upd.JSON200.Effective.Port != 2222 || len(upd.JSON200.Tags) != 2 {
		t.Fatalf("update node = %s", upd.Body)
	}

	lim := 2
	p1, _ := admin.ListNodesWithResponse(ctx, "web", "prod", &client.ListNodesParams{Limit: &lim})
	if p1.JSON200 == nil || len(p1.JSON200.Items) != 2 || p1.JSON200.NextCursor == nil {
		t.Fatalf("nodes page 1 = %s", p1.Body)
	}
	p2, _ := admin.ListNodesWithResponse(ctx, "web", "prod", &client.ListNodesParams{Limit: &lim, Cursor: p1.JSON200.NextCursor})
	if p2.JSON200 == nil || len(p2.JSON200.Items) != 1 || p2.JSON200.NextCursor != nil {
		t.Fatalf("nodes page 2 = %s", p2.Body)
	}

	inUse, _ := admin.DeleteCredentialWithResponse(ctx, "web", "deploy")
	wantStatus(t, inUse.HTTPResponse, inUse.Body, 409, "credential_in_use")

	invs, _ := admin.ListInventoriesWithResponse(ctx, "web")
	if invs.JSON200 == nil || len(invs.JSON200.Items) != 1 || invs.JSON200.Items[0].NodeCount != 3 {
		t.Fatalf("inventories = %s", invs.Body)
	}
	del, _ := admin.DeleteInventoryWithResponse(ctx, "web", "prod")
	wantStatus(t, del.HTTPResponse, del.Body, 204, "")
	delCred, _ := admin.DeleteCredentialWithResponse(ctx, "web", "deploy")
	wantStatus(t, delCred.HTTPResponse, delCred.Body, 204, "")
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func TestCredentialTypesAuthAndBodyLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	unauth, err := e.client("").ListCredentialTypesWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, unauth.HTTPResponse, unauth.Body, http.StatusUnauthorized, "unauthenticated")

	admin := e.user("admin", true)
	authed, err := admin.ListCredentialTypesWithResponse(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, authed.HTTPResponse, authed.Body, http.StatusOK, "")

	tok := e.tokenFor("admin")
	oversized := `{"name":"big","description":"` + strings.Repeat("a", (1<<20)+64) + `"}`
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.srv.URL+api.BasePath+"/projects", strings.NewReader(oversized))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	wantStatus(t, resp, body, http.StatusRequestEntityTooLarge, "body_too_large")
}
