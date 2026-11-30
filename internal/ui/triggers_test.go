package ui

import (
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func TestTriggerPages(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	ctx := withUser(t, e.st, "pa")
	for name, sp := range map[string]jobs.Spec{
		"build": {Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"}, Options: []jobs.Option{{Name: "env", Type: jobs.OptionEnum, Choices: []string{"dev", "prod"}, Default: "dev"}},
			Steps: []jobs.Step{{ID: "ver", Command: "echo '::set-output version=3.1'"}}, Outputs: map[string]string{"version": "${steps.ver.outputs.version}"}},
		"ship": {Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"}, Options: []jobs.Option{{Name: "version", Required: true}},
			Steps: []jobs.Step{{Command: "echo shipping ${option.version}"}}},
	} {
		if _, err := e.ui.svc.CreateJob(ctx, "web", service.JobInput{Name: name, Spec: sp}); err != nil {
			t.Fatal(err)
		}
	}

	_, body := e.do(pa, "GET", "/projects/web/jobs/build", nil)
	for _, want := range []string{"Triggers", "Add schedule", "Add webhook", "Run another job after this one", "${parent.outputs.&lt;name&gt;}"} {
		if !strings.Contains(body, want) {
			t.Fatalf("job page lacks %q", want)
		}
	}

	// Schedules.
	_, body = e.do(pa, "GET", "/projects/web/schedules/new?job=build", nil)
	if !strings.Contains(body, `name="opt.env"`) || !strings.Contains(body, "default (dev)") {
		t.Fatalf("schedule form:\n%s", body)
	}
	_, body = e.do(pa, "GET", "/projects/web/schedules/preview?cron=0+3+*+*+*&timezone=Europe/Berlin", nil)
	if strings.Count(body, "<li>") != 5 || !strings.Contains(body, "03:00 CET") {
		t.Fatalf("preview:\n%s", body)
	}
	form := url.Values{"job": {"build"}, "name": {"nightly"}, "cron": {"0 3 * * 9"}, "timezone": {"Europe/Berlin"}, "misfire": {"skip"}, "enabled": {"1"}, "opt.env": {"prod"}}
	resp, body := e.do(pa, "POST", "/projects/web/schedules/new", form)
	if resp.StatusCode != 400 || !strings.Contains(body, "day of week: 9 is outside 0-7") {
		t.Fatalf("bad cron: %d\n%s", resp.StatusCode, body)
	}
	form.Set("cron", "0 3 * * *")
	resp, body = e.do(pa, "POST", "/projects/web/schedules/new", form)
	wantRedirect(t, resp, body, "/projects/web/schedules/nightly")
	_, body = e.do(pa, "GET", "/projects/web/schedules/nightly", nil)
	if !strings.Contains(body, "Upcoming") || !strings.Contains(body, "env=prod") || !strings.Contains(body, "It hasn't fired yet") {
		t.Fatalf("schedule page:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/schedules/nightly/enabled", url.Values{"enabled": {"0"}})
	wantRedirect(t, resp, body, "/projects/web/schedules/nightly")
	if _, body = e.do(pa, "GET", "/projects/web/schedules/nightly", nil); !strings.Contains(body, "paused") {
		t.Fatal("pausing didn't show")
	}
	if _, body = e.do(pa, "GET", "/projects/web/schedules/nightly/edit", nil); !strings.Contains(body, `value="0 3 * * *"`) {
		t.Fatalf("edit form:\n%s", body)
	}

	// Webhooks: a generated secret is shown once.
	_, body = e.do(pa, "GET", "/projects/web/webhooks/new?job=ship", nil)
	if !strings.Contains(body, `name="opt.version"`) || !strings.Contains(body, `name="filter_value"`) {
		t.Fatalf("webhook form:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/webhooks/new", url.Values{"job": {"ship"}, "name": {"on-push"}, "auth_type": {"hmac-sha256"},
		"secret_source": {"generated"}, "enabled": {"1"}, "opt.version": {"${payload.after}"},
		"filter_value": {"${header.X-GitHub-Event}", ""}, "filter_op": {"equals", "equals"}, "filter_arg": {"push", ""}})
	if resp.StatusCode != 200 || !strings.Contains(body, "copy it now") || !strings.Contains(body, "/api/v1/hooks/") {
		t.Fatalf("created webhook: %d\n%s", resp.StatusCode, body)
	}
	_, body = e.do(pa, "GET", "/projects/web/webhooks/on-push", nil)
	if strings.Contains(body, "copy it now") || !strings.Contains(body, `equals &#34;push&#34;`) || !strings.Contains(body, "No requests yet") {
		t.Fatalf("webhook page:\n%s", body)
	}

	// Chain rules: the target's options load when it's picked.
	_, body = e.do(pa, "GET", "/projects/web/chain-rules/options?to=ship", nil)
	if !strings.Contains(body, `name="opt.version"`) {
		t.Fatalf("chain options:\n%s", body)
	}
	_, body = e.do(pa, "GET", "/projects/web/chain-rules/new?from=build", nil)
	if !strings.Contains(body, "${parent.outputs.version}") || !strings.Contains(body, "${parent.option.env}") {
		t.Fatalf("chain form:\n%s", body)
	}
	resp, body = e.do(pa, "POST", "/projects/web/chain-rules/new", url.Values{"from": {"build"}, "name": {"build-ship"}, "to": {"ship"}, "on": {"succeeded"},
		"enabled": {"1"}, "opt.version": {"${parent.outputs.version}"}})
	wantRedirect(t, resp, body, "/projects/web/jobs/build")
	_, body = e.do(pa, "GET", "/projects/web/jobs/ship", nil)
	if !strings.Contains(body, "on-push") || !strings.Contains(body, "build-ship") || !strings.Contains(body, "after <a class=\"mono\" href=\"/projects/web/jobs/build\">build</a> succeeds") {
		t.Fatalf("ship's triggers:\n%s", body)
	}

	// Run build: its page shows the job output and the chained run, which
	// links back.
	resp, body = e.do(pa, "POST", "/projects/web/jobs/build/run", url.Values{})
	id := executionLink.FindStringSubmatch(resp.Header.Get("Location"))
	if id == nil {
		t.Fatalf("run: %d %s", resp.StatusCode, body)
	}
	e.waitFinished(pa, id[1])
	_, body = e.do(pa, "GET", "/projects/web/executions/"+id[1], nil)
	if !strings.Contains(body, "Job outputs") || !strings.Contains(body, "3.1") || !strings.Contains(body, "Chained runs") {
		t.Fatalf("parent page:\n%s", body)
	}
	i := strings.Index(body, "Chained runs")
	child := executionLink.FindStringSubmatch(body[i:])
	summary := e.waitFinished(pa, child[1])
	if !strings.Contains(summary, "chain <a class=\"mono\" href=\"/projects/web/chain-rules/build-ship/edit\">build-ship</a> after") || !strings.Contains(summary, "version=3.1") {
		t.Fatalf("child summary:\n%s", summary)
	}

	// Deletes go through a confirmation.
	resp, body = e.do(pa, "POST", "/projects/web/chain-rules/build-ship/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web")
	resp, body = e.do(pa, "POST", "/projects/web/schedules/nightly/delete", url.Values{})
	wantRedirect(t, resp, body, "/projects/web")
}

func TestEditorKeepsOutputs(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	form := url.Values{
		"name": {"build"}, "inventory": {"prod"}, "parallelism": {"1"}, "order": {"step-first"}, "node_failure": {"stop"}, "concurrency": {"allow"},
		"steps_count": {"1"}, "step.0.kind": {"command"}, "step.0.id": {"ver"}, "step.0.command": {"echo ::set-output version=1"},
		"outputs": {"version=${steps.ver.outputs.version}"}, "op": {"save"},
	}
	resp, body := e.do(pa, "POST", "/projects/web/jobs/new", form)
	wantRedirect(t, resp, body, "/projects/web/jobs/build")
	_, body = e.do(pa, "GET", "/projects/web/jobs/build/edit", nil)
	if !strings.Contains(body, "version=${steps.ver.outputs.version}") {
		t.Fatalf("editor lost the outputs:\n%s", body)
	}
	form.Set("outputs", "version=${steps.nope.outputs.version}")
	resp, body = e.do(pa, "POST", "/projects/web/jobs/build/edit", form)
	if resp.StatusCode != 400 || !strings.Contains(body, "spec.outputs.version") && !strings.Contains(body, "earlier step") {
		t.Fatalf("bad output: %d\n%s", resp.StatusCode, body)
	}
}
