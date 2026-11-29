package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/auth"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runWithStdin(t, "", args...)
}

func runWithStdin(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestVersionJSON(t *testing.T) {
	out, err := run(t, "version", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]string
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if v["version"] == "" || v["go_version"] == "" {
		t.Errorf("missing fields: %v", v)
	}
}

func TestConfigShow(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	t.Chdir(t.TempDir()) // no ./command-control.yaml
	out, err := run(t, "config", "show", "--http-listen", ":9999", "--database-dsn", "postgres://u:hunter2pw@db/cc")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "hunter2pw") {
		t.Errorf("DSN password leaked:\n%s", out)
	}
	for _, want := range []string{"http.listen", ":9999", "flag:--http-listen", "<redacted>"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	out, err = run(t, "config", "show", "worker", "--capacity", "7")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "capacity") || !strings.Contains(out, "flag:--capacity") {
		t.Errorf("worker output:\n%s", out)
	}
}

func TestMigrateCommands(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	dir := t.TempDir()
	t.Chdir(dir)

	out, err := run(t, "migrate", "status", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "pending") {
		t.Fatalf("status before: %v\n%s", err, out)
	}
	out, err = run(t, "migrate", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "Applied 00001 settings") {
		t.Fatalf("migrate: %v\n%s", err, out)
	}
	out, err = run(t, "migrate", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "up to date") {
		t.Fatalf("migrate again: %v\n%s", err, out)
	}
}

func TestAdminUserCommands(t *testing.T) {
	auth.UseFastHashingForTests()
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	dir := t.TempDir()
	t.Chdir(dir)

	if _, err := run(t, "admin", "user", "list", "--data-dir", dir); err == nil || !strings.Contains(err.Error(), "pending migrations") {
		t.Fatalf("list before migrate: %v", err)
	}
	if _, err := run(t, "migrate", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}

	out, err := runWithStdin(t, "ops-password-123\n", "admin", "user", "create", "Ops", "--admin", "--display-name", "Ops Team", "--password-stdin", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "Created admin user ops") {
		t.Fatalf("create: %v\n%s", err, out)
	}
	if _, err := runWithStdin(t, "short\n", "admin", "user", "create", "weak", "--password-stdin", "--data-dir", dir); err == nil {
		t.Fatal("weak password accepted")
	}
	if _, err := runWithStdin(t, "ops-password-123\n", "admin", "user", "create", "ops", "--password-stdin", "--data-dir", dir); err == nil {
		t.Fatal("duplicate user accepted")
	}

	out, err = runWithStdin(t, "new-ops-password\n", "admin", "user", "set-password", "ops", "--password-stdin", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "sessions were revoked") {
		t.Fatalf("set-password: %v\n%s", err, out)
	}
	if _, err := runWithStdin(t, "whatever-password\n", "admin", "user", "set-password", "ghost", "--password-stdin", "--data-dir", dir); err == nil {
		t.Fatal("set-password for unknown user succeeded")
	}

	out, err = run(t, "admin", "user", "list", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "ops") || !strings.Contains(out, "Ops Team") || !strings.Contains(out, "true") {
		t.Fatalf("list: %v\n%s", err, out)
	}
}

func TestMasterKeyRotation(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_CONFIG", "")
	dir := t.TempDir()
	t.Chdir(dir)
	if _, err := run(t, "migrate", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	// First use generates <data_dir>/master.key and seals the canary with it.
	out, err := run(t, "admin", "secrets", "rewrap", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "Re-encrypted 0 values") {
		t.Fatalf("initial rewrap: %v\n%s", err, out)
	}
	newKey, err := run(t, "admin", "secrets", "generate-key")
	if err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(dir, "new.key")
	if err := os.WriteFile(newFile, []byte(newKey), 0o600); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dir, "master.key")

	if _, err := run(t, "admin", "secrets", "rewrap", "--data-dir", dir, "--secrets-master-key-file", newFile); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("new key without the old one: %v", err)
	}
	out, err = run(t, "admin", "secrets", "rewrap", "--data-dir", dir, "--secrets-master-key-file", newFile, "--secrets-previous-master-key-files", oldFile)
	if err != nil || !strings.Contains(out, "Re-encrypted 1 values") || !strings.Contains(out, "remove secrets.previous_master_key_files") {
		t.Fatalf("rotate: %v\n%s", err, out)
	}
	out, err = run(t, "admin", "secrets", "rewrap", "--data-dir", dir, "--secrets-master-key-file", newFile)
	if err != nil || !strings.Contains(out, "Re-encrypted 0 values") {
		t.Fatalf("after rotation, new key alone: %v\n%s", err, out)
	}
}

func TestInvalidConfigFails(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_LOG_LEVEL", "loud")
	if _, err := run(t, "config", "show"); err == nil || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("err = %v", err)
	}
}
