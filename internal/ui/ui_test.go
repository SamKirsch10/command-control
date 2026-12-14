package ui

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
)

func init() { auth.UseFastHashingForTests() }

type env struct {
	t   *testing.T
	srv *httptest.Server
	st  store.Store
	ui  *UI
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
	w, err := worker.New(config.Worker{Name: "test", Capacity: 2, DataDir: t.TempDir()}, slog.New(slog.DiscardHandler), eng.Gateway(workerapi.WorkerInfo{Name: "test", Capabilities: []string{"ssh", "ansible-host", "ansible-container", "actions"}}))
	if err != nil {
		t.Fatal(err)
	}
	wctx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	go func() { _ = w.Run(wctx); close(workerDone) }()
	t.Cleanup(func() { stopWorker(); <-workerDone })
	u, err := New(svc, authn, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(authn.Middleware(u.Handler()))
	t.Cleanup(srv.Close)

	if _, err := service.CreateUserUnchecked(ctx, st, service.CreateUserInput{Username: "alice", DisplayName: "Alice A", Password: "alice-password-123"}); err != nil {
		t.Fatal(err)
	}
	return &env{t: t, srv: srv, st: st, ui: u}
}

// browser returns a client with a cookie jar that does not follow redirects.
func (e *env) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *env) do(c *http.Client, method, path string, form url.Values) (*http.Response, string) {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestLoginFlow(t *testing.T) {
	e := newEnv(t)
	b := e.browser()

	resp, _ := e.do(b, "GET", "/", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?next=%2F" {
		t.Fatalf("anonymous home = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, body := e.do(b, "GET", "/login?next=/", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `name="password"`) {
		t.Fatalf("login page = %d", resp.StatusCode)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}

	resp, body = e.do(b, "POST", "/login", url.Values{"username": {"alice"}, "password": {"wrong"}, "next": {"/"}})
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "Incorrect username or password") || !strings.Contains(body, `value="alice"`) {
		t.Fatalf("bad login = %d", resp.StatusCode)
	}

	resp, _ = e.do(b, "POST", "/login", url.Values{"username": {"Alice"}, "password": {"alice-password-123"}, "next": {"//evil.example/x"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("good login = %d → %q (open redirect must be refused)", resp.StatusCode, resp.Header.Get("Location"))
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			session = c
		}
	}
	if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", session)
	}

	resp, body = e.do(b, "GET", "/", nil)
	if resp.StatusCode != 200 || !strings.Contains(body, "Alice A") || !strings.Contains(body, "any projects yet") {
		t.Fatalf("home = %d\n%s", resp.StatusCode, body)
	}

	resp, _ = e.do(b, "GET", "/login", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("login page while signed in = %d", resp.StatusCode)
	}

	resp, _ = e.do(b, "POST", "/logout", url.Values{})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("logout = %d", resp.StatusCode)
	}
	resp, _ = e.do(b, "GET", "/", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("home after logout = %d", resp.StatusCode)
	}
}

func TestHomeListsProjectsWithRoles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice, _ := e.st.GetUserByUsername(ctx, "alice")
	web, _ := e.st.CreateProject(ctx, store.NewProject{Name: "web", Description: "Web tier"})
	if _, err := e.st.CreateProject(ctx, store.NewProject{Name: "secret-project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateRoleBinding(ctx, store.NewRoleBinding{ProjectID: web.ID, UserID: alice.ID, Role: store.RoleOperator}); err != nil {
		t.Fatal(err)
	}

	b := e.browser()
	e.do(b, "POST", "/login", url.Values{"username": {"alice"}, "password": {"alice-password-123"}})
	_, body := e.do(b, "GET", "/", nil)
	if !strings.Contains(body, "web") || !strings.Contains(body, "operator") || !strings.Contains(body, "Web tier") {
		t.Fatalf("home missing project:\n%s", body)
	}
	if strings.Contains(body, "secret-project") {
		t.Fatal("home shows a project the user has no role in")
	}
}

func TestStaticAndNotFound(t *testing.T) {
	e := newEnv(t)
	b := e.browser()

	resp, _ := e.do(b, "GET", "/static/app.css?v="+e.ui.assetVersion, nil)
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("versioned asset = %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	resp, _ = e.do(b, "GET", "/static/htmx.min.js", nil)
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("unversioned asset = %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	resp, body := e.do(b, "GET", "/nope", nil)
	if resp.StatusCode != 404 || !strings.Contains(body, "Not found") {
		t.Fatalf("404 page = %d", resp.StatusCode)
	}
}

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"":                                "/",
		"/projects/web":                   "/projects/web",
		"/?q=1":                           "/?q=1",
		"/projects/web/jobs?tab=yaml#top": "/projects/web/jobs?tab=yaml#top",
		"//evil.example":                  "/",
		"https://evil.example":            "/",
		"javascript:alert(1)":             "/",
		"/\\evil.example":                 "/",
		"/\t/evil.example":                "/",
		"/\x0b/evil.example":              "/",
		"/\x7f/evil.example":              "/",
		"relative":                        "/",
		"/ok\r\nSet-Cookie":               "/",
	}
	for in, want := range cases {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func withUser(t *testing.T, st store.Store, username string) context.Context {
	t.Helper()
	u, err := st.GetUserByUsername(context.Background(), username)
	if err != nil {
		t.Fatal(err)
	}
	return auth.WithPrincipal(context.Background(), &auth.Principal{User: u, Admin: u.IsAdmin, Method: "session"})
}

func TestUIHardening(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	utcUser := e.signIn("u-utc", store.RoleProjectAdmin, false)
	jstUser := e.signIn("u-jst", store.RoleOperator, false)
	e.do(jstUser, "POST", "/account/timezone", url.Values{"timezone": {"Asia/Tokyo"}})

	proj, err := e.st.GetProjectByName(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := e.st.CreateInventory(ctx, store.NewInventory{
		ProjectID: proj.ID, Name: "ansible-inv", Kind: store.InventoryAnsibleFile, HostKeyPolicy: store.HostKeyTOFU,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateNode(ctx, store.NewNode{InventoryID: inv.ID, Name: "web-01", Hostname: "10.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	execID := store.NewID()
	if _, err := e.st.CreateExecution(ctx, store.NewExecution{
		ID: execID, ProjectID: proj.ID, Kind: store.KindAdhoc, JobName: "ad-hoc", Trigger: "manual",
		Spec: []byte(`{"targets":{"inventory":"ansible-inv"},"steps":[{"command":"echo hi"}]}`),
	}); err != nil {
		t.Fatal(err)
	}

	// Timezone formatting works across users without a per-timezone template cache.
	_, utcTable := e.do(utcUser, "GET", "/projects/web/executions", nil)
	_, jstTable := e.do(jstUser, "GET", "/projects/web/executions", nil)
	if !strings.Contains(utcTable, " UTC</td>") || !strings.Contains(jstTable, " JST</td>") {
		t.Fatalf("executions timezone mismatch:\nUTC=%s\nJST=%s", utcTable, jstTable)
	}
	_, utcSummary := e.do(utcUser, "GET", "/projects/web/executions/"+execID+"/summary", nil)
	_, jstSummary := e.do(jstUser, "GET", "/projects/web/executions/"+execID+"/summary", nil)
	if !strings.Contains(utcSummary, " UTC") || !strings.Contains(jstSummary, " JST") {
		t.Fatalf("summary timezone mismatch:\nUTC=%s\nJST=%s", utcSummary, jstSummary)
	}

	// Unauthenticated htmx request to executionSummary returns 401 + HX-Redirect.
	anon := e.browser()
	req, _ := http.NewRequest("GET", e.srv.URL+"/projects/web/executions/"+execID+"/summary", nil)
	req.Header.Set("HX-Request", "true")
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("HX-Redirect") != "/login" {
		t.Fatalf("unauth htmx summary = %d HX-Redirect=%q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}

	// Raw output sets Cache-Control: no-store.
	txtResp, _ := e.do(utcUser, "GET", "/projects/web/executions/"+execID+"/output.txt", nil)
	if txtResp.StatusCode != http.StatusOK || txtResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("output.txt = %d Cache-Control=%q", txtResp.StatusCode, txtResp.Header.Get("Cache-Control"))
	}

	// nodesPartial keeps non-static inventories read-only (no Edit action link).
	nreq, _ := http.NewRequest("GET", e.srv.URL+"/projects/web/inventories/ansible-inv/nodes", nil)
	nreq.Header.Set("HX-Request", "true")
	nresp, err := utcUser.Do(nreq)
	if err != nil {
		t.Fatal(err)
	}
	defer nresp.Body.Close()
	nbody, _ := io.ReadAll(nresp.Body)
	if nresp.StatusCode != http.StatusOK || !strings.Contains(string(nbody), "web-01") || strings.Contains(string(nbody), "/nodes/web-01/edit") {
		t.Fatalf("nodesPartial non-static = %d\n%s", nresp.StatusCode, nbody)
	}
}
