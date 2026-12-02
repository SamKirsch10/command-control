package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// Job, sync and refresh steps (D-111), end to end on the built-in worker.
func TestActionSteps(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	ctx := withUser(t, e.st, "pa")
	bg := context.Background()
	targets := jobs.Targets{Inventory: "prod", Filter: "web-01"}
	mk := func(name string, sp jobs.Spec) {
		t.Helper()
		if sp.Targets.Inventory == "" {
			sp.Targets = targets
		}
		if _, err := e.ui.svc.CreateJob(ctx, "web", service.JobInput{Name: name, Spec: sp}); err != nil {
			t.Fatalf("job %s: %v", name, err)
		}
	}
	run := func(name string, opts map[string][]string) store.Execution {
		t.Helper()
		ex, err := e.ui.svc.RunJob(ctx, "web", name, service.RunInput{Options: opts})
		if err != nil {
			t.Fatalf("run %s: %v", name, err)
		}
		e.waitFinished(pa, ex.ID)
		ex, _ = e.st.GetExecution(bg, ex.ID)
		return ex
	}
	output := func(id string) string {
		t.Helper()
		_, body := e.do(pa, "GET", "/projects/web/executions/"+id+"/output.txt", nil)
		return body
	}
	who := []jobs.Option{{Name: "who", Required: true}}

	// Three levels deep on a worker that runs two at once: each waiting step
	// lends its slot, so the innermost job still gets one.
	mk("Leaf", jobs.Spec{Options: who, Steps: []jobs.Step{{ID: "hi", Command: "echo leaf ${option.who}"}},
		Outputs: map[string]string{"greeting": "hello-${option.who}"}})
	mk("Middle", jobs.Spec{Options: who, Steps: []jobs.Step{{ID: "call", Job: &jobs.JobAction{Name: "Leaf", Options: map[string]string{"who": "${option.who}"}}}},
		Outputs: map[string]string{"greeting": "${steps.call.outputs.greeting}"}})
	mk("Top", jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{
		{ID: "mid", Job: &jobs.JobAction{Name: "Middle", Options: map[string]string{"who": "world"}}},
		{ID: "show", Command: "echo got ${steps.mid.outputs.greeting} on ${node.name}"},
	}})
	top := run("Top", nil)
	out := output(top.ID)
	if top.Status != store.ExecSucceeded || !strings.Contains(out, "got hello-world on web-01") || !strings.Contains(out, "got hello-world on web-02") ||
		!strings.Contains(out, "running job Middle") || !strings.Contains(out, "Middle succeeded") {
		t.Fatalf("top: %s %s\n%s", top.Status, top.Error, out)
	}
	child, err := e.st.GetStepChild(bg, top.ID, 0)
	if err != nil || child.Trigger != service.TriggerStep || child.JobName != "Middle" || child.ChainDepth != 1 || child.Status != store.ExecSucceeded {
		t.Fatalf("child = %+v, %v", child, err)
	}
	if grand, err := e.st.GetStepChild(bg, child.ID, 0); err != nil || grand.JobName != "Leaf" || grand.ChainDepth != 2 {
		t.Fatalf("grandchild = %+v, %v", grand, err)
	}

	// A failing child fails the step, and later steps are skipped.
	mk("Boom", jobs.Spec{Steps: []jobs.Step{{Command: "exit 3"}}})
	mk("Caller", jobs.Spec{Steps: []jobs.Step{{ID: "call", Job: &jobs.JobAction{Name: "Boom"}}, {ID: "after", Command: "echo after"}}})
	caller := run("Caller", nil)
	if out := output(caller.ID); caller.Status != store.ExecFailed || !strings.Contains(out, "Boom failed") || strings.Contains(out, "web-01 | after") {
		t.Fatalf("caller: %s\n%s", caller.Status, out)
	}
	// A refresh of a static inventory fails the step with the reason.
	mk("Refresher", jobs.Spec{Steps: []jobs.Step{{ID: "r", Refresh: &jobs.RefreshAction{Inventory: "prod"}}}})
	if ex := run("Refresher", nil); ex.Status != store.ExecFailed || !strings.Contains(output(ex.ID), "only Ansible inventories sync") {
		t.Fatalf("refresher: %s\n%s", ex.Status, output(ex.ID))
	}

	// Canceling the parent cancels the child it waits for.
	mk("Slow", jobs.Spec{Steps: []jobs.Step{{Command: "sleep 30"}}})
	mk("Waiter", jobs.Spec{Steps: []jobs.Step{{ID: "w", Job: &jobs.JobAction{Name: "Slow"}}}})
	waiter, err := e.ui.svc.RunJob(ctx, "web", "Waiter", service.RunInput{})
	if err != nil {
		t.Fatal(err)
	}
	var slow store.Execution
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if slow, err = e.st.GetStepChild(bg, waiter.ID, 0); err == nil && slow.Status == store.ExecRunning {
			break
		}
	}
	if slow.Status != store.ExecRunning {
		t.Fatalf("the child didn't start: %+v", slow)
	}
	if err := e.ui.svc.CancelExecution(ctx, "web", waiter.ID); err != nil {
		t.Fatal(err)
	}
	e.waitFinished(pa, waiter.ID)
	e.waitFinished(pa, slow.ID)
	if slow, _ = e.st.GetExecution(bg, slow.ID); slow.Status != store.ExecCanceled {
		t.Fatalf("child after the parent's cancel: %s", slow.Status)
	}

	// Validation: retry and node-first don't fit action steps.
	_, err = e.ui.svc.CreateJob(ctx, "web", service.JobInput{Name: "Bad", Spec: jobs.Spec{Targets: targets,
		Strategy: jobs.Strategy{Order: jobs.OrderNodeFirst},
		Steps:    []jobs.Step{{ID: "x", Job: &jobs.JobAction{Name: "Leaf"}, OnError: jobs.OnErrorRetry, Retry: &jobs.Retry{Attempts: 2}}}}})
	if d := service.AsError(err).Details; len(d) < 2 {
		t.Fatalf("bad action step: %v", err)
	}
}

// A sync step moves the rest of the run to the commit it synced.
func TestSyncStep(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.setupTargets(pa)
	ctx := withUser(t, e.st, "pa")

	dir := t.TempDir()
	repo, _ := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.NewBranchReferenceName("main")}})
	wt, _ := repo.Worktree()
	commit := func(version string) {
		t.Helper()
		os.MkdirAll(filepath.Join(dir, "scripts"), 0o755)
		os.WriteFile(filepath.Join(dir, "scripts/version.sh"), []byte("#!/bin/sh\necho version "+version+"\n"), 0o644)
		wt.AddWithOptions(&git.AddOptions{All: true})
		if _, err := wt.Commit(version, &git.CommitOptions{Author: &object.Signature{Name: "alice", When: time.Now()}}); err != nil {
			t.Fatal(err)
		}
	}
	commit("v1")
	if _, _, err := e.ui.svc.CreateRepository(ctx, "web", service.RepositoryInput{Name: "infra", URL: dir, Ref: "main"}); err != nil {
		t.Fatal(err)
	}
	if rec, err := e.ui.svc.SyncRepository(ctx, "web", "infra"); err != nil || rec.Status != store.SyncSucceeded {
		t.Fatalf("first sync: %+v, %v", rec, err)
	}
	if _, err := e.ui.svc.CreateJob(ctx, "web", service.JobInput{Name: "Hourly", Spec: jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"},
		Steps: []jobs.Step{
			{ID: "pull", Sync: &jobs.SyncAction{Repository: "infra"}},
			{ID: "ver", Script: &jobs.Script{Path: "scripts/version.sh", Repository: "infra"}},
			{ID: "commit", Command: "echo at ${steps.pull.outputs.commit}"},
		}}}); err != nil {
		t.Fatal(err)
	}
	commit("v2") // not synced yet: the job's sync step picks it up
	ex, err := e.ui.svc.RunJob(ctx, "web", "Hourly", service.RunInput{})
	if err != nil {
		t.Fatal(err)
	}
	e.waitFinished(pa, ex.ID)
	ex, _ = e.st.GetExecution(context.Background(), ex.ID)
	_, out := e.do(pa, "GET", "/projects/web/executions/"+ex.ID+"/output.txt", nil)
	head, _ := repo.Head()
	if ex.Status != store.ExecSucceeded || !strings.Contains(out, "version v2") || strings.Contains(out, "version v1") ||
		!strings.Contains(out, "at "+head.Hash().String()) || ex.Repositories["infra"].Commit != head.Hash().String() {
		t.Fatalf("hourly: %s %s\n%s", ex.Status, ex.Error, out)
	}
}
