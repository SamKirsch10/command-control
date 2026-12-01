package ui

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func TestAuditPage(t *testing.T) {
	e := newEnv(t)
	root := e.signIn("root", "", true)
	ed := e.signIn("ed", store.RoleEditor, false)
	if resp, _ := e.do(ed, "GET", "/admin/audit", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin = %d", resp.StatusCode)
	}
	resp, body := e.do(ed, "POST", "/projects/web/inventories/new", url.Values{"name": {"prod"}, "host_key_policy": {"tofu"}, "default_port": {"22"}})
	wantRedirect(t, resp, body, "/projects/web/inventories/prod")

	_, body = e.do(root, "GET", "/admin/audit", nil)
	for _, want := range []string{"user.login", "method=password", "inventory.create", ">prod<", "127.0.0.1"} {
		if !strings.Contains(body, want) {
			t.Errorf("audit page lacks %q", want)
		}
	}
	_, body = e.do(root, "GET", "/admin/audit?actor=ed&action=inventory", nil)
	if !strings.Contains(body, "inventory.create") || strings.Contains(body, "user.login") {
		t.Fatalf("filtered page:\n%s", body)
	}

	resp, body = e.do(root, "POST", "/admin/settings/audit", url.Values{"retention_days": {"abc"}})
	if resp.StatusCode != 400 || !strings.Contains(body, "between 0") {
		t.Fatalf("bad retention: %d", resp.StatusCode)
	}
	resp, body = e.do(root, "POST", "/admin/settings/audit", url.Values{"retention_days": {"30"}})
	wantRedirect(t, resp, body, "/admin/settings?saved=1#audit")
	if _, body = e.do(root, "GET", "/admin/settings", nil); !strings.Contains(body, `name="retention_days" value="30"`) {
		t.Fatal("retention not shown")
	}
}

func TestRetentionSettingsPage(t *testing.T) {
	e := newEnv(t)
	root := e.signIn("root", "", true)
	_, body := e.do(root, "GET", "/admin/settings", nil)
	if !strings.Contains(body, "Execution history") || !strings.Contains(body, `name="execution_days" value="0"`) {
		t.Fatalf("settings page:\n%s", body)
	}
	resp, body := e.do(root, "POST", "/admin/settings/retention", url.Values{"execution_days": {"-3"}, "executions_per_job": {"100"}})
	if resp.StatusCode != 400 || !strings.Contains(body, "between 0") || !strings.Contains(body, `value="100"`) {
		t.Fatalf("bad input: %d", resp.StatusCode)
	}
	resp, body = e.do(root, "POST", "/admin/settings/retention", url.Values{"execution_days": {"90"}, "executions_per_job": {""}})
	wantRedirect(t, resp, body, "/admin/settings?saved=1#retention")
	if _, body = e.do(root, "GET", "/admin/settings", nil); !strings.Contains(body, `name="execution_days" value="90"`) || !strings.Contains(body, `name="executions_per_job" value="0"`) {
		t.Fatal("saved values not shown")
	}
}
