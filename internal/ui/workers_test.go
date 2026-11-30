package ui

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/pki"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestWorkersPage(t *testing.T) {
	e := newEnv(t)
	admin := e.signIn("root", "", true)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)

	_, body := e.do(admin, "GET", "/admin/workers", nil)
	if !strings.Contains(body, `href="/admin/workers"`) || !strings.Contains(body, ">test</span> <span class=\"tag\">embedded</span>") ||
		!strings.Contains(body, "connected") || !strings.Contains(body, ">ssh</span>") {
		t.Fatalf("workers page:\n%s", body)
	}
	if resp, _ := e.do(pa, "GET", "/admin/workers", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin: %d", resp.StatusCode)
	}
	if _, body := e.do(pa, "GET", "/", nil); strings.Contains(body, `href="/admin/workers"`) {
		t.Fatal("non-admins see the Workers link")
	}

	resp, body := e.do(admin, "POST", "/admin/worker-tokens", url.Values{"description": {"dmz"}, "uses": {"x"}, "ttl": {"1h"}, "labels": {"zone=dmz"}})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "must be a whole number") {
		t.Fatalf("bad uses: %d", resp.StatusCode)
	}
	resp, body = e.do(admin, "POST", "/admin/worker-tokens", url.Values{"description": {"dmz"}, "uses": {"0"}, "ttl": {"2h"}, "labels": {"zone=dmz"}})
	tok := regexp.MustCompile(`cmdctljoin_[A-Za-z0-9_-]+`).FindString(body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Copy this join token now") {
		t.Fatalf("create token: %d\n%s", resp.StatusCode, body)
	}
	id, _, _, ok := pki.ParseJoinToken(tok)
	if !ok || !strings.Contains(body, "0 of unlimited") || !strings.Contains(body, "zone=dmz") {
		t.Fatalf("token %q not shown or listed:\n%s", tok, body)
	}
	// It is shown once only.
	if _, body = e.do(admin, "GET", "/admin/workers", nil); strings.Contains(body, tok) {
		t.Fatal("join token shown again")
	}
	resp, body = e.do(admin, "POST", "/admin/worker-tokens/"+id+"/revoke", url.Values{})
	wantRedirect(t, resp, body, "/admin/workers")
	if _, body = e.do(admin, "GET", "/admin/workers", nil); !strings.Contains(body, "revoked") {
		t.Fatal("revoked token not marked")
	}
	if resp, _ := e.do(admin, "GET", "/admin/workers/nope/revoke", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("confirm page: %d", resp.StatusCode)
	}
	if resp, _ := e.do(admin, "POST", "/admin/workers/nope/revoke", url.Values{}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("revoke unknown worker: %d", resp.StatusCode)
	}

	// A queued execution says why it waits.
	e.setupTargets(pa)
	yaml := "apiVersion: command-control/v1\nkind: Job\nmetadata:\n  name: dmz-only\nspec:\n  targets:\n    inventory: prod\n" +
		"  worker_selector:\n    zone: dmz\n  steps:\n    - command: \"true\"\n"
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", url.Values{"tab": {"yaml"}, "op": {"save"}, "yaml": {yaml}})
	wantRedirect(t, resp, body, "/projects/web/jobs/dmz-only")
	resp, _ = e.do(pa, "POST", "/projects/web/jobs/dmz-only/run", url.Values{})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if m == nil {
		t.Fatalf("run: %d", resp.StatusCode)
	}
	if _, body = e.do(pa, "GET", "/projects/web/executions/"+m[1], nil); !strings.Contains(body, "no connected worker can run it: no label zone=dmz") {
		t.Fatalf("queue reason missing:\n%s", body)
	}
	// The form round-trips the selector and retry settings.
	_, body = e.do(pa, "GET", "/projects/web/jobs/dmz-only/edit", nil)
	if !strings.Contains(body, "zone=dmz\n</textarea>") {
		t.Fatalf("selector not in the form:\n%s", body)
	}
}
