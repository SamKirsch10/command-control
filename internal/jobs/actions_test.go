package jobs

import (
	"strings"
	"testing"
)

func TestActionSteps(t *testing.T) {
	sp := Spec{
		Targets: Targets{Inventory: "prod"},
		Options: []Option{{Name: "version"}},
		Steps: []Step{
			{ID: "pull", Sync: &SyncAction{Repository: "infra"}},
			{ID: "deploy", Job: &JobAction{Name: "Deploy web app", Options: map[string]string{"version": "${option.version}", "commit": "${steps.pull.outputs.commit}"}}},
			{ID: "inv", Refresh: &RefreshAction{Inventory: "AWS (EU)"}},
			{ID: "after", Command: "echo ${steps.deploy.outputs.url}"},
		},
	}
	sp.Normalize()
	if probs := Validate(sp); len(probs) != 0 {
		t.Fatalf("problems: %+v", probs)
	}
	if got := sp.Repositories(); len(got) != 1 || got[0] != "infra" {
		t.Errorf("Repositories = %q", got)
	}
	needs := false
	for _, alts := range sp.Requirements() {
		needs = needs || (len(alts) == 1 && alts[0] == CapabilityActions)
	}
	if !needs {
		t.Errorf("Requirements = %v", sp.Requirements())
	}
	if k := sp.Steps[1].Kind(); k != "job" || !sp.Steps[1].IsAction() || sp.Steps[3].IsAction() {
		t.Errorf("kind = %s", k)
	}

	bad := sp
	bad.Strategy.Order = OrderNodeFirst
	bad.Steps = []Step{
		{ID: "a", Job: &JobAction{Name: "x/y", Options: map[string]string{"Bad Name": "1", "who": "${node.name}"}}, OnError: OnErrorRetry, Retry: &Retry{Attempts: 2}},
		{ID: "b", Sync: &SyncAction{}, Command: "echo"},
		{ID: "c", Refresh: &RefreshAction{}, OnError: OnErrorFail},
	}
	paths := map[string]bool{}
	for _, p := range Validate(bad) {
		paths[p.Path] = true
	}
	for _, want := range []string{"spec.steps[0]", "spec.steps[0].on_error", "spec.steps[0].job.name", "spec.steps[0].job.options.Bad Name",
		"spec.steps[0].job.options.who", "spec.steps[1]", "spec.steps[2].refresh.inventory"} {
		if !paths[want] {
			t.Errorf("missing problem at %s (got %v)", want, paths)
		}
	}
}

func TestStepOutputAgreeingNodes(t *testing.T) {
	same := map[string]map[string]string{"web-01": {"v": "1"}, "web-02": {"v": "1"}}
	if v, why := StepOutput(same, "deploy", "v"); v != "1" || why != "" {
		t.Errorf("agreeing nodes = %q, %q", v, why)
	}
	differ := map[string]map[string]string{"web-01": {"v": "1"}, "web-02": {"v": "2"}}
	if _, why := StepOutput(differ, "deploy", "v"); !strings.Contains(why, "name one") {
		t.Errorf("differing nodes: %q", why)
	}
	if _, why := StepOutput(nil, "deploy", "v"); !strings.Contains(why, "didn't run") {
		t.Errorf("no nodes: %q", why)
	}
}
