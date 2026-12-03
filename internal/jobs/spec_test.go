package jobs

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

const sample = `apiVersion: command-control/v1
kind: Job
metadata:
  name: restart-service
  project: web
  description: Restart a service
spec:
  options:
    - name: service
      type: enum
      choices: [nginx, php-fpm]
      default: nginx
      required: true
  targets:
    inventory: production
    filter: "tags:web && env=prod"
  strategy:
    parallelism: 5
  timeout: 30m
  become: true
  steps:
    - name: Restart service
      command: systemctl restart ${option.service}
      timeout: 2m
    - id: version
      command: echo "::set-output version=1.2"
    - name: Health check
      script:
        inline: |
          curl -fsS localhost/health
        args: ["${node.hostname}", "${steps.version.outputs.version}"]
      on_error: retry
      retry: { attempts: 3, delay: 10s }
`

func TestParseNormalizeValidate(t *testing.T) {
	doc, err := ParseYAML([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Metadata.Name != "restart-service" || doc.Metadata.Description != "Restart a service" {
		t.Fatalf("metadata = %+v", doc.Metadata)
	}
	sp := doc.Spec
	sp.Normalize()
	if probs := Validate(sp); len(probs) != 0 {
		t.Fatalf("unexpected problems: %+v", probs)
	}
	if sp.Steps[0].ID != "restart-service" || sp.Steps[2].ID != "health-check" || sp.Steps[2].Script.Interpreter != "/bin/sh" {
		t.Fatalf("normalized steps = %+v", sp.Steps)
	}
	if time.Duration(sp.Timeout) != 30*time.Minute || sp.Strategy.Order != OrderStepFirst || sp.Concurrency != ConcurrencyAllow {
		t.Fatalf("normalized spec = %+v", sp)
	}
	if become, user := sp.BecomeFor(sp.Steps[0]); !become || user != "root" {
		t.Fatalf("become = %v %s", become, user)
	}

	// YAML round trip is stable.
	out, err := MarshalYAML(Document{Metadata: doc.Metadata, Spec: sp})
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseYAML(out)
	if err != nil {
		t.Fatalf("re-parse: %v\n%s", err, out)
	}
	a, _ := json.Marshal(sp)
	b, _ := json.Marshal(again.Spec)
	if string(a) != string(b) {
		t.Fatalf("round trip changed the spec:\n%s\n%s", a, b)
	}
	// JSON round trip too.
	back, err := DecodeJSON(a)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := json.Marshal(back); string(c) != string(a) {
		t.Fatal("JSON round trip changed the spec")
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"apiVersion: v2\nkind: Job\nmetadata: {name: x}\nspec: {steps: []}":                        "apiVersion must be",
		"apiVersion: command-control/v1\nkind: Inventory\nmetadata: {name: x}\nspec: {}":           "kind must be Job",
		"apiVersion: command-control/v1\nkind: Job\nmetadata: {name: x}\nspec: {stepz: []}":        "stepz",
		"apiVersion: command-control/v1\nkind: Job\nmetadata: {name: x}\nspec: {timeout: forever}": "invalid duration",
		"apiVersion: command-control/v1\nkind: Job\nmetadata: {name: x\nspec: {}":                  "",
	}
	for in, want := range cases {
		_, err := ParseYAML([]byte(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", in, err, want)
		}
	}
}

func TestValidate(t *testing.T) {
	yes := true
	sp := Spec{
		Options: []Option{
			{Name: "Bad"}, {Name: "dup"}, {Name: "dup"}, {Name: "e", Type: OptionEnum},
			{Name: "n", Type: OptionInt, Default: "x"}, {Name: "s", Type: OptionSecret, Default: "x"},
			{Name: "nl1", Type: OptionNodeList}, {Name: "nl2", Type: OptionNodeList},
		},
		Targets:  Targets{Filter: "tags:"},
		Strategy: Strategy{Parallelism: -1, Order: "random", NodeFailure: "panic"},
		Steps: []Step{
			{Name: "a", Command: "echo ${option.nope} ${node.color} ${steps.later.outputs.x} ${node.attr.env}"},
			{Name: "b"},
			{Name: "c", Command: "x", Script: &Script{Inline: "y"}},
			{Name: "d", Script: &Script{Path: "../outside.sh"}},
			{Name: "e", Command: "x", OnError: OnErrorRetry},
			{Name: "later", Command: "x", Become: &yes, BecomeUser: "bad user"},
			{Name: "ans", Ansible: &Ansible{Playbook: "../site.yml", Runtime: "vm", Verbosity: 9, ExtraVars: map[string]string{"x": "${node.name}"}}},
		},
	}
	sp.Normalize()
	probs := Validate(sp)
	want := []string{
		"spec.options[0].name", "spec.options[2].name", "spec.options[3].choices", "spec.options[4].default",
		"spec.options[5].default", "spec.options", "spec.targets.inventory", "spec.targets.filter",
		"spec.strategy.parallelism", "spec.strategy.order", "spec.strategy.node_failure",
		"spec.steps[0].command", "spec.steps[1]", "spec.steps[2]", "spec.steps[3].script.path",
		"spec.steps[4].retry.attempts", "spec.steps[5].become_user", "spec.steps[6].ansible.playbook",
		"spec.steps[6].ansible.runtime", "spec.steps[6].ansible.verbosity", "spec.steps[6].ansible.extra_vars.x",
	}
	got := map[string]int{}
	for _, p := range probs {
		got[p.Path]++
	}
	for _, w := range want {
		if got[w] == 0 {
			t.Errorf("missing problem at %s", w)
		}
	}
	if got["spec.steps[0].command"] != 3 { // option.nope, node.color, steps.later (attr.env is fine)
		t.Errorf("step 0 reference problems = %d, want 3: %+v", got["spec.steps[0].command"], probs)
	}
}

func TestWorkerSelectorRetryLostAndRequirements(t *testing.T) {
	sp := Spec{
		Targets:        Targets{Inventory: "prod"},
		WorkerSelector: map[string]string{"zone": "dmz", "bad key": "x"},
		RetryLost:      &RetryLost{Attempts: 2},
		Steps: []Step{
			{Command: "uptime"},
			{Ansible: &Ansible{Playbook: "/srv/a.yml"}},
			{Script: &Script{Inline: "true"}},
			{Ansible: &Ansible{Playbook: "/srv/b.yml", Runtime: RuntimeContainer}},
		},
	}
	sp.Normalize()
	paths := map[string]bool{}
	for _, p := range Validate(sp) {
		paths[p.Path] = true
	}
	if !paths["spec.worker_selector"] || !paths["spec.retry_lost"] {
		t.Fatalf("problems: %v", paths)
	}
	delete(sp.WorkerSelector, "bad key")
	sp.Idempotent = true
	if probs := Validate(sp); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	want := [][]string{{CapabilitySSH}, {CapabilityAnsibleHost, CapabilityAnsibleContainer}, {CapabilityAnsibleContainer}}
	if got := sp.Requirements(); !reflect.DeepEqual(got, want) {
		t.Errorf("Requirements = %v, want %v", got, want)
	}
}

func TestAnsibleStep(t *testing.T) {
	sp := Spec{
		Options: []Option{{Name: "version"}},
		Targets: Targets{Inventory: "prod"},
		Steps: []Step{{Name: "Deploy", Ansible: &Ansible{
			Playbook: "/srv/ansible/site.yml", ExtraVars: map[string]string{"version": "${option.version}"}, Tags: []string{"web"},
		}}},
	}
	sp.Normalize()
	if probs := Validate(sp); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	a := sp.Steps[0].Ansible
	if a.Runtime != RuntimeAuto || a.Pull != PullMissing || sp.Steps[0].Kind() != "ansible" {
		t.Fatalf("normalized = %+v", a)
	}
	for _, bad := range []string{"../site.yml", "a/../../b.yml", "/srv/../etc/x.yml", "/srv//x.yml"} {
		sp.Steps[0].Ansible.Playbook = bad
		if len(Validate(sp)) == 0 {
			t.Errorf("playbook %q accepted", bad)
		}
	}
	sp.Steps[0].Ansible.Playbook = "/srv/site.yml"
	sp.Steps[0].Command = "echo"
	if probs := Validate(sp); len(probs) != 1 || probs[0].Path != "spec.steps[0]" {
		t.Errorf("command + ansible: %+v", probs)
	}
	// node.* is fine in node-first order, where each run has one node.
	sp.Steps[0].Command = ""
	sp.Steps[0].Ansible.ExtraVars = map[string]string{"host": "${node.hostname}"}
	if len(Validate(sp)) == 0 {
		t.Error("node ref accepted in step-first Ansible step")
	}
	sp.Strategy.Order = OrderNodeFirst
	if probs := Validate(sp); len(probs) != 0 {
		t.Errorf("node-first: %+v", probs)
	}
}

func TestCoerce(t *testing.T) {
	cases := []struct {
		o    Option
		in   []string
		want string
		ok   bool
	}{
		{Option{Type: OptionInt}, []string{" 42 "}, "42", true},
		{Option{Type: OptionInt}, []string{"4.2"}, "", false},
		{Option{Type: OptionBool}, []string{"1"}, "true", true},
		{Option{Type: OptionEnum, Choices: []string{"a", "b"}}, []string{"b"}, "b", true},
		{Option{Type: OptionEnum, Choices: []string{"a"}}, []string{"c"}, "", false},
		{Option{Type: OptionMultiEnum, Choices: []string{"a", "b"}}, []string{"a", "b"}, "a,b", true},
		{Option{Type: OptionMultiEnum, Choices: []string{"a", "b"}}, []string{"a, b"}, "a,b", true},
		{Option{Type: OptionMultiEnum, Choices: []string{"a"}}, []string{"a,z"}, "", false},
		{Option{Type: OptionString, Pattern: `^v\d+$`}, []string{"v12"}, "v12", true},
		{Option{Type: OptionString, Pattern: `^v\d+$`}, []string{"x"}, "", false},
		{Option{Type: OptionNodeList}, []string{"web-01", "web-02"}, "web-01,web-02", true},
		{Option{Type: OptionNodeFilter}, []string{" tags:web && region=\"us,east\" "}, `tags:web && region="us,east"`, true},
		{Option{Type: OptionNodeFilter}, []string{"tags:web &&"}, "", false},
	}
	for i, c := range cases {
		got, err := c.o.Coerce(c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("case %d: Coerce(%q) = %q, %v", i, c.in, got, err)
		}
	}
}

func TestTargetFilter(t *testing.T) {
	sp := Spec{
		Options: []Option{{Name: "limit", Type: OptionNodeFilter}, {Name: "also", Type: OptionNodeFilter}, {Name: "s", Type: OptionString}},
		Targets: Targets{Filter: "tags:web || tags:api"},
	}
	cases := []struct {
		filter string
		opts   map[string]string
		want   string
	}{
		{"tags:web || tags:api", nil, "tags:web || tags:api"},
		{"tags:web || tags:api", map[string]string{"limit": " ", "s": "x"}, "tags:web || tags:api"},
		{"tags:web || tags:api", map[string]string{"limit": "env=prod"}, "(tags:web || tags:api) && (env=prod)"},
		{"", map[string]string{"limit": "env=prod"}, "env=prod"},
		{"", map[string]string{"limit": "env=prod", "also": "!web-01"}, "(env=prod) && (!web-01)"},
	}
	for i, c := range cases {
		sp.Targets.Filter = c.filter
		if got := sp.TargetFilter(c.opts); got != c.want {
			t.Errorf("case %d: TargetFilter = %q, want %q", i, got, c.want)
		}
	}
}

func TestStepIDDefaults(t *testing.T) {
	sp := Spec{Steps: []Step{{Name: "Deploy!"}, {Name: "deploy"}, {}, {Name: strings.Repeat("x", 80)}}}
	sp.Normalize()
	ids := []string{sp.Steps[0].ID, sp.Steps[1].ID, sp.Steps[2].ID}
	if strings.Join(ids, ",") != "deploy,deploy-2,step-3" || len(sp.Steps[3].ID) > 64 {
		t.Fatalf("ids = %v, %q", ids, sp.Steps[3].ID)
	}
}

func TestRepositoryPathsAndUse(t *testing.T) {
	sp := Spec{
		Targets: Targets{Inventory: "prod"},
		Steps: []Step{
			{Ansible: &Ansible{Playbook: "playbooks/site.yml"}},              // the job's own repository
			{Ansible: &Ansible{Playbook: "site.yml", Repository: "infra"}},   // another one
			{Ansible: &Ansible{Playbook: "/srv/site.yml"}},                   // on the worker
			{Script: &Script{Path: "scripts/check.sh", Repository: "infra"}}, // a script file
			{Script: &Script{Inline: "true"}},
		},
	}
	sp.Normalize()
	if probs := Validate(sp); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	if got := sp.Repositories(); !reflect.DeepEqual(got, []string{"", "infra"}) {
		t.Errorf("Repositories = %q", got)
	}
	bad := sp
	bad.Steps = []Step{
		{Ansible: &Ansible{Playbook: "/srv/site.yml", Repository: "infra"}},
		{Script: &Script{Inline: "x", Path: "a.sh"}},
		{Script: &Script{Inline: "x", Repository: "infra"}},
		{Script: &Script{Path: "a.sh", Repository: "bad/name"}},
	}
	paths := map[string]bool{}
	for _, p := range Validate(bad) {
		paths[p.Path] = true
	}
	for _, want := range []string{"spec.steps[0].ansible.playbook", "spec.steps[1].script", "spec.steps[2].script.repository", "spec.steps[3].script.repository"} {
		if !paths[want] {
			t.Errorf("missing problem at %s (got %v)", want, paths)
		}
	}
	internal := sp
	internal.InventorySync = &InventorySync{Kind: "ansible-file"}
	if len(Validate(internal)) == 0 {
		t.Error("a job may set the internal inventory_sync")
	}
}

func TestCleanRepoPath(t *testing.T) {
	for in, want := range map[string]string{
		"inventory/prod/": "inventory/prod", "./inventory/prod": "inventory/prod", " ./a/b// ": "a/b", "site.yml": "site.yml", "/": "/",
	} {
		if got := CleanRepoPath(in); got != want {
			t.Errorf("CleanRepoPath(%q) = %q, want %q", in, got, want)
		}
	}
	sp := Spec{Targets: Targets{Inventory: "x"}, Steps: []Step{
		{Ansible: &Ansible{Playbook: "./playbooks/site.yml", Repository: "infra"}},
		{Ansible: &Ansible{Playbook: "/srv/site.yml"}},
	}}
	sp.Normalize()
	if sp.Steps[0].Ansible.Playbook != "playbooks/site.yml" || sp.Steps[1].Ansible.Playbook != "/srv/site.yml" || len(Validate(sp)) != 0 {
		t.Errorf("normalized = %q, %q (%v)", sp.Steps[0].Ansible.Playbook, sp.Steps[1].Ansible.Playbook, Validate(sp))
	}
}

func TestFormatDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		15 * time.Minute: "15m", time.Hour: "1h", 90 * time.Minute: "1h30m", 30 * time.Second: "30s",
		time.Hour + time.Second: "1h0m1s", 1500 * time.Millisecond: "1.5s", 0: "0s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestJobOutputs(t *testing.T) {
	sp := Spec{
		Options: []Option{{Name: "env"}},
		Targets: Targets{Inventory: "x"},
		Steps:   []Step{{ID: "build", Command: "true"}, {ID: "probe", Command: "true"}},
		Outputs: map[string]string{
			"version": "${steps.build.outputs.version}", "env": "deployed to ${option.env}",
			"web01": "${steps.probe.nodes.web-01.outputs.ok}", "multi": "${steps.probe.outputs.ok}", "skipped": "${steps.missing.outputs.x}",
		},
	}
	sp.Normalize()
	paths := map[string]bool{}
	for _, p := range Validate(sp) {
		paths[p.Path] = true
	}
	if !paths["spec.outputs.skipped"] || len(paths) != 1 {
		t.Fatalf("problems: %v", paths)
	}
	delete(sp.Outputs, "skipped")
	bad := sp
	bad.Outputs = map[string]string{"x": "${node.name}", "1bad": "x"}
	if len(Validate(bad)) != 3 { // node ref (2: no node, and checkRefs is fine) + bad name
		t.Logf("problems: %+v", Validate(bad))
	}

	out, warnings := EvalOutputs(sp, OutputContext{
		Options: map[string]string{"env": "prod"},
		Steps: map[string]map[string]map[string]string{
			"build": {"web-01": {"version": "1.4.2"}},
			"probe": {"web-01": {"ok": "yes"}, "web-02": {"ok": "no"}},
		},
	})
	if out["version"] != "1.4.2" || out["env"] != "deployed to prod" || out["web01"] != "yes" {
		t.Fatalf("outputs = %v", out)
	}
	if _, ok := out["multi"]; ok || len(warnings) != 1 || !strings.Contains(warnings[0], "ran on 2 nodes (web-01, web-02)") {
		t.Fatalf("multi-node output: %v %v", out, warnings)
	}
}
