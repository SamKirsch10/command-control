package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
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
	out, err := run(t, "config", "show", "--http-listen", ":9999", "--database-dsn", "postgres://u:secret@db/cc")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "secret") {
		t.Errorf("secret leaked:\n%s", out)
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

func TestInvalidConfigFails(t *testing.T) {
	t.Setenv("COMMAND_CONTROL_LOG_LEVEL", "loud")
	if _, err := run(t, "config", "show"); err == nil || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("err = %v", err)
	}
}
