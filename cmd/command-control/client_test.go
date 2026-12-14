package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/pkg/client"
)

// startStandalone runs `standalone` in-process and returns its base URL.
func startStandalone(t *testing.T) string {
	t.Helper()
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	t.Chdir(t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		cmd := newRootCmd()
		cmd.SetArgs([]string{"standalone", "--data-dir", t.TempDir(), "--http-listen", addr, "--grpc-listen", "",
			"--auth-bootstrap-admin-password", "admin-password-123", "--log-level", "error"})
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		done <- cmd.ExecuteContext(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("standalone did not stop")
		}
	})
	base := "http://" + addr
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(base + "/readyz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return base
			}
		}
	}
	t.Fatal("standalone did not become ready")
	return ""
}

func TestClientCommands(t *testing.T) {
	// Output follows the same way from the filesystem and database stores.
	for _, logs := range []string{"filesystem", "db"} {
		t.Run(logs, func(t *testing.T) {
			t.Setenv("COMMAND_CONTROL_LOGS_STORE", logs)
			testClientCommands(t)
		})
	}
}

func testClientCommands(t *testing.T) {
	base := startStandalone(t)
	cfgPath := filepath.Join(t.TempDir(), "cli.yaml")
	t.Setenv(envCLIConfig, cfgPath)
	for _, k := range []string{envServer, envToken, envProject} {
		t.Setenv(k, "")
	}

	if _, err := run(t, "job", "list", "-p", "web"); err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("before login: %v", err)
	}
	if _, err := runWithStdin(t, "wrong-password\n", "login", base, "--username", "admin", "--password-stdin"); err == nil ||
		!strings.Contains(err.Error(), "incorrect") {
		t.Fatalf("bad login: %v", err)
	}
	out, err := runWithStdin(t, "admin-password-123\n", "login", base+"/", "--username", "admin", "--password-stdin")
	if err != nil || !strings.Contains(out, "Logged in to "+base+" as admin") {
		t.Fatalf("login: %v\n%s", err, out)
	}
	if info, _ := os.Stat(cfgPath); info.Mode().Perm() != 0o600 {
		t.Errorf("cli.yaml mode %v", info.Mode().Perm())
	}
	c, _, _ := readCLIConfig()

	// Set up a project, a credential and an SSH target through the API.
	ssh := sshtest.Start(t)
	api, _ := client.NewClientWithResponses(base+"/api/v1", client.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+c.Token)
		return nil
	}))
	ctx := context.Background()
	if r, err := api.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"}); err != nil || r.StatusCode() != 201 {
		t.Fatalf("project: %v %s", err, r.Body)
	}
	if r, err := api.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{Name: "key", Type: "ssh-key",
		Fields: &client.StringMap{"username": "deploy"}, Secrets: &client.StringMap{"private_key": ssh.ClientKey}}); err != nil || r.StatusCode() != 201 {
		t.Fatalf("credential: %v %s", err, r.Body)
	}

	if out, err := run(t, "project", "use", "web"); err != nil || !strings.Contains(out, "Default project: web") {
		t.Fatalf("project use: %v %s", err, out)
	}

	// apply: a dry run with a diff, then for real, then unchanged.
	dir := t.TempDir()
	docs := fmt.Sprintf(`apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab, project: web}
spec:
  default_credential: key
  default_port: %d
  nodes: [{name: web-01, hostname: %s, tags: [web]}]
---
apiVersion: command-control/v1
kind: Job
metadata: {name: hello}
spec:
  options: [{name: who, default: world}]
  targets: {inventory: lab}
  steps: [{id: greet, command: "echo hello ${option.who}"}]
---
apiVersion: command-control/v1
kind: Job
metadata: {name: boom}
spec:
  targets: {inventory: lab}
  steps: [{command: "exit 3"}]
`, ssh.Port, ssh.Host)
	if err := os.WriteFile(filepath.Join(dir, "lab.yaml"), []byte(docs), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, "apply", "-f", dir, "--dry-run", "--diff")
	if err != nil || !strings.Contains(out, "job/hello created (dry run)") || !strings.Contains(out, "  + kind: Job") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if out, _ := run(t, "job", "list"); strings.Contains(out, "hello") {
		t.Fatal("the dry run created a job")
	}
	if out, err = run(t, "apply", "-f", dir); err != nil || !strings.Contains(out, "inventory/lab created") {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if out, err = run(t, "apply", "-f", filepath.Join(dir, "lab.yaml")); err != nil || strings.Count(out, "unchanged") != 3 {
		t.Fatalf("re-apply: %v\n%s", err, out)
	}
	bad := strings.Replace(docs, "inventory: lab}\n  steps: [{command", "inventory: nope}\n  steps: [{command", 1)
	if _, err := runWithStdin(t, bad, "apply", "-f", "-"); err == nil || !strings.Contains(err.Error(), "stdin:17 Job/boom") {
		t.Fatalf("bad apply: %v", err)
	}

	// Readable names (D-104): apply, run and follow a job named with spaces;
	// a re-apply in another case renames it.
	spaced := "apiVersion: command-control/v1\nkind: Job\nmetadata: {name: Say hello (twice)}\n" +
		"spec:\n  targets: {inventory: lab}\n  steps: [{command: echo spaced}]\n"
	if out, err = runWithStdin(t, spaced, "apply", "-f", "-"); err != nil || !strings.Contains(out, "job/Say hello (twice) created") {
		t.Fatalf("apply a spaced name: %v\n%s", err, out)
	}
	if out, err = run(t, "job", "run", "Say hello (twice)", "--follow"); err != nil || !strings.Contains(out, "web-01 | spaced") {
		t.Fatalf("run a spaced name: %v\n%s", err, out)
	}
	if out, err = runWithStdin(t, strings.Replace(spaced, "Say hello", "say hello", 1), "apply", "-f", "-"); err != nil || !strings.Contains(out, "updated") {
		t.Fatalf("re-apply in lowercase: %v\n%s", err, out)
	}

	// Export writes what apply reads.
	if out, err = run(t, "export", "job/hello", "inventory/lab"); err != nil || !strings.Contains(out, "kind: Job") ||
		!strings.Contains(out, "name: hello") || !strings.Contains(out, "kind: Inventory") || strings.Contains(out, "name: boom") {
		t.Fatalf("export: %v\n%s", err, out)
	}
	if out, err = runWithStdin(t, out, "apply", "-f", "-"); err != nil || strings.Count(out, "unchanged") != 2 {
		t.Fatalf("applying the export: %v\n%s", err, out)
	}

	// Run and follow: the output streams with node prefixes; failures exit 2.
	out, err = run(t, "job", "run", "hello", "--opt", "who=cli", "--follow")
	if err != nil || !strings.Contains(out, "web-01 | hello cli") {
		t.Fatalf("run hello: %v\n%s", err, out)
	}
	out, err = run(t, "job", "run", "boom", "-f")
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != exitNotSucceeded || !strings.Contains(ee.msg, "failed") {
		t.Fatalf("run boom: %v\n%s", err, out)
	}
	out, err = run(t, "run", "-i", "lab", "--filter", "tags:web", "--", "echo", "ad-hoc")
	if err != nil || !strings.Contains(out, "web-01 | ad-hoc") {
		t.Fatalf("ad-hoc: %v\n%s", err, out)
	}

	// Lists and logs.
	out, err = run(t, "exec", "list", "-o", "json")
	var execs []client.Execution
	if err != nil || json.Unmarshal([]byte(out), &execs) != nil || len(execs) != 4 {
		t.Fatalf("exec list: %v\n%s", err, out)
	}
	var hello string
	for _, ex := range execs {
		if deref(ex.Job) == "hello" {
			hello = ex.Id
		}
	}
	if out, err = run(t, "exec", "logs", hello); err != nil || !strings.Contains(out, "web-01 | hello cli") {
		t.Fatalf("exec logs: %v\n%s", err, out)
	}
	if out, err = run(t, "exec", "get", hello); err != nil || !strings.Contains(out, "succeeded") || !strings.Contains(out, "who=cli") {
		t.Fatalf("exec get: %v\n%s", err, out)
	}
	if out, err = run(t, "node", "list", "-i", "lab", "--filter", "tags:web"); err != nil || !strings.Contains(out, "web-01") ||
		!strings.Contains(out, strconv.Itoa(ssh.Port)) {
		t.Fatalf("node list: %v\n%s", err, out)
	}
	if out, err = run(t, "job", "list", "-o", "yaml"); err != nil || !strings.Contains(out, "name: boom") {
		t.Fatalf("job list yaml: %v\n%s", err, out)
	}
	if _, err := run(t, "job", "get", "nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing job: %v", err)
	}

	// Logging out deletes the token on the server.
	if out, err = run(t, "logout"); err != nil {
		t.Fatalf("logout: %v %s", err, out)
	}
	if r, _ := api.GetMeWithResponse(ctx); r.StatusCode() != http.StatusUnauthorized {
		t.Fatalf("token still works after logout: %d", r.StatusCode())
	}
}

func runSplit(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), stderr.String(), err
}

func TestCLIReliabilityTLSAndUX(t *testing.T) {
	// 1. Atomic writeCLIConfig preserves 0600 and cleans temp files.
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "cli.yaml")
	if err := writeCLIConfig(cfgPath, cliConfig{Server: "https://cc.example", Token: "tok", CACert: "/tmp/ca.pem"}); err != nil {
		t.Fatalf("writeCLIConfig: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cli.yaml stat = %v, %v", info, err)
	}
	entries, _ := os.ReadDir(cfgDir)
	if len(entries) != 1 || entries[0].Name() != "cli.yaml" {
		t.Fatalf("leftover files in %s: %v", cfgDir, entries)
	}

	// 2. worker token create refuses mismatched master key via Secrets canary.
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	dataDir := t.TempDir()
	if _, err := run(t, "migrate", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "admin", "secrets", "rewrap", "--data-dir", dataDir); err != nil {
		t.Fatal(err)
	}
	wrongKey, err := run(t, "admin", "secrets", "generate-key")
	if err != nil {
		t.Fatal(err)
	}
	wrongFile := filepath.Join(t.TempDir(), "wrong.key")
	if err := os.WriteFile(wrongFile, []byte(wrongKey), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "worker", "token", "create", "--data-dir", dataDir, "--secrets-master-key-file", wrongFile); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("worker token create with wrong key: %v", err)
	}

	// 3. Mock TLS server for custom CA, checkJSON 200 HTML guard, pagination,
	// SSE >10 disconnects reconnect, repo sync -o json, and run/job -f -o json.
	savedRetryBase := streamRetryBase
	streamRetryBase = time.Millisecond
	t.Cleanup(func() { streamRetryBase = savedRetryBase })

	var streamAttempts atomic.Int32
	var ts *httptest.Server
	ts = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			if r.Header.Get("X-Proxy-HTML") != "" || strings.Contains(r.URL.RawQuery, "html") {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("<html>login page</html>"))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"role_bindings":[],"user":{"id":"u1","username":"alice","display_name":"Alice","is_admin":true,"disabled":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}}`))
		case "/api/v1/projects":
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("cursor") == "p2" {
				_, _ = w.Write([]byte(`{"items":[{"id":"2","name":"beta","description":"B","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":"1","name":"alpha","description":"A","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}],"next_cursor":"p2"}`))
		case "/api/v1/projects/alpha/repositories/infra/sync":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"s1","repository_id":"r1","status":"failed","commit":"deadbeef","error":"boom","started_at":"2026-01-01T00:00:00Z"}`))
		case "/api/v1/projects/alpha/jobs/deploy/run", "/api/v1/projects/alpha/adhoc":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"ex1","project":"alpha","kind":"adhoc","status":"queued","trigger":"manual","triggered_by":"alice","queued_at":"2026-01-01T00:00:00Z","nodes":[],"spec":{"targets":{"inventory":"inv"},"steps":[{"command":"echo hi"}]}}`))
		case "/api/v1/projects/alpha/executions/ex1":
			w.Header().Set("Content-Type", "application/json")
			st := "queued"
			if streamAttempts.Load() >= 12 {
				st = "failed"
			}
			fmt.Fprintf(w, `{"id":"ex1","project":"alpha","kind":"adhoc","status":%q,"trigger":"manual","triggered_by":"alice","queued_at":"2026-01-01T00:00:00Z","nodes":[],"spec":{"targets":{"inventory":"inv"},"steps":[{"command":"echo hi"}]}}`, st)
		case "/api/v1/projects/alpha/executions/ex1/output/stream":
			n := streamAttempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if n == 1 {
				fmt.Fprint(w, "id: 1\nevent: output\ndata: {\"seq\":1,\"time\":\"2026-01-01T00:00:00Z\",\"stream\":\"stdout\",\"node\":\"n1\",\"step\":0,\"data\":\"hello line\\n\"}\n\n")
			}
			// Simulate proxy idle timeout (>10 total reconnects) before emitting terminal status.
			if n >= 12 {
				fmt.Fprint(w, "event: status\ndata: failed\n\n")
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	cliCfg := filepath.Join(t.TempDir(), "cli.yaml")
	t.Setenv(envCLIConfig, cliCfg)
	t.Setenv(envServer, "")
	t.Setenv(envToken, "")
	t.Setenv(envProject, "")
	t.Setenv(envCACert, "")

	// Without CA, TLS fails; with --ca-cert, login works and persists ca_cert.
	if _, err := runWithStdin(t, "cmdctl_1_secret\n", "login", ts.URL, "--token-stdin"); err == nil {
		t.Fatal("expected TLS failure without --ca-cert")
	}
	if out, err := runWithStdin(t, "cmdctl_1_secret\n", "login", ts.URL, "--token-stdin", "--ca-cert", caPath, "-p", "alpha"); err != nil || !strings.Contains(out, "alice") {
		t.Fatalf("login with --ca-cert: %v\n%s", err, out)
	}
	savedCfg, _, err := readCLIConfig()
	if err != nil || savedCfg.CACert != caPath {
		t.Fatalf("saved ca_cert = %q, err = %v", savedCfg.CACert, err)
	}

	// check() rejects 200 non-JSON responses instead of panicking on nil JSON200.
	t.Setenv(envServer, ts.URL)
	t.Setenv(envToken, "cmdctl_1_secret")
	hc, err := newHTTPClient(5*time.Second, caPath)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := hc.Get(ts.URL + "/api/v1/me?html=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if err := check(&client.GetMeResponse{HTTPResponse: resp, Body: []byte("<html>")}, []byte("<html>"), nil); err == nil || !strings.Contains(err.Error(), "expected JSON body") {
		t.Fatalf("check 200 HTML = %v", err)
	}

	// project list follows NextCursor across pages using stored ca_cert.
	projOut, err := run(t, "project", "list", "-o", "json")
	if err != nil || !strings.Contains(projOut, `"alpha"`) || !strings.Contains(projOut, `"beta"`) {
		t.Fatalf("project list pagination: %v\n%s", err, projOut)
	}

	// repo sync -o json renders JSON to stdout and exits 1 when failed.
	syncOut, syncErrOut, syncErr := runSplit(t, "", "repo", "sync", "infra", "-o", "json")
	var ee *exitError
	if !errors.As(syncErr, &ee) || ee.code != 1 || syncErrOut != "" {
		t.Fatalf("repo sync -o json err=%v stderr=%q", syncErr, syncErrOut)
	}
	var syncDoc map[string]any
	if err := json.Unmarshal([]byte(syncOut), &syncDoc); err != nil || syncDoc["status"] != "failed" {
		t.Fatalf("repo sync stdout invalid json: %v\n%s", err, syncOut)
	}

	// job run -f -o json survives >10 proxy disconnects, logs to stderr, writes valid JSON to stdout, and exits 2 on failure.
	streamAttempts.Store(0)
	runOut, runErrOut, runErr := runSplit(t, "", "job", "run", "deploy", "-f", "-o", "json")
	if !errors.As(runErr, &ee) || ee.code != exitNotSucceeded {
		t.Fatalf("job run -f -o json err=%v, want exitNotSucceeded", runErr)
	}
	if !strings.Contains(runErrOut, "n1 | hello line") {
		t.Fatalf("expected live log line on stderr, got %q", runErrOut)
	}
	var finalEx client.Execution
	if err := json.Unmarshal([]byte(runOut), &finalEx); err != nil || finalEx.Status != client.ExecutionStatusFailed {
		t.Fatalf("stdout must be valid JSON Execution: err=%v\n%s", err, runOut)
	}

	// adhoc run (follows by default) with -o json + COMMAND_CONTROL_CA_CERT keeps stdout valid JSON too.
	streamAttempts.Store(0)
	t.Setenv(envCACert, caPath)
	adhocOut, adhocErrOut, adhocErr := runSplit(t, "", "run", "--ca-cert", "", "-i", "inv", "-o", "json", "--", "echo", "hi")
	if !errors.As(adhocErr, &ee) || ee.code != exitNotSucceeded {
		t.Fatalf("run -o json err=%v", adhocErr)
	}
	if !strings.Contains(adhocErrOut, "n1 | hello line") {
		t.Fatalf("expected live log line on stderr for adhoc, got %q", adhocErrOut)
	}
	if err := json.Unmarshal([]byte(adhocOut), &finalEx); err != nil || finalEx.Status != client.ExecutionStatusFailed {
		t.Fatalf("adhoc stdout must be valid JSON Execution: err=%v\n%s", err, adhocOut)
	}
}
