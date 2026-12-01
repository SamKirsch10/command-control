package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/triggers"
)

func TestAuditLog(t *testing.T) {
	f := newFixture(t)
	admin, pa, editor, operator, _ := f.projectWithRoles()
	f.withExecution(t)
	f.inventoryWithNodes(editor)
	ctx := context.Background()
	editorIP := auth.WithRequestIP(editor, "192.0.2.7")

	// Changes record who, from where, in which project.
	if _, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "api", Type: store.CredentialGeneric, Secrets: map[string]string{"TOKEN": "hunter2-secret"}}); err != nil {
		t.Fatal(err)
	}
	f.triggerJobs(editorIP)
	if _, err := f.svc.UpdateJob(editorIP, "web", "deploy", JobUpdate{Description: ptrTo("Deploys")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RunJob(operator, "web", "deploy", RunInput{Options: map[string][]string{"version": {"1"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateSchedule(editor, "web", ScheduleInput{Name: "nightly", Spec: triggers.ScheduleSpec{Job: "build", Cron: "@daily"}}); err != nil {
		t.Fatal(err)
	}
	// A run a schedule starts names the schedule.
	s, _ := f.store.GetScheduleByName(ctx, mustProjectID(t, f, "web"), "nightly")
	due := time.Now().Add(-5 * time.Second)
	s.NextFireAt = &due
	_, _ = f.store.UpdateSchedule(ctx, s)
	f.svc.RunDueSchedules(ctx, time.Now())

	_, _, err := f.svc.ListAuditEvents(editor, AuditFilter{})
	wantKind(t, err, KindForbidden)
	events, _, err := f.svc.ListAuditEvents(admin, AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}
	byAction := map[string][]store.AuditEvent{}
	for _, e := range events {
		byAction[e.Action] = append(byAction[e.Action], e)
		if b, _ := json.Marshal(e.Details); strings.Contains(string(b), "hunter2") {
			t.Fatalf("a secret reached the audit log: %+v", e)
		}
	}
	for _, a := range []string{"credential.create", "job.create", "job.update", "execution.start", "schedule.create", "inventory.create", "node.create"} {
		if len(byAction[a]) == 0 {
			t.Errorf("no %s event (have %v)", a, keys(byAction))
		}
	}
	if u := byAction["job.update"]; len(u) != 1 || u[0].ActorName != "ed" || u[0].SourceIP != "192.0.2.7" || u[0].ProjectName != "web" ||
		u[0].ResourceName != "deploy" || u[0].Details["version"] == nil {
		t.Fatalf("job.update = %+v", u)
	}
	var byUser, bySchedule bool
	for _, e := range byAction["execution.start"] {
		byUser = byUser || (e.ActorName == "op" && e.ActorType == store.ActorUser)
		bySchedule = bySchedule || (e.ActorName == "schedule nightly" && e.ActorType == store.ActorTrigger)
	}
	if !byUser || !bySchedule {
		t.Fatalf("execution.start actors = %+v", byAction["execution.start"])
	}

	// Filters, including action prefixes.
	if jobs, _, _ := f.svc.ListAuditEvents(admin, AuditFilter{Action: "job"}); len(jobs) != 3 {
		t.Fatalf("job.* = %d", len(jobs))
	}
	if eds, _, _ := f.svc.ListAuditEvents(admin, AuditFilter{Actor: "ed", Resource: "deploy"}); len(eds) != 2 {
		t.Fatalf("ed on deploy = %d", len(eds))
	}

	// Retention.
	if days, _ := f.svc.GetAuditRetention(admin); days != DefaultAuditRetentionDays {
		t.Fatalf("default retention = %d", days)
	}
	wantKind(t, f.svc.SetAuditRetention(pa, 30), KindForbidden)
	wantKind(t, f.svc.SetAuditRetention(admin, -1), KindValidation)
	if err := f.svc.SetAuditRetention(admin, 30); err != nil {
		t.Fatal(err)
	}
	old := store.AuditEvent{At: time.Now().Add(-40 * 24 * time.Hour), ActorName: "x", ActorType: store.ActorSystem, Action: "old.event"}
	if err := f.store.CreateAuditEvent(ctx, old); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.PruneAuditLog(ctx); err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if set, _, _ := f.svc.ListAuditEvents(admin, AuditFilter{Action: "settings.audit.update"}); len(set) != 1 || set[0].Details["retention_days"] != float64(30) {
		t.Fatalf("retention change = %+v", set)
	}
}

func ptrTo[T any](v T) *T { return &v }

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func mustProjectID(t *testing.T, f *fixture, name string) string {
	t.Helper()
	p, err := f.store.GetProjectByName(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}
