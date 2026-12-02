package ui

import (
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// Names with spaces and punctuation work in links, forms and redirects.
func TestReadableNamesInPages(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	ctx := withUser(t, e.st, "pa")
	name := "Deploy web (prod) & co"
	sp := jobs.Spec{Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"}, Steps: []jobs.Step{{Command: "echo hi"}}}
	if _, err := e.ui.svc.CreateJob(ctx, "web", service.JobInput{Name: name, Spec: sp}); err != nil {
		t.Fatal(err)
	}
	escaped := "/projects/web/jobs/" + url.PathEscape(name)

	_, body := e.do(pa, "GET", "/projects/web", nil)
	if !strings.Contains(body, `href="/projects/web/jobs/Deploy%20web%20%28prod%29%20&amp;%20co"`) {
		t.Fatalf("jobs page link:\n%s", body)
	}
	if resp, body := e.do(pa, "GET", escaped, nil); resp.StatusCode != 200 || !strings.Contains(body, "Deploy web (prod) &amp; co") {
		t.Fatalf("job page: %d", resp.StatusCode)
	}
	// Names are unique ignoring case, so any case finds the job.
	if resp, _ := e.do(pa, "GET", "/projects/web/jobs/deploy%20WEB%20(prod)%20%26%20co", nil); resp.StatusCode != 200 {
		t.Fatalf("job page in another case: %d", resp.StatusCode)
	}
	resp, _ := e.do(pa, "POST", escaped+"/run", url.Values{})
	if resp.StatusCode != 303 || !strings.Contains(resp.Header.Get("Location"), "/executions/") {
		t.Fatalf("run: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	form := url.Values{"job": {name}, "name": {"Nightly deploy"}, "cron": {"0 3 * * *"}, "timezone": {"UTC"}, "misfire": {"skip"}, "enabled": {"1"}}
	resp, body = e.do(pa, "POST", "/projects/web/schedules/new", form)
	wantRedirect(t, resp, body, "/projects/web/schedules/Nightly%20deploy")
	if resp, body := e.do(pa, "GET", "/projects/web/schedules/Nightly%20deploy", nil); resp.StatusCode != 200 || !strings.Contains(body, "Nightly deploy") {
		t.Fatalf("schedule page: %d", resp.StatusCode)
	}
	if _, body = e.do(pa, "GET", escaped+"/delete", nil); !strings.Contains(body, "Delete job Deploy web (prod) &amp; co?") {
		t.Fatalf("delete confirm:\n%s", body)
	}

	// A name the rule doesn't allow is a form error.
	resp, body = e.do(pa, "POST", "/projects/web/schedules/new", url.Values{"job": {name}, "name": {"a/b"}, "cron": {"0 3 * * *"}, "timezone": {"UTC"}, "misfire": {"skip"}})
	if resp.StatusCode != 400 || !strings.Contains(body, "spaces and") {
		t.Fatalf("bad name: %d", resp.StatusCode)
	}
}

// Export YAML downloads the project's resources, or one job (D-112).
func TestExportDownload(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	sp := jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "echo hi"}}}
	if _, err := e.ui.svc.CreateJob(withUser(t, e.st, "pa"), "web", service.JobInput{Name: "Deploy web (prod)", Spec: sp}); err != nil {
		t.Fatal(err)
	}
	resp, body := e.do(pa, "GET", "/projects/web/export.yaml", nil)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/yaml") ||
		resp.Header.Get("Content-Disposition") != `attachment; filename="web.yaml"` || !strings.Contains(body, "kind: Inventory") {
		t.Fatalf("export: %d %v\n%s", resp.StatusCode, resp.Header, body)
	}
	resp, body = e.do(pa, "GET", "/projects/web/export.yaml?resource="+url.QueryEscape("job/Deploy web (prod)"), nil)
	if resp.Header.Get("Content-Disposition") != `attachment; filename="deploy-web-prod.yaml"` || !strings.Contains(body, "name: Deploy web (prod)") ||
		strings.Contains(body, "kind: Inventory") {
		t.Fatalf("job export: %v\n%s", resp.Header, body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/jobs/"+url.PathEscape("Deploy web (prod)"), nil); !strings.Contains(body, "Export YAML") {
		t.Fatal("the job page has no export link")
	}
}
