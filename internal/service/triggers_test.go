package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/triggers"
)

func (f *fixture) triggerJobs(ctx context.Context) {
	f.t.Helper()
	build := jobs.Spec{
		Options: []jobs.Option{{Name: "env", Default: "dev"}, {Name: "token", Type: jobs.OptionSecret}},
		Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"},
		Steps:   []jobs.Step{{ID: "build", Command: "echo ::set-output version=1.2"}},
		Outputs: map[string]string{"version": "${steps.build.outputs.version}", "env": "${option.env}"},
	}
	deploy := jobs.Spec{
		Options: []jobs.Option{{Name: "version", Required: true}, {Name: "env", Type: jobs.OptionEnum, Choices: []string{"dev", "prod"}, Default: "dev"}},
		Targets: jobs.Targets{Inventory: "prod"},
		Steps:   []jobs.Step{{Command: "deploy ${option.version}"}},
	}
	for name, sp := range map[string]jobs.Spec{"build": build, "deploy": deploy} {
		if _, err := f.svc.CreateJob(ctx, "web", JobInput{Name: name, Spec: sp}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestSchedules(t *testing.T) {
	f := newFixture(t)
	_, _, editor, operator, viewer := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)
	ctx := context.Background()

	in := ScheduleInput{Name: "nightly", Spec: triggers.ScheduleSpec{Job: "deploy", Cron: "0 2 * * *", Timezone: "Europe/Berlin", Options: map[string]string{"version": "1.0"}}}
	_, err := f.svc.CreateSchedule(operator, "web", in)
	wantKind(t, err, KindForbidden)
	bad := in
	bad.Spec = triggers.ScheduleSpec{Job: "deploy", Cron: "0 2 * *", Options: map[string]string{"env": "staging", "nope": "x"}}
	_, err = f.svc.CreateSchedule(editor, "web", bad)
	wantKind(t, err, KindValidation)
	fields := map[string]bool{}
	for _, d := range AsError(err).Details {
		fields[d.Field] = true
	}
	if !fields["spec.cron"] || !fields["spec.options.env"] || !fields["spec.options.nope"] || !fields["spec.options.version"] {
		t.Fatalf("details = %+v", AsError(err).Details)
	}
	bad.Spec = triggers.ScheduleSpec{Job: "build", Cron: "@daily", Options: map[string]string{"token": "x"}}
	_, err = f.svc.CreateSchedule(editor, "web", bad)
	if err == nil || !strings.Contains(err.Error(), "secret options") {
		t.Fatalf("secret option: %v", err)
	}

	sv, err := f.svc.CreateSchedule(editor, "web", in)
	if err != nil {
		t.Fatal(err)
	}
	if len(sv.Upcoming) != upcomingFires || sv.NextFireAt == nil || !sv.NextFireAt.Equal(sv.Upcoming[0]) || sv.Upcoming[0].In(time.UTC).Hour() != 1 && sv.Upcoming[0].In(time.UTC).Hour() != 0 {
		t.Fatalf("view = %+v", sv)
	}
	if list, _ := f.svc.ListJobTriggers(viewer, "web", "deploy"); len(list.Schedules) != 1 {
		t.Fatalf("job triggers = %+v", list)
	}

	// Due now: it runs once, even when two servers look.
	s, _ := f.store.GetScheduleByName(ctx, sv.ProjectID, "nightly")
	due := time.Now().Add(-10 * time.Second)
	s.NextFireAt = &due
	s, _ = f.store.UpdateSchedule(ctx, s)
	f.svc.RunDueSchedules(ctx, time.Now())
	f.svc.RunDueSchedules(ctx, time.Now())
	ev, _ := f.svc.ScheduleEvents(viewer, "web", "nightly", 10)
	if len(ev) != 1 || ev[0].Status != store.ScheduleStarted || ev[0].ExecutionID == "" {
		t.Fatalf("events = %+v", ev)
	}
	ex, _ := f.store.GetExecution(ctx, ev[0].ExecutionID)
	if ex.Trigger != TriggerSchedule || ex.TriggeredByName != "nightly" || ex.TriggerID != s.ID || ex.Options["version"] != "1.0" || ex.TriggeredBy != nil {
		t.Fatalf("execution = %+v", ex)
	}

	// Missed while down: skip records misses; run-once runs a single catch-up.
	long := time.Now().Add(-3 * 24 * time.Hour)
	s, _ = f.store.GetScheduleByName(ctx, sv.ProjectID, "nightly")
	s.NextFireAt = &long
	s, _ = f.store.UpdateSchedule(ctx, s)
	f.svc.RunDueSchedules(ctx, time.Now())
	ev, _ = f.svc.ScheduleEvents(viewer, "web", "nightly", 10)
	// The three days before are missed. (Today's fire time can be on time,
	// when the test runs just after it.)
	missed := 0
	for _, e := range ev {
		if e.Status == store.ScheduleMissed {
			missed++
		}
	}
	if missed < 3 {
		t.Fatalf("skip events = %+v", ev)
	}
	startedBefore := len(ev) - missed
	recent := time.Now().Add(-5 * time.Minute).Truncate(time.Minute)
	in.Spec.Cron, in.Spec.Timezone = fmt.Sprintf("%d * * * *", recent.UTC().Minute()), "UTC"
	in.Spec.Misfire, in.Spec.MisfireGrace = store.MisfireRunOnce, jobs.Duration(time.Hour)
	if _, err := f.svc.UpdateSchedule(editor, "web", "nightly", in); err != nil {
		t.Fatal(err)
	}
	s, _ = f.store.GetScheduleByName(ctx, sv.ProjectID, "nightly")
	s.NextFireAt = &recent
	_, _ = f.store.UpdateSchedule(ctx, s)
	f.svc.RunDueSchedules(ctx, time.Now())
	ev, _ = f.svc.ScheduleEvents(viewer, "web", "nightly", 100)
	started := -startedBefore // only this phase's runs
	for _, e := range ev {
		if e.Status == store.ScheduleStarted {
			if started == -startedBefore && !strings.Contains(e.Message, "catch-up") {
				t.Errorf("catch-up message = %q", e.Message)
			}
			started++
		}
	}
	if started != 1 {
		t.Fatalf("run-once started %d runs: %+v", started, ev)
	}

	// Paused schedules aren't due.
	if v, err := f.svc.SetScheduleEnabled(editor, "web", "nightly", false); err != nil || v.NextFireAt != nil {
		t.Fatalf("disable: %+v %v", v, err)
	}
}

func TestWebhooks(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)
	ctx := context.Background()
	eq := "push"
	in := WebhookInput{Name: "on-push", Spec: triggers.WebhookSpec{Job: "deploy",
		Filters: []store.WebhookFilter{{Value: "${header.X-GitHub-Event}", Equals: &eq}},
		Options: map[string]string{"version": "${payload.after}", "env": "${query.env}"}}}
	wv, secret, err := f.svc.CreateWebhook(editor, "web", in)
	if err != nil || secret == "" || !strings.HasPrefix(wv.Path, "/api/v1/hooks/") || wv.Spec.Auth.Header != "X-Hub-Signature-256" {
		t.Fatalf("create = %+v %q %v", wv, secret, err)
	}
	token := strings.TrimPrefix(wv.Path, "/api/v1/hooks/")
	send := func(event, env string, body string, key string) HookResult {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(body))
		h := http.Header{"X-Github-Event": {event}, "X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(mac.Sum(nil))}}
		return f.svc.HandleHook(ctx, token, h, url.Values{"env": {env}}, []byte(body))
	}
	if r := send("push", "prod", `{"after":"abc"}`, "wrong"); r.Status != http.StatusUnauthorized {
		t.Fatalf("bad signature = %+v", r)
	}
	if r := send("ping", "prod", `{}`, secret); r.Status != http.StatusNoContent {
		t.Fatalf("filtered = %+v", r)
	}
	if r := send("push", "staging", `{"after":"abc"}`, secret); r.Status != http.StatusUnprocessableEntity || !strings.Contains(r.Message, "options.env") {
		t.Fatalf("invalid option = %+v", r)
	}
	if r := send("push", "prod", `{"before":"x"}`, secret); r.Status != http.StatusUnprocessableEntity || !strings.Contains(r.Message, "payload has no after") {
		t.Fatalf("missing payload field = %+v", r)
	}
	r := send("push", "prod", `{"after":"abc"}`, secret)
	if r.Status != http.StatusAccepted || r.ExecutionID == "" {
		t.Fatalf("accepted = %+v", r)
	}
	ex, _ := f.store.GetExecution(ctx, r.ExecutionID)
	if ex.Trigger != TriggerWebhook || ex.Options["version"] != "abc" || ex.Options["env"] != "prod" {
		t.Fatalf("execution = %+v", ex)
	}
	if r := f.svc.HandleHook(ctx, "nope", http.Header{}, nil, nil); r.Status != http.StatusNotFound {
		t.Fatalf("unknown = %+v", r)
	}
	ds, _ := f.svc.WebhookDeliveries(viewer, "web", "on-push", 10)
	if len(ds) != 5 || ds[0].Status != store.DeliveryAccepted || ds[4].Status != store.DeliveryRejected {
		t.Fatalf("deliveries = %+v", ds)
	}

	// A token webhook reading its secret from a generic credential.
	if _, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "hooks", Type: store.CredentialGeneric, Secrets: map[string]string{"A": "a-secret", "B": "b"}}); err != nil {
		t.Fatal(err)
	}
	in.Spec.Auth = triggers.WebhookAuth{Type: store.WebhookToken, Header: "X-Gitlab-Token", Credential: "hooks"}
	_, _, err = f.svc.UpdateWebhook(pa, "web", "on-push", in)
	if err == nil || !strings.Contains(err.Error(), "several secrets") {
		t.Fatalf("ambiguous key: %v", err)
	}
	in.Spec.Auth.Key = "A"
	in.Spec.Filters = nil
	if _, secret, err = f.svc.UpdateWebhook(pa, "web", "on-push", in); err != nil || secret != "" {
		t.Fatalf("update = %q %v", secret, err)
	}
	h := http.Header{"X-Gitlab-Token": {"a-secret"}}
	if r := f.svc.HandleHook(ctx, token, h, url.Values{"env": {"dev"}}, []byte(`{"after":"x"}`)); r.Status != http.StatusAccepted {
		t.Fatalf("token auth = %+v", r)
	}
	if _, err := f.svc.RotateHookSecret(editor, "web", "on-push"); err == nil {
		t.Fatal("rotated a credential's secret")
	}
}

func TestChains(t *testing.T) {
	f := newFixture(t)
	_, _, editor, _, viewer := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)
	ctx := context.Background()

	in := ChainRuleInput{Name: "build-deploy", Spec: triggers.ChainRuleSpec{From: "build", To: "deploy",
		Options: map[string]string{"version": "${parent.outputs.version}", "env": "${parent.option.env}"}}}
	bad := in
	bad.Spec.Options = map[string]string{"version": "${parent.outputs.nope}", "env": "${parent.option.token}"}
	_, err := f.svc.CreateChainRule(editor, "web", bad)
	if err == nil || !strings.Contains(err.Error(), "declares no output nope") || !strings.Contains(err.Error(), "aren't passed on") {
		t.Fatalf("bad rule: %v", err)
	}
	if _, err := f.svc.CreateChainRule(editor, "web", in); err != nil {
		t.Fatal(err)
	}
	back := ChainRuleInput{Name: "loop", Spec: triggers.ChainRuleSpec{From: "deploy", To: "build"}}
	_, err = f.svc.CreateChainRule(editor, "web", back)
	if err == nil || !strings.Contains(err.Error(), "deploy → build → deploy") {
		t.Fatalf("cycle: %v", err)
	}

	// The parent finishes: outputs are evaluated and the chain starts deploy.
	parent, err := f.svc.RunJob(editor, "web", "build", RunInput{Options: map[string][]string{"env": {"prod"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.UpsertStepResult(ctx, store.StepResult{ExecutionID: parent.ID, StepID: "build", NodeName: "web-01", Status: store.ResultSucceeded,
		Outputs: map[string]string{"version": "1.2"}}); err != nil {
		t.Fatal(err)
	}
	notes := f.svc.JobFinished(ctx, parent, store.ExecSucceeded)
	if len(notes) != 1 || !strings.HasPrefix(notes[0], "chain build-deploy started deploy") {
		t.Fatalf("notes = %v", notes)
	}
	got, _ := f.store.GetExecution(ctx, parent.ID)
	if got.Outputs["version"] != "1.2" || got.Outputs["env"] != "prod" {
		t.Fatalf("outputs = %v", got.Outputs)
	}
	links, err := f.svc.ExecutionChain(viewer, "web", parent.ID)
	if err != nil || len(links.Children) != 1 {
		t.Fatalf("chain = %+v %v", links, err)
	}
	child := links.Children[0]
	if child.Options["version"] != "1.2" || child.Options["env"] != "prod" || child.ChainDepth != 1 || child.Trigger != TriggerChain {
		t.Fatalf("child = %+v", child)
	}
	if l, _ := f.svc.ExecutionChain(viewer, "web", child.ID); l.Parent == nil || l.Parent.ID != parent.ID {
		t.Fatalf("parent link = %+v", l)
	}

	// Failed parents don't fire succeeded rules; unresolved outputs record a failure.
	if notes := f.svc.JobFinished(ctx, parent, store.ExecFailed); len(notes) != 0 {
		t.Fatalf("failed notes = %v", notes)
	}
	bare, _ := f.svc.RunJob(editor, "web", "build", RunInput{})
	notes = f.svc.JobFinished(ctx, bare, store.ExecSucceeded)
	if len(notes) != 2 || !strings.Contains(notes[0], "output version is absent") || !strings.HasPrefix(notes[1], "chain trigger failed: build-deploy") {
		t.Fatalf("unresolved notes = %v", notes)
	}
	// Depth limit.
	deep := parent
	deep.ChainDepth = triggers.MaxChainDepth
	if notes := f.svc.JobFinished(ctx, deep, store.ExecSucceeded); len(notes) != 1 || !strings.Contains(notes[0], "chains stop") {
		t.Fatalf("depth notes = %v", notes)
	}
}

func TestWebhookRateLimit(t *testing.T) {
	f := newFixture(t)
	_, _, editor, _, viewer := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)
	f.svc.SetWebhookRateLimit(60, 2)
	ctx := context.Background()
	wv, secret, err := f.svc.CreateWebhook(editor, "web", WebhookInput{Name: "hook", Spec: triggers.WebhookSpec{Job: "deploy",
		Auth: triggers.WebhookAuth{Type: store.WebhookToken}, Options: map[string]string{"version": "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimPrefix(wv.Path, "/api/v1/hooks/")
	send := func(key string) HookResult {
		return f.svc.HandleHook(ctx, token, http.Header{"Authorization": {"Bearer " + key}}, nil, []byte(`{}`))
	}

	// Requests without the secret don't use up the budget, and only some
	// of them are recorded.
	for range 30 {
		if r := send("wrong"); r.Status != http.StatusUnauthorized {
			t.Fatalf("bad secret = %+v", r)
		}
	}
	for i := range 2 {
		if r := send(secret); r.Status != http.StatusAccepted {
			t.Fatalf("request %d = %+v", i, r)
		}
	}
	r := send(secret)
	if r.Status != http.StatusTooManyRequests || r.RetryAfter != time.Second || !strings.Contains(r.Message, "rate limited") {
		t.Fatalf("over the limit = %+v", r)
	}
	ds, _ := f.svc.WebhookDeliveries(viewer, "web", "hook", 100)
	if len(ds) != noisePerMinute+2 {
		t.Fatalf("recorded %d deliveries, want %d", len(ds), noisePerMinute+2)
	}

	// Each webhook has its own budget; 0 turns the limit off.
	f.svc.SetWebhookRateLimit(0, 0)
	for range 5 {
		if r := send(secret); r.Status != http.StatusAccepted {
			t.Fatalf("without a limit = %+v", r)
		}
	}
}

func TestTriggersRejectLiteralSecretOptions(t *testing.T) {
	f := newFixture(t)
	_, _, editor, _, _ := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)

	// Webhooks must not accept static literals for secret options.
	_, _, err := f.svc.CreateWebhook(editor, "web", WebhookInput{
		Name: "bad-hook",
		Spec: triggers.WebhookSpec{
			Job:     "build",
			Auth:    triggers.WebhookAuth{Type: store.WebhookToken},
			Options: map[string]string{"token": "hardcoded-secret"},
		},
	})
	wantKind(t, err, KindValidation)

	if _, _, err := f.svc.CreateWebhook(editor, "web", WebhookInput{
		Name: "good-hook",
		Spec: triggers.WebhookSpec{
			Job:     "build",
			Auth:    triggers.WebhookAuth{Type: store.WebhookToken},
			Options: map[string]string{"token": "${payload.token}"},
		},
	}); err != nil {
		t.Fatalf("dynamic secret option on webhook failed: %v", err)
	}

	// Chain rules must not accept static literals for secret options.
	_, err = f.svc.CreateChainRule(editor, "web", ChainRuleInput{
		Name: "bad-chain",
		Spec: triggers.ChainRuleSpec{
			From:    "deploy",
			To:      "build",
			Options: map[string]string{"token": "hardcoded-secret"},
		},
	})
	wantKind(t, err, KindValidation)

	if _, err := f.svc.CreateChainRule(editor, "web", ChainRuleInput{
		Name: "good-chain",
		Spec: triggers.ChainRuleSpec{
			From:    "deploy",
			To:      "build",
			Options: map[string]string{"token": "${parent.option.version}"},
		},
	}); err != nil {
		t.Fatalf("dynamic secret option on chain rule failed: %v", err)
	}
}

func TestReliabilityValidationAndConcurrency(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, editor, op, _ := f.projectWithRoles()
	f.inventoryWithNodes(editor)
	f.triggerJobs(editor)
	ctx := context.Background()

	// 1. rateLimiter caps map size at maxBuckets under active flood.
	rl := newRateLimiter(60, 1)
	for i := range maxBuckets + 50 {
		rl.allow(string(rune(i)))
	}
	if len(rl.buckets) > maxBuckets {
		t.Fatalf("rateLimiter buckets = %d > %d", len(rl.buckets), maxBuckets)
	}

	// 2. fireSchedule catches up beyond 10,000 elapsed ticks.
	enabled := true
	sv, err := f.svc.CreateSchedule(editor, "web", ScheduleInput{
		Name: "catchup-many",
		Spec: triggers.ScheduleSpec{Job: "deploy", Cron: "* * * * *", Enabled: &enabled, Options: map[string]string{"version": "1.0"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sc, _ := f.store.GetSchedule(ctx, sv.ID)
	now := time.Now().UTC().Truncate(time.Minute)
	oldFire := now.Add(-14 * 24 * time.Hour) // >20,000 minute fires ago
	if ok, err := f.store.AdvanceSchedule(ctx, sc.ID, *sc.NextFireAt, &oldFire, oldFire); err != nil || !ok {
		t.Fatalf("AdvanceSchedule setup = %v, %v", ok, err)
	}
	sc.NextFireAt = &oldFire
	f.svc.fireSchedule(ctx, sc, now.Add(5*time.Second))
	updatedSc, _ := f.store.GetSchedule(ctx, sc.ID)
	if updatedSc.LastFireAt == nil || !updatedSc.LastFireAt.Equal(now) {
		t.Fatalf("LastFireAt after >20k ticks = %v, want %v", updatedSc.LastFireAt, now)
	}

	// 3. chainCycle ignores case, and step.job validation catches cycles/bad options.
	if cyc := chainCycle([]chainEdge{{from: "Build", to: "Deploy"}}, chainEdge{from: "deploy", to: "build"}); len(cyc) == 0 {
		t.Fatal("chainCycle missed case-insensitive cycle")
	}
	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "bad-step-opt", Spec: jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod"},
		Steps:   []jobs.Step{{Job: &jobs.JobAction{Name: "build", Options: map[string]string{"unknown": "x"}}}},
	}})
	wantKind(t, err, KindValidation)

	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "self-cycle", Spec: jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod"},
		Steps:   []jobs.Step{{Job: &jobs.JobAction{Name: "self-cycle"}}},
	}})
	wantKind(t, err, KindValidation)

	// 4. evalOutputs includes empty non-skipped node results (ambiguity) and omits secret options.
	ex, err := f.store.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: sv.ProjectID, Kind: store.KindJob, JobName: "build", Trigger: "manual",
		Options: map[string]string{"version": "1.2", "token": "****"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = f.store.UpsertStepResult(ctx, store.StepResult{ExecutionID: ex.ID, StepIndex: 0, StepID: "s1", NodeName: "web-01", Status: store.ResultSucceeded, Outputs: map[string]string{"v": "x"}, StartedAt: &now})
	_ = f.store.UpsertStepResult(ctx, store.StepResult{ExecutionID: ex.ID, StepIndex: 0, StepID: "s1", NodeName: "web-02", Status: store.ResultSucceeded, Outputs: map[string]string{}, StartedAt: &now})
	outs, warns := f.svc.evalOutputs(ctx, ex, jobs.Spec{
		Options: []jobs.Option{{Name: "token", Type: jobs.OptionSecret}},
		Outputs: map[string]string{"a": "${steps.s1.outputs.v}", "sec": "${option.token}"},
	})
	if _, ok := outs["a"]; ok {
		t.Fatalf("expected multi-node output ambiguity, got %v", outs)
	}
	if _, ok := outs["sec"]; ok || len(warns) != 2 {
		t.Fatalf("expected secret option omitted and 2 warnings, got outs=%v warns=%v", outs, warns)
	}

	// 5. disjoint node-list + node-filter fails RunJob validation.
	_, err = f.svc.CreateJob(pa, "web", JobInput{Name: "filtered", Spec: jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod"},
		Options: []jobs.Option{
			{Name: "nodes", Type: jobs.OptionNodeList},
			{Name: "filt", Type: jobs.OptionNodeFilter},
		},
		Steps: []jobs.Step{{Command: "true"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.RunJob(op, "web", "filtered", RunInput{Options: map[string][]string{"nodes": {"web-01"}, "filt": {"tags:db"}}})
	wantKind(t, err, KindValidation)
}
