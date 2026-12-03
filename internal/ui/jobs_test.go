package ui

import (
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/store"
)

// setupTargets creates a credential and an inventory pointing at an
// in-process SSH server, through the UI forms.
func (e *env) setupTargets(b *http.Client) *sshtest.Server {
	e.t.Helper()
	s := sshtest.Start(e.t)
	resp, body := e.do(b, "POST", "/projects/web/credentials/new", url.Values{
		"type": {"ssh-key"}, "name": {"key"}, "field.username": {"deploy"}, "secret.private_key": {s.ClientKey},
	})
	wantRedirect(e.t, resp, body, "/projects/web/credentials/key")
	resp, body = e.do(b, "POST", "/projects/web/inventories/new", url.Values{
		"name": {"prod"}, "default_port": {strconv.Itoa(s.Port)}, "host_key_policy": {"tofu"}, "default_credential": {"key"},
	})
	wantRedirect(e.t, resp, body, "/projects/web/inventories/prod")
	for _, n := range []string{"web-01", "web-02"} {
		resp, body = e.do(b, "POST", "/projects/web/inventories/prod/nodes/new", url.Values{"name": {n}, "hostname": {s.Host}, "tags": {"web"}})
		wantRedirect(e.t, resp, body, "/projects/web/inventories/prod")
	}
	return s
}

var executionLink = regexp.MustCompile(`/projects/web/executions/([0-9A-Z]{26})`)

func (e *env) waitFinished(b *http.Client, id string) string {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		_, body := e.do(b, "GET", "/projects/web/executions/"+id+"/summary", nil)
		if !strings.Contains(body, "hx-trigger") { // finished summaries stop polling
			return body
		}
	}
	e.t.Fatalf("execution %s did not finish", id)
	return ""
}

func TestJobEditorRunAndExecutionPages(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)

	// The editor's structural buttons re-render without saving.
	form := url.Values{
		"name": {"greet"}, "description": {"Say hello"}, "inventory": {"prod"}, "filter": {"tags:web"},
		"parallelism": {"2"}, "order": {"step-first"}, "node_failure": {"stop"}, "concurrency": {"allow"},
		"options_count": {"1"}, "opt.0.name": {"greeting"}, "opt.0.type": {"string"}, "opt.0.default": {"hello"},
		"steps_count": {"1"}, "step.0.name": {"Greet"}, "step.0.kind": {"command"}, "step.0.on_error": {"fail"},
		"step.0.command": {`echo "${option.greeting} from ${node.name}"; echo '::set-output v=7'`},
		"tab":            {"form"}, "op": {"add-step"},
	}
	resp, body := e.do(pa, "POST", "/projects/web/jobs/new", form)
	if resp.StatusCode != 200 || !strings.Contains(body, "Step 2") || !strings.Contains(body, `value="greeting"`) {
		t.Fatalf("add-step: %d\n%s", resp.StatusCode, body)
	}
	form.Set("steps_count", "2")
	form.Set("step.1.name", "Use output")
	form.Set("step.1.kind", "command")
	form.Set("step.1.on_error", "fail")
	form.Set("step.1.command", "echo v=${steps.greet.outputs.v}")

	// Round trip through the YAML tab.
	form.Set("op", "tab-yaml")
	_, body = e.do(pa, "POST", "/projects/web/jobs/new", form)
	if !strings.Contains(body, "data-yaml-editor") || !strings.Contains(body, "kind: Job") || !strings.Contains(body, "Use output") ||
		!strings.Contains(body, "/static/vendor/codemirror/codemirror.js") {
		t.Fatalf("yaml tab:\n%s", body)
	}
	yamlText := htmlTextarea(t, body, "yaml")
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", url.Values{"tab": {"yaml"}, "op": {"tab-form"}, "yaml": {yamlText}})
	if resp.StatusCode != 200 || !strings.Contains(body, `value="Use output"`) {
		t.Fatalf("back to form: %d\n%s", resp.StatusCode, body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", url.Values{"tab": {"yaml"}, "op": {"save"}, "yaml": {"kind: Job\nspec: {stepz: []}"}})
	if resp.StatusCode != 400 || !strings.Contains(body, "apiVersion") {
		t.Fatalf("bad yaml: %d", resp.StatusCode)
	}

	// Validate, then save from the form.
	form.Set("op", "validate")
	if _, body = e.do(pa, "POST", "/projects/web/jobs/new", form); !strings.Contains(body, "The job is valid") {
		t.Fatalf("validate:\n%s", body)
	}
	form.Set("op", "save")
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", form)
	wantRedirect(t, resp, body, "/projects/web/jobs/greet")

	// A bad reference is reported next to the step.
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Set("name", "bad")
	bad.Set("step.0.command", "echo ${option.nope}")
	resp, body = e.do(pa, "POST", "/projects/web/jobs/new", bad)
	if resp.StatusCode != 400 || !strings.Contains(body, "no option named nope") {
		t.Fatalf("bad ref: %d\n%s", resp.StatusCode, body)
	}

	_, body = e.do(pa, "GET", "/projects/web/jobs/greet", nil)
	if !strings.Contains(body, "Use output") || !strings.Contains(body, "/projects/web/jobs/greet/run") {
		t.Fatalf("job page:\n%s", body)
	}

	// Run it.
	_, body = e.do(pa, "GET", "/projects/web/jobs/greet/run", nil)
	if !strings.Contains(body, `name="opt.greeting" value="hello"`) {
		t.Fatalf("run form:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/jobs/greet/run", url.Values{"opt.greeting": {"hi"}})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil {
		t.Fatalf("run: %d %s\n%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	id := m[1]
	_, page := e.do(pa, "GET", "/projects/web/executions/"+id, nil)
	if !strings.Contains(page, `data-stream-url="/projects/web/executions/`+id+`/stream"`) {
		t.Fatalf("execution page:\n%s", page)
	}
	summary := e.waitFinished(pa, id)
	if !strings.Contains(summary, "status-succeeded") || !strings.Contains(summary, "Step outputs") || !strings.Contains(summary, "Run again") {
		t.Fatalf("summary:\n%s", summary)
	}
	_, text := e.do(pa, "GET", "/projects/web/executions/"+id+"/output.txt", nil)
	if !strings.Contains(text, "Z hi from web-01\n") || !strings.Contains(text, "v=7") || strings.Contains(text, "[web-01]") {
		t.Fatalf("output.txt:\n%s", text)
	}
	_, stream := e.do(pa, "GET", "/projects/web/executions/"+id+"/stream", nil)
	if !strings.Contains(stream, "event: output") || !strings.Contains(stream, "data: succeeded") {
		t.Fatalf("stream:\n%s", stream)
	}
	_, body = e.do(pa, "GET", "/projects/web/jobs/greet/run?from="+id, nil)
	if !strings.Contains(body, `name="opt.greeting" value="hi"`) {
		t.Fatal("re-run form not prefilled")
	}

	// Lists and the project page.
	_, body = e.do(pa, "GET", "/projects/web/executions?status=succeeded", nil)
	if !strings.Contains(body, id[len(id)-8:]) {
		t.Fatalf("executions list:\n%s", body)
	}
	_, body = e.do(pa, "GET", "/projects/web", nil)
	if !strings.Contains(body, "greet") || !strings.Contains(body, "Run command") || strings.Contains(body, "Trusted host keys") {
		t.Fatalf("project page:\n%s", body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/host-keys", nil); !strings.Contains(body, "Trusted host keys") || !strings.Contains(body, "SHA256:") {
		t.Fatalf("host keys page:\n%s", body)
	}

	// Ad-hoc command.
	resp, _ = e.do(pa, "POST", "/projects/web/run-command", url.Values{"inventory": {"prod"}, "filter": {"web-02"}, "command": {"echo adhoc-${node.name}"}, "parallelism": {"5"}})
	m = executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if m == nil {
		t.Fatalf("adhoc run: %d", resp.StatusCode)
	}
	okAdhoc := m[1]
	e.waitFinished(pa, okAdhoc)
	if _, text := e.do(pa, "GET", "/projects/web/executions/"+okAdhoc+"/output.txt?timestamps=0", nil); !slices.Contains(strings.Split(text, "\n"), "adhoc-web-02") {
		t.Errorf("plain output.txt:\n%s", text)
	}
	if _, text := e.do(pa, "GET", "/projects/web/executions/"+okAdhoc+"/output.txt", nil); !strings.Contains(text, "adhoc-web-02") {
		t.Fatalf("adhoc output:\n%s", text)
	}
	// A failing ad-hoc command offers "Retry failed nodes" and "Run again".
	resp, _ = e.do(pa, "POST", "/projects/web/run-command", url.Values{"inventory": {"prod"}, "command": {`test ${node.name} = web-01`}, "parallelism": {"2"}})
	failing := executionLink.FindStringSubmatch(resp.Header.Get("Location"))[1]
	summary = e.waitFinished(pa, failing)
	if !strings.Contains(summary, "Retry failed node") || !strings.Contains(summary, "run-command?from="+failing) {
		t.Fatalf("failed ad-hoc summary:\n%s", summary)
	}
	resp, _ = e.do(pa, "POST", "/projects/web/executions/"+failing+"/retry", url.Values{"failed_only": {"1"}})
	m = executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil || m[1] == failing {
		t.Fatalf("retry: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	summary = e.waitFinished(pa, m[1])
	if !strings.Contains(summary, "retry of") || !strings.Contains(summary, "web-02") || strings.Contains(summary, ">web-01<") {
		t.Fatalf("retry summary (only web-02 should run):\n%s", summary)
	}
	_, body = e.do(pa, "GET", "/projects/web/run-command?from="+failing, nil)
	if !strings.Contains(body, "test ${node.name} = web-01") || !strings.Contains(body, `value="2"`) {
		t.Fatalf("run again form not prefilled:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/executions/"+okAdhoc+"/retry", url.Values{"failed_only": {"1"}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, "no nodes failed") {
		t.Fatalf("retry with nothing failed: %d", resp.StatusCode)
	}

	resp, body = e.do(pa, "POST", "/projects/web/run-command", url.Values{"inventory": {"prod"}, "command": {""}, "parallelism": {"x"}})
	if resp.StatusCode != 400 || !strings.Contains(body, "must be a number") {
		t.Fatalf("bad adhoc: %d", resp.StatusCode)
	}

	// Operators can run jobs but not edit them or run ad-hoc commands.
	op := e.signIn("opal", store.RoleOperator, false)
	_, body = e.do(op, "GET", "/projects/web", nil)
	if strings.Contains(body, "New job") || strings.Contains(body, "Run command") {
		t.Fatal("operator sees editor/ad-hoc buttons")
	}
	for _, path := range []string{"/projects/web/jobs/new", "/projects/web/jobs/greet/edit", "/projects/web/run-command"} {
		if resp, _ := e.do(op, "GET", path, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("operator GET %s = %d", path, resp.StatusCode)
		}
	}
	if resp, _ := e.do(op, "GET", "/projects/web/jobs/greet/run", nil); resp.StatusCode != 200 {
		t.Errorf("operator run form = %d", resp.StatusCode)
	}

	// Delete the job; its execution stays.
	resp, body = e.do(pa, "POST", "/projects/web/jobs/greet/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web")
	if resp, _ := e.do(pa, "GET", "/projects/web/executions/"+id, nil); resp.StatusCode != 200 {
		t.Fatalf("execution after job deletion = %d", resp.StatusCode)
	}
}

// htmlTextarea extracts a textarea's (HTML-escaped) content by name.
func htmlTextarea(t *testing.T, body, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?s)<textarea[^>]*name="` + name + `"[^>]*>(.*?)</textarea>`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no textarea %s", name)
	}
	r := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&", "&#34;", `"`, "&#39;", "'", "&quot;", `"`)
	return r.Replace(m[1])
}

// Jobs without options run in one click: Run is a POST, with no form page.
func TestRunWithoutOptionsSkipsForm(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	resp, body := e.do(pa, "POST", "/projects/web/jobs/new", url.Values{
		"name": {"uptime"}, "inventory": {"prod"}, "parallelism": {"2"}, "order": {"step-first"}, "node_failure": {"stop"}, "concurrency": {"allow"},
		"steps_count": {"1"}, "step.0.kind": {"command"}, "step.0.on_error": {"fail"}, "step.0.command": {"echo up"},
		"tab": {"form"}, "op": {"save"},
	})
	wantRedirect(t, resp, body, "/projects/web/jobs/uptime")

	oneClick := `<form method="post" action="/projects/web/jobs/uptime/run">`
	for _, page := range []string{"/projects/web/jobs/uptime", "/projects/web"} {
		if _, body = e.do(pa, "GET", page, nil); !strings.Contains(body, oneClick) || strings.Contains(body, `href="/projects/web/jobs/uptime/run"`) {
			t.Errorf("%s: Run isn't one click:\n%s", page, body)
		}
	}
	resp, _ = e.do(pa, "POST", "/projects/web/jobs/uptime/run", url.Values{})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil {
		t.Fatalf("run: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if summary := e.waitFinished(pa, m[1]); !strings.Contains(summary, oneClick) || !strings.Contains(summary, "Run again") {
		t.Errorf("Run again isn't one click:\n%s", summary)
	}
	// The output's node filter is a combo box listing the nodes.
	if _, page := e.do(pa, "GET", "/projects/web/executions/"+m[1], nil); !strings.Contains(page, `aria-controls="log-nodes"`) ||
		!strings.Contains(page, `<li role="option" data-value="web-01">web-01</li><li role="option" data-value="web-02">web-02</li>`) {
		t.Errorf("node filter:\n%s", page)
	}
}

func TestRunFormNodeFilter(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	resp, body := e.do(pa, "POST", "/projects/web/jobs/new", url.Values{
		"name": {"uptime"}, "inventory": {"prod"}, "filter": {"tags:web"}, "parallelism": {"2"}, "order": {"step-first"}, "node_failure": {"stop"}, "concurrency": {"allow"},
		"options_count": {"1"}, "opt.0.name": {"limit"}, "opt.0.type": {"node-filter"},
		"steps_count": {"1"}, "step.0.kind": {"command"}, "step.0.on_error": {"fail"}, "step.0.command": {"echo ran-${node.name}"},
		"tab": {"form"}, "op": {"save"},
	})
	wantRedirect(t, resp, body, "/projects/web/jobs/uptime")

	if _, body = e.do(pa, "GET", "/projects/web/jobs/uptime/run", nil); !strings.Contains(body, `class="mono node-filter"`) ||
		!strings.Contains(body, `hx-get="/projects/web/jobs/uptime/run/preview" hx-trigger="load"`) {
		t.Fatalf("run form:\n%s", body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/jobs/uptime/run/preview?opt.limit=name:*-02", nil); !strings.Contains(body, "1 of 2 target nodes") ||
		!strings.Contains(body, `<p class="mono small">web-02</p>`) || strings.Contains(body, "web-01") || strings.Contains(body, "<table") {
		t.Fatalf("preview:\n%s", body)
	}
	if _, body = e.do(pa, "GET", "/projects/web/jobs/uptime/run/preview?opt.limit=name:", nil); !strings.Contains(body, "Invalid filter for limit") {
		t.Fatalf("bad filter preview:\n%s", body)
	}

	resp, _ = e.do(pa, "POST", "/projects/web/jobs/uptime/run", url.Values{"opt.limit": {`name:web-02 || owner="a,b"`}})
	m := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || m == nil {
		t.Fatalf("run: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	e.waitFinished(pa, m[1])
	if _, text := e.do(pa, "GET", "/projects/web/executions/"+m[1]+"/output.txt", nil); !strings.Contains(text, "ran-web-02") || strings.Contains(text, "ran-web-01") {
		t.Fatalf("output.txt:\n%s", text)
	}
	// Run again keeps the filter whole, commas and all.
	if _, body = e.do(pa, "GET", "/projects/web/jobs/uptime/run?from="+m[1], nil); !strings.Contains(body, `value="name:web-02 || owner=&#34;a,b&#34;"`) {
		t.Fatalf("re-run form:\n%s", body)
	}
}

func TestRawLine(t *testing.T) {
	ts := time.Date(2026, 11, 29, 22, 37, 48, 0, time.UTC)
	for _, c := range []struct {
		timestamps, system bool
		data, want         string
	}{
		{true, false, "hello\n", "2026-11-29T22:37:48Z hello\n"},
		{true, false, "\n", "2026-11-29T22:37:48Z\n"},
		{true, false, "\r\n", "2026-11-29T22:37:48Z\n"},
		{true, true, "trusting host key\n", "2026-11-29T22:37:48Z [command-control] trusting host key\n"},
		{false, false, "  indented\n", "  indented\n"},
		{false, false, "\n", "\n"},
		{false, true, "canceled\n", "[command-control] canceled\n"},
	} {
		if got := rawLine(c.timestamps, ts, c.system, c.data); got != c.want {
			t.Errorf("rawLine(%v, %v, %q) = %q, want %q", c.timestamps, c.system, c.data, got, c.want)
		}
	}
}
