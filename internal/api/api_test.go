package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/api"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
	"github.com/samkirsch10/command-control/pkg/client"
)

func init() { auth.UseFastHashingForTests() }

type env struct {
	t     *testing.T
	srv   *httptest.Server
	store store.Store
	authn *auth.Authenticator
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
	h, err := api.Handler(service.New(st, nil), authn, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(api.BasePath+"/", h)
	srv := httptest.NewServer(authn.Middleware(mux))
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, store: st, authn: authn}
}

// user creates a user and returns an API client authenticated with a fresh token.
func (e *env) user(username string, admin bool) *client.ClientWithResponses {
	e.t.Helper()
	ctx := context.Background()
	u, err := service.CreateUserUnchecked(ctx, e.store, service.CreateUserInput{Username: username, Password: username + "-password-123", IsAdmin: admin})
	if err != nil {
		e.t.Fatal(err)
	}
	g, _ := auth.GenerateToken()
	if _, err := e.store.CreateAPIToken(ctx, store.NewAPIToken{ID: g.ID, UserID: u.ID, Name: "test", SecretHash: g.SecretHash}); err != nil {
		e.t.Fatal(err)
	}
	return e.client(g.Token)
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

	bind, _ := admin.SetRoleBindingWithResponse(ctx, "web", "alice", client.SetRoleBindingJSONRequestBody{Role: client.ProjectAdmin})
	if bind.JSON200 == nil || bind.JSON200.Role != client.ProjectAdmin || bind.JSON200.Project != "web" {
		t.Fatalf("SetRoleBinding = %s", bind.Body)
	}
	viewer, _ := alice.SetRoleBindingWithResponse(ctx, "web", "bob", client.SetRoleBindingJSONRequestBody{Role: client.Viewer})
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
	wantStatus(t, resp, body, 400, "")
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
