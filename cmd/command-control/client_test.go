package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
