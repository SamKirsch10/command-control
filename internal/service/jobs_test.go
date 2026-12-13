package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

type fakeDispatcher struct {
	notified int
	canceled []string
}

func (d *fakeDispatcher) Notify() { d.notified++ }
func (d *fakeDispatcher) Cancel(_ context.Context, id string) (bool, error) {
	d.canceled = append(d.canceled, id)
	return true, nil
}

func (f *fixture) withExecution(t *testing.T) *fakeDispatcher {
	d := &fakeDispatcher{}
	logs, err := logstore.NewFS(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseExecution(d, logs, logstore.NewHub())
	return d
}

func (f *fixture) inventoryWithNodes(ctx context.Context) {
	f.t.Helper()
	if _, err := f.svc.CreateInventory(ctx, "web", InventoryInput{Name: "prod"}); err != nil {
		f.t.Fatal(err)
	}
	for _, n := range []string{"web-01", "web-02"} {
		if _, err := f.svc.CreateNode(ctx, "web", "prod", NodeInput{Name: n, Hostname: "10.0.0.1", Tags: []string{"web"}}); err != nil {
			f.t.Fatal(err)
		}
	}
}

func testSpec() jobs.Spec {
	return jobs.Spec{
		Options: []jobs.Option{
			{Name: "service", Type: jobs.OptionEnum, Choices: []string{"nginx", "php"}, Default: "nginx"},
			{Name: "count", Type: jobs.OptionInt, Required: true},
			{Name: "token", Type: jobs.OptionSecret},
			{Name: "nodes", Type: jobs.OptionNodeList},
		},
		Targets: jobs.Targets{Inventory: "prod", Filter: "tags:web"},
		Steps:   []jobs.Step{{Name: "Restart", Command: "systemctl restart ${option.service}"}},
	}
}

func TestJobCRUD(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, operator, viewer := f.projectWithRoles()
	f.inventoryWithNodes(editor)

	_, err := f.svc.CreateJob(operator, "web", JobInput{Name: "restart", Spec: testSpec()})
	wantKind(t, err, KindForbidden)

	bad := testSpec()
	bad.Targets.Inventory = "nope"
	bad.Steps[0].Command = "echo ${option.missing}"
	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "Bad/Name", Spec: bad})
	wantKind(t, err, KindValidation)
	fields := map[string]bool{}
	for _, d := range AsError(err).Details {
		fields[d.Field] = true
	}
	if !fields["name"] || !fields["spec.targets.inventory"] || !fields["spec.steps[0].command"] {
		t.Fatalf("details = %+v", AsError(err).Details)
	}

	j, err := f.svc.CreateJob(editor, "web", JobInput{Name: "restart", Description: "Restart it", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	if j.Version != 1 || j.Spec.Steps[0].ID != "restart" || j.Spec.Strategy.Parallelism != 1 {
		t.Fatalf("created = %+v", j)
	}
	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "restart", Spec: testSpec()})
	wantKind(t, err, KindConflict)

	sp := j.Spec
	sp.Strategy.Parallelism = 5
	desc := "Restart services"
	upd, err := f.svc.UpdateJob(editor, "web", "restart", JobUpdate{Description: &desc, Spec: &sp})
	if err != nil || upd.Version != 2 || upd.Spec.Strategy.Parallelism != 5 || upd.Description != desc {
		t.Fatalf("UpdateJob = %+v, %v", upd, err)
	}
	if list, err := f.svc.ListJobs(viewer, "web"); err != nil || len(list) != 1 {
		t.Fatalf("ListJobs = %+v, %v", list, err)
	}
	wantKind(t, f.svc.DeleteJob(viewer, "web", "restart"), KindForbidden)
	if err := f.svc.DeleteJob(pa, "web", "restart"); err != nil {
		t.Fatal(err)
	}
}

func TestRunJob(t *testing.T) {
	f := newFixture(t)
	_, _, editor, operator, viewer := f.projectWithRoles()
	d := f.withExecution(t)
	f.inventoryWithNodes(editor)
	if _, err := f.svc.CreateJob(editor, "web", JobInput{Name: "restart", Spec: testSpec()}); err != nil {
		t.Fatal(err)
	}

	_, err := f.svc.RunJob(viewer, "web", "restart", RunInput{Options: map[string][]string{"count": {"1"}}})
	wantKind(t, err, KindForbidden)

	_, err = f.svc.RunJob(operator, "web", "restart", RunInput{Options: map[string][]string{
		"service": {"apache"}, "nodes": {"web-01", "db-99"}, "bogus": {"x"},
	}})
	wantKind(t, err, KindValidation)
	fields := map[string]string{}
	for _, d := range AsError(err).Details {
		fields[d.Field] = d.Message
	}
	if !strings.Contains(fields["options.service"], "one of") || fields["options.count"] != "is required" ||
		!strings.Contains(fields["options.nodes"], "db-99") || fields["options.bogus"] == "" {
		t.Fatalf("option errors = %v", fields)
	}

	ex, err := f.svc.RunJob(operator, "web", "restart", RunInput{Options: map[string][]string{
		"count": {" 3 "}, "token": {"s3cret"}, "nodes": {"web-02"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if ex.Status != store.ExecQueued || ex.Options["service"] != "nginx" || ex.Options["count"] != "3" ||
		ex.Options["token"] != "****" || ex.Options["nodes"] != "web-02" || ex.TriggeredByName != "op" || d.notified != 1 {
		t.Fatalf("execution = %+v, notified %d", ex, d.notified)
	}
	pt, err := f.svc.keyring.Open(ex.SecretOptions, secrets.ExecutionAAD(ex.ID))
	if err != nil || !strings.Contains(string(pt), "s3cret") {
		t.Fatalf("sealed secret options: %q %v", pt, err)
	}

	// concurrency: skip refuses while one is pending.
	j, _ := f.svc.GetJob(editor, "web", "restart")
	sp := j.Spec
	sp.Concurrency = jobs.ConcurrencySkip
	if _, err := f.svc.UpdateJob(editor, "web", "restart", JobUpdate{Spec: &sp}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.RunJob(operator, "web", "restart", RunInput{Options: map[string][]string{"count": {"1"}}})
	wantKind(t, err, KindConflict)

	// Executions: listing, detail and cancel.
	list, _, err := f.svc.ListExecutions(viewer, "web", ExecutionFilter{Job: "restart"})
	if err != nil || len(list) != 1 {
		t.Fatalf("ListExecutions = %+v, %v", list, err)
	}
	v, err := f.svc.GetExecution(viewer, "web", ex.ID)
	if err != nil || v.Spec.Steps[0].ID != "restart" {
		t.Fatalf("GetExecution = %+v, %v", v, err)
	}
	wantKind(t, f.svc.CancelExecution(viewer, "web", ex.ID), KindForbidden)
	if err := f.svc.CancelExecution(operator, "web", ex.ID); err != nil || len(d.canceled) != 1 {
		t.Fatalf("cancel: %v %v", err, d.canceled)
	}

	// Executions are scoped to their project.
	admin := f.as("root", true)
	if _, err := f.svc.CreateProject(admin, "other", ""); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.GetExecution(admin, "other", ex.ID)
	wantKind(t, err, KindNotFound)
}

func TestRunJobNodeFilter(t *testing.T) {
	f := newFixture(t)
	_, _, editor, operator, _ := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	sp := testSpec()
	sp.Options = []jobs.Option{{Name: "limit", Type: jobs.OptionNodeFilter, Default: "web-01"}}
	sp.Steps[0].Command = "uptime"
	if _, err := f.svc.CreateJob(editor, "web", JobInput{Name: "restart", Spec: sp}); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"web-01 ||": "invalid filter", "name:db-*": "matches none"} {
		_, err := f.svc.RunJob(operator, "web", "restart", RunInput{Options: map[string][]string{"limit": {in}}})
		wantKind(t, err, KindValidation)
		if d := AsError(err).Details; len(d) != 1 || d[0].Field != "options.limit" || !strings.Contains(d[0].Message, want) {
			t.Fatalf("%q: details = %+v", in, d)
		}
	}
	for in, want := range map[string]string{"": "web-01", "name:web-02": "name:web-02"} {
		ex, err := f.svc.RunJob(operator, "web", "restart", RunInput{Options: map[string][]string{"limit": {in}}})
		if err != nil || ex.Options["limit"] != want {
			t.Fatalf("%q: options = %v, %v", in, ex.Options, err)
		}
	}
}

func TestRunAdhoc(t *testing.T) {
	f := newFixture(t)
	_, _, editor, operator, _ := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)

	_, err := f.svc.RunAdhoc(operator, "web", AdhocInput{Inventory: "prod", Command: "uptime"})
	wantKind(t, err, KindForbidden) // operators can run jobs but not arbitrary commands

	_, err = f.svc.RunAdhoc(editor, "web", AdhocInput{Inventory: "prod", Filter: "tags:", Command: ""})
	wantKind(t, err, KindValidation)
	fields := map[string]bool{}
	for _, d := range AsError(err).Details {
		fields[d.Field] = true
	}
	if !fields["command"] || !fields["filter"] {
		t.Fatalf("details = %+v", AsError(err).Details)
	}

	ex, err := f.svc.RunAdhoc(editor, "web", AdhocInput{Inventory: "prod", Filter: "web-01", Command: "uptime", Become: true})
	if err != nil {
		t.Fatal(err)
	}
	var sp jobs.Spec
	if err := json.Unmarshal(ex.Spec, &sp); err != nil || ex.Kind != store.KindAdhoc || sp.Steps[0].Command != "uptime" || !sp.Become ||
		sp.Strategy.NodeFailure != jobs.NodeFailureContinue {
		t.Fatalf("adhoc = %+v, spec %+v", ex, sp)
	}
}

func TestRetryAdhoc(t *testing.T) {
	f := newFixture(t)
	_, _, editor, operator, _ := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	ctx := context.Background()

	ex, err := f.svc.RunAdhoc(editor, "web", AdhocInput{Inventory: "prod", Filter: "tags:web", Command: "uptime", Parallelism: 3})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.RetryAdhoc(editor, "web", ex.ID, false)
	wantKind(t, err, KindConflict) // still queued

	// Simulate a finished run where web-02 failed.
	f.store.MarkExecutionDispatched(ctx, ex.ID, "w", store.Now())
	for i, n := range []string{"web-01", "web-02"} {
		f.store.CreateExecutionNode(ctx, store.ExecutionNode{ExecutionID: ex.ID, Name: n, Position: i, Hostname: "h", Status: store.ResultPending})
	}
	f.store.UpdateExecutionNode(ctx, store.ExecutionNode{ExecutionID: ex.ID, Name: "web-01", Status: store.ResultSucceeded})
	f.store.UpdateExecutionNode(ctx, store.ExecutionNode{ExecutionID: ex.ID, Name: "web-02", Status: store.ResultFailed})
	f.store.FinishExecution(ctx, ex.ID, store.ExecFailed, "1 of 2 nodes failed", store.Now())

	_, err = f.svc.RetryAdhoc(operator, "web", ex.ID, true)
	wantKind(t, err, KindForbidden)

	retry, err := f.svc.RetryAdhoc(editor, "web", ex.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	var sp jobs.Spec
	_ = json.Unmarshal(retry.Spec, &sp)
	if retry.RetryOf == nil || *retry.RetryOf != ex.ID || retry.Trigger != "retry" || sp.Targets.Filter != "name:web-02" ||
		sp.Steps[0].Command != "uptime" || sp.Strategy.Parallelism != 3 {
		t.Fatalf("retry = %+v, spec %+v", retry, sp)
	}
	all, err := f.svc.RetryAdhoc(editor, "web", ex.ID, false)
	_ = json.Unmarshal(all.Spec, &sp)
	if err != nil || sp.Targets.Filter != "tags:web" {
		t.Fatalf("retry all = %+v, %v", sp.Targets, err)
	}

	// Nothing failed: nothing to retry.
	f.store.MarkExecutionDispatched(ctx, all.ID, "w", store.Now())
	f.store.FinishExecution(ctx, all.ID, store.ExecSucceeded, "", store.Now())
	_, err = f.svc.RetryAdhoc(editor, "web", all.ID, true)
	wantKind(t, err, KindConflict)
}

func TestHostKeys(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	p, _ := f.store.GetProjectByName(context.Background(), "web")
	k, _ := f.store.CreateHostKey(context.Background(), store.NewHostKey{ProjectID: p.ID, Host: "h", Port: 22, PublicKey: "ssh-ed25519 AAAA", Fingerprint: "SHA256:x"})
	if list, err := f.svc.ListHostKeys(viewer, "web"); err != nil || len(list) != 1 {
		t.Fatalf("ListHostKeys = %+v, %v", list, err)
	}
	wantKind(t, f.svc.ForgetHostKey(editor, "web", k.ID), KindForbidden)
	if err := f.svc.ForgetHostKey(pa, "web", k.ID); err != nil {
		t.Fatal(err)
	}
	wantKind(t, f.svc.ForgetHostKey(pa, "web", k.ID), KindNotFound)
}

func TestRefreshStepPluginInventoryRBAC(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, _ := f.projectWithRoles()
	f.inventoryWithNodes(editor)

	if _, err := f.svc.CreateInventory(pa, "web", InventoryInput{
		Name: "aws", Kind: store.InventoryAnsiblePlugin,
		Source: inventory.Source{Plugin: "amazon.aws.aws_ec2", Config: map[string]any{"plugin": "amazon.aws.aws_ec2"}, Runtime: jobs.RuntimeHost},
	}); err != nil {
		t.Fatal(err)
	}

	refreshSpec := jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod"},
		Steps:   []jobs.Step{{ID: "r", Refresh: &jobs.RefreshAction{Inventory: "aws"}}},
	}
	_, err := f.svc.CreateJob(editor, "web", JobInput{Name: "refresh-plugin", Spec: refreshSpec})
	wantKind(t, err, KindForbidden)

	safeSpec := jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{Command: "true"}}}
	if _, err := f.svc.CreateJob(editor, "web", JobInput{Name: "refresh-plugin", Spec: safeSpec}); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.UpdateJob(editor, "web", "refresh-plugin", JobUpdate{Spec: &refreshSpec})
	wantKind(t, err, KindForbidden)

	if _, err := f.svc.UpdateJob(pa, "web", "refresh-plugin", JobUpdate{Spec: &refreshSpec}); err != nil {
		t.Fatal(err)
	}
}
