package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/obs"
	"github.com/samkirsch10/command-control/internal/secrets"
)

func testConfig(t *testing.T) config.Server {
	cfg := config.DefaultServer()
	cfg.DataDir = t.TempDir()
	cfg.HTTP.Listen = "127.0.0.1:0"
	cfg.GRPC.Listen = "127.0.0.1:0"
	return cfg
}

func start(t *testing.T, cfg config.Server) (*Server, func()) {
	t.Helper()
	srv, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler), obs.NewRegistry("test"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	return srv, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not shut down")
		}
		srv.Close()
	}
}

// testTransport doesn't keep connections alive. A pooled client may dial a
// spare connection it never uses, and http.Server.Shutdown waits up to 5s
// for such never-used connections, which would make shutdown timing flaky.
var testTransport = &http.Transport{DisableKeepAlives: true}

var testClient = &http.Client{Transport: testTransport}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := testClient.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestServerEndpoints(t *testing.T) {
	srv, stop := start(t, testConfig(t))
	defer stop()
	base := "http://" + srv.HTTPAddr()

	if code, body := get(t, base+"/healthz"); code != 200 || !strings.Contains(body, `"ok"`) {
		t.Errorf("/healthz = %d %s", code, body)
	}
	if code, body := get(t, base+"/readyz"); code != 200 || !strings.Contains(body, `"migrations":"ok"`) {
		t.Errorf("/readyz = %d %s", code, body)
	}
	if code, body := get(t, base+"/metrics"); code != 200 || !strings.Contains(body, "command_control_build_info") {
		t.Errorf("/metrics = %d", code)
	}
	if code, _ := get(t, base+"/nope"); code != 404 {
		t.Errorf("/nope = %d", code)
	}
	// The API reference is public; only its styles may be inline.
	if code, body := get(t, base+"/api/docs"); code != 200 || !strings.Contains(body, "/static/vendor/scalar/standalone.js") {
		t.Errorf("/api/docs = %d %s", code, body)
	}
	if resp, err := testClient.Get(base + "/api/docs"); err == nil {
		resp.Body.Close()
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || strings.Contains(csp, "script-src 'self' 'unsafe") ||
			!strings.Contains(csp, "script-src 'self';") || !strings.Contains(csp, "connect-src 'self'") {
			t.Errorf("/api/docs CSP = %q", csp)
		}
	}
	if code, _ := get(t, base+"/static/apidocs.js"); code != 200 {
		t.Errorf("/static/apidocs.js = %d", code)
	}
	// Job webhooks need no user; the secret authenticates them.
	resp, err := testClient.Post(base+"/api/v1/hooks/nope", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 404 || !strings.Contains(string(body), "no such webhook") {
		t.Errorf("hook = %d %s", resp.StatusCode, body)
	}
}

func TestSeparateMetricsListener(t *testing.T) {
	cfg := testConfig(t)
	cfg.Metrics.Listen = "127.0.0.1:0"
	srv, stop := start(t, cfg)
	defer stop()

	if srv.MetricsAddr() == "" {
		t.Fatal("MetricsAddr empty")
	}
	if code, _ := get(t, "http://"+srv.MetricsAddr()+"/metrics"); code != 200 {
		t.Errorf("metrics listener /metrics = %d", code)
	}
	if code, _ := get(t, "http://"+srv.HTTPAddr()+"/metrics"); code != 404 {
		t.Errorf("main listener /metrics = %d, want 404", code)
	}
}

func TestPendingMigrationsWithoutAutoMigrate(t *testing.T) {
	cfg := testConfig(t)
	cfg.Database.AutoMigrate = false
	_, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler), obs.NewRegistry("test"))
	if err == nil || !strings.Contains(err.Error(), "pending migrations") {
		t.Fatalf("err = %v, want pending migrations error", err)
	}

	// After an auto-migrating start, a non-migrating start succeeds.
	cfg.Database.AutoMigrate = true
	_, stop := start(t, cfg)
	stop()
	cfg.Database.AutoMigrate = false
	_, stop = start(t, cfg)
	stop()
}

func init() { auth.UseFastHashingForTests() }

func postForm(t *testing.T, url string, form url.Values, header http.Header) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		req.Header[k] = v
	}
	c := &http.Client{Transport: testTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func sessionCookie(resp *http.Response) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

func getWithCookie(t *testing.T, url string, c *http.Cookie) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.AddCookie(c)
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestBootstrapLoginAndSessionAcrossRestart(t *testing.T) {
	cfg := testConfig(t)
	cfg.Auth.BootstrapAdminPassword = "bootstrap-password"

	srv, stop := start(t, cfg)
	base := "http://" + srv.HTTPAddr()
	if code, _ := get(t, base+"/api/v1/me"); code != 401 {
		t.Fatalf("anonymous /api/v1/me = %d", code)
	}
	resp := postForm(t, base+"/login", url.Values{"username": {"admin"}, "password": {"bootstrap-password"}}, nil)
	cookie := sessionCookie(resp)
	if resp.StatusCode != http.StatusSeeOther || cookie == nil {
		t.Fatalf("login = %d, cookie %v", resp.StatusCode, cookie)
	}
	if code, body := getWithCookie(t, base+"/api/v1/me", cookie); code != 200 || !strings.Contains(body, `"is_admin":true`) {
		t.Fatalf("/api/v1/me with session = %d %s", code, body)
	}
	stop()

	// The session key lives in the database, so sessions survive restarts
	// (and are valid on every replica sharing the database).
	cfg.Auth.BootstrapAdminPassword = "" // already bootstrapped; must not matter
	srv, stop = start(t, cfg)
	defer stop()
	if code, _ := getWithCookie(t, "http://"+srv.HTTPAddr()+"/api/v1/me", cookie); code != 200 {
		t.Fatalf("session after restart = %d", code)
	}
}

func TestCrossOriginRequestsRejected(t *testing.T) {
	srv, stop := start(t, testConfig(t))
	defer stop()
	base := "http://" + srv.HTTPAddr()

	cross := http.Header{"Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://evil.example"}}
	if resp := postForm(t, base+"/login", url.Values{"username": {"admin"}}, cross); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site login POST = %d, want 403", resp.StatusCode)
	}
	if resp := postForm(t, base+"/api/v1/projects", url.Values{}, cross); resp.StatusCode != http.StatusForbidden ||
		resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("cross-site API POST = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	same := http.Header{"Sec-Fetch-Site": {"same-origin"}}
	if resp := postForm(t, base+"/login", url.Values{"username": {"admin"}, "password": {"x"}}, same); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("same-origin login POST = %d, want 401 (bad password)", resp.StatusCode)
	}
}

func TestGeneratedAdminPasswordIsLogged(t *testing.T) {
	cfg := testConfig(t)
	newServer := func() string {
		var logs strings.Builder
		srv, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(&logs, nil)), obs.NewRegistry("test"))
		if err != nil {
			t.Fatal(err)
		}
		srv.closeAll()
		return logs.String()
	}

	out := newServer()
	i := strings.Index(out, "password=")
	if i < 0 || !strings.Contains(out, "username=admin") {
		t.Fatalf("no generated password in logs:\n%s", out)
	}
	password := strings.Fields(out[i+len("password="):])[0]

	if again := newServer(); strings.Contains(again, "password=") {
		t.Fatalf("password logged on second start:\n%s", again)
	}

	srv, stop := start(t, cfg)
	defer stop()
	resp := postForm(t, "http://"+srv.HTTPAddr()+"/login", url.Values{"username": {"admin"}, "password": {password}}, nil)
	if resp.StatusCode != http.StatusSeeOther || sessionCookie(resp) == nil {
		t.Fatalf("login with logged password = %d", resp.StatusCode)
	}
}

func TestWrongMasterKeyRefusesToStart(t *testing.T) {
	cfg := testConfig(t)
	_, stop := start(t, cfg) // generates <data_dir>/master.key
	stop()

	key, err := secrets.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Secrets.MasterKey = key
	_, err = New(context.Background(), cfg, slog.New(slog.DiscardHandler), obs.NewRegistry("test"))
	if err == nil || !strings.Contains(err.Error(), "does not match this database") {
		t.Fatalf("start with wrong key: %v", err)
	}
}
