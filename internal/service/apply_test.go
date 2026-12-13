package service

import (
	"context"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
)

const applyDocs = `apiVersion: command-control/v1
kind: Inventory
metadata: {name: lab, description: The lab}
spec:
  default_username: deploy
  nodes:
    - {name: lab-02, hostname: 10.0.0.2, tags: [db]}
    - {name: lab-01, hostname: 10.0.0.1, tags: [web, web], attributes: {env: lab}}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: build}
spec:
  options: [{name: env, default: dev}]
  targets: {inventory: lab, filter: "tags:web"}
  steps: [{name: Build, command: "echo ::set-output version=1"}]
  outputs: {version: "${steps.build.outputs.version}"}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: ship}
spec:
  options: [{name: version, required: true}]
  targets: {inventory: lab}
  steps: [{command: "echo ${option.version}"}]
---
apiVersion: command-control/v1
kind: Schedule
metadata: {name: nightly}
spec: {job: build, cron: "0 3 * * *", timezone: Europe/Berlin, options: {env: prod}}
---
apiVersion: command-control/v1
kind: Webhook
metadata: {name: hook}
spec:
  job: ship
  auth: {type: token}
  filters: [{value: "${header.X-Event}", equals: push}]
  options: {version: "${payload.v}"}
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: build-ship}
spec: {from: build, to: ship, options: {version: "${parent.outputs.version}"}}
`

func actions(rs []ApplyResult) map[string]string {
	out := map[string]string{}
	for _, r := range rs {
		out[r.Kind+"/"+r.Name] = r.Action
	}
	return out
}

func TestApply(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, operator, viewer := f.projectWithRoles()
	f.withExecution(t)
	ctx := context.Background()
	files := []ApplyFile{{Path: "all.yaml", Content: []byte(applyDocs)}}

	_, err := f.svc.Apply(operator, "web", files, true)
	wantKind(t, err, KindForbidden)

	// A dry run plans everything and writes nothing.
	rs, err := f.svc.Apply(pa, "web", files, true)
	if err != nil {
		t.Fatal(err)
	}
	if a := actions(rs); len(a) != 6 || a["Job/build"] != ApplyCreated || a["ChainRule/build-ship"] != ApplyCreated {
		t.Fatalf("dry run = %v", a)
	}
	if list, _ := f.svc.ListJobs(viewer, "web"); len(list) != 0 {
		t.Fatal("a dry run wrote jobs")
	}

	rs, err = f.svc.Apply(pa, "web", files, false)
	if err != nil {
		t.Fatal(err)
	}
	secret := ""
	for _, r := range rs {
		if r.Kind == "Webhook" {
			secret = r.Secret
		}
	}
	if secret == "" {
		t.Fatal("no generated webhook secret")
	}
	p, _ := f.store.GetProjectByName(ctx, "web")
	inv, _ := f.store.GetInventoryByName(ctx, p.ID, "lab")
	if nodes, _ := f.store.ListNodes(ctx, inv.ID); len(nodes) != 2 || inv.DefaultUsername != "deploy" {
		t.Fatalf("inventory %+v nodes %+v", inv, nodes)
	}
	if tr, _ := f.svc.ListJobTriggers(viewer, "web", "build"); len(tr.Schedules) != 1 || len(tr.ChainsFrom) != 1 || tr.Schedules[0].Origin.FromGit() {
		t.Fatalf("triggers = %+v", tr)
	}

	// Applying the same files again changes nothing.
	rs, err = f.svc.Apply(editor, "web", files, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Action != ApplyUnchanged {
			t.Errorf("%s/%s is %s on a second apply:\n--- before\n%s--- after\n%s", r.Kind, r.Name, r.Action, r.Before, r.After)
		}
	}
	j, _ := f.store.GetJobByName(ctx, p.ID, "build")
	if j.Version != 1 {
		t.Fatalf("version %d after an unchanged apply", j.Version)
	}

	// A change updates just that resource, with a diffable before and after.
	changed := strings.Replace(applyDocs, `cron: "0 3 * * *"`, `cron: "0 4 * * *"`, 1)
	rs, _ = f.svc.Apply(editor, "web", []ApplyFile{{Path: "all.yaml", Content: []byte(changed)}}, false)
	for _, r := range rs {
		want := ApplyUnchanged
		if r.Kind == "Schedule" {
			want = ApplyUpdated
			if !strings.Contains(r.Before, "0 3 * * *") || !strings.Contains(r.After, "0 4 * * *") {
				t.Errorf("schedule diff:\n%s\n%s", r.Before, r.After)
			}
		}
		if r.Action != want {
			t.Errorf("%s/%s = %s, want %s", r.Kind, r.Name, r.Action, want)
		}
	}

	// All or nothing: one bad resource stops the rest, with file and line.
	bad := `apiVersion: command-control/v1
kind: Job
metadata: {name: fresh}
spec: {targets: {inventory: lab}, steps: [{command: "true"}]}
---
apiVersion: command-control/v1
kind: Job
metadata: {name: broken}
spec:
  targets: {inventory: nope}
  steps: [{script: {path: scripts/x.sh}}]
`
	_, err = f.svc.Apply(editor, "web", []ApplyFile{{Path: "bad.yaml", Content: []byte(bad)}}, false)
	wantKind(t, err, KindValidation)
	msg := err.Error()
	for _, want := range []string{"bad.yaml:6 Job/broken", "spec.targets.inventory", "script.repository: required"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q: %s", want, msg)
		}
	}
	if _, err := f.store.GetJobByName(ctx, p.ID, "fresh"); err == nil {
		t.Fatal("part of a failed apply was written")
	}

	// Resources from Git are refused.
	repoID := createRepoRow(t, f, p.ID)
	j.Origin = store.Origin{RepositoryID: &repoID, Path: ".command-control/jobs.yaml", Commit: "abc"}
	if _, err := f.store.UpdateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Apply(editor, "web", files, true)
	if err == nil || !strings.Contains(err.Error(), "job build is defined in repository infra") {
		t.Fatalf("git-owned: %v", err)
	}
}

func createRepoRow(t *testing.T, f *fixture, projectID string) string {
	t.Helper()
	r, err := f.store.CreateRepository(context.Background(), store.NewRepository{ID: store.NewID(), ProjectID: projectID, Name: "infra",
		URL: "https://example.com/infra.git", Ref: "main", ResourceDir: ".command-control"})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestApplyPluginInventoryRBAC(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, _ := f.projectWithRoles()
	f.inventoryWithNodes(editor)

	if _, err := f.svc.CreateInventory(pa, "web", InventoryInput{
		Name: "aws", Kind: store.InventoryAnsiblePlugin,
		Source: inventory.Source{Plugin: "amazon.aws.aws_ec2", Config: map[string]any{"plugin": "amazon.aws.aws_ec2"}, Runtime: jobs.RuntimeHost},
	}); err != nil {
		t.Fatal(err)
	}

	jobDoc := `apiVersion: command-control/v1
kind: Job
metadata: {name: refresh-aws}
spec:
  targets: {inventory: prod}
  steps:
    - refresh: {inventory: aws}
`
	_, err := f.svc.Apply(editor, "web", []ApplyFile{{Path: "job.yaml", Content: []byte(jobDoc)}}, false)
	wantKind(t, err, KindForbidden)

	invDoc := `apiVersion: command-control/v1
kind: Inventory
metadata: {name: aws}
spec:
  host_key_policy: insecure
`
	_, err = f.svc.Apply(editor, "web", []ApplyFile{{Path: "inv.yaml", Content: []byte(invDoc)}}, false)
	wantKind(t, err, KindForbidden)

	if _, err := f.svc.Apply(pa, "web", []ApplyFile{{Path: "job.yaml", Content: []byte(jobDoc)}}, false); err != nil {
		t.Fatal(err)
	}
}

func TestApplyDryRunKindChangeAndSyncRepoValidation(t *testing.T) {
	f := newFixture(t)
	_, _, editor, _, _ := f.projectWithRoles()
	f.inventoryWithNodes(editor)

	// dryRun must reject changing an existing static inventory to ansible-file.
	changeKindDoc := `apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  kind: ansible-file
  path: /tmp/hosts
`
	_, err := f.svc.Apply(editor, "web", []ApplyFile{{Path: "inv.yaml", Content: []byte(changeKindDoc)}}, true)
	wantKind(t, err, KindValidation)

	// Apply must reject st.Sync with empty or nonexistent repository.
	syncDoc := `apiVersion: command-control/v1
kind: Job
metadata: {name: sync-bad}
spec:
  targets: {inventory: prod}
  steps:
    - sync: {repository: missing-repo}
`
	_, err = f.svc.Apply(editor, "web", []ApplyFile{{Path: "job.yaml", Content: []byte(syncDoc)}}, true)
	wantKind(t, err, KindValidation)
}
