package storetest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testTriggers(t *testing.T, s store.Store) {
	ctx := context.Background()
	p := mustProject(t, s, "web")
	build, _ := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "build", Spec: json.RawMessage(`{}`)})
	deploy, _ := s.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "deploy", Spec: json.RawMessage(`{}`)})

	// Schedules: due, advanced exactly once.
	now := store.Now()
	due := now.Add(-time.Minute)
	sch, err := s.CreateSchedule(ctx, store.NewSchedule{ProjectID: p.ID, JobID: build.ID, Name: "nightly", Cron: "0 2 * * *", Timezone: "Europe/Berlin",
		Options: map[string]string{"env": "prod"}, Enabled: true, Misfire: store.MisfireRunOnce, MisfireGrace: time.Hour, NextFireAt: &due})
	if err != nil || sch.Options["env"] != "prod" || sch.MisfireGrace != time.Hour || !sch.NextFireAt.Equal(due) {
		t.Fatalf("CreateSchedule = %+v, %v", sch, err)
	}
	_, err = s.CreateSchedule(ctx, store.NewSchedule{ProjectID: p.ID, JobID: build.ID, Name: "nightly", Cron: "x", Misfire: store.MisfireSkip})
	wantErr(t, err, store.ErrConflict, "duplicate schedule name")
	later := now.Add(time.Hour)
	disabled, _ := s.CreateSchedule(ctx, store.NewSchedule{ProjectID: p.ID, JobID: build.ID, Name: "off", Cron: "* * * * *", Misfire: store.MisfireSkip, NextFireAt: &due})
	if list, _ := s.ListDueSchedules(ctx, now); len(list) != 1 || list[0].ID != sch.ID {
		t.Fatalf("ListDueSchedules = %+v (disabled ones aren't due)", list)
	}
	_ = disabled
	next := now.Add(24 * time.Hour)
	if ok, err := s.AdvanceSchedule(ctx, sch.ID, due, &next, due); !ok || err != nil {
		t.Fatalf("advance: %v %v", ok, err)
	}
	if ok, _ := s.AdvanceSchedule(ctx, sch.ID, due, &next, due); ok {
		t.Fatal("a fire time was advanced twice")
	}
	sch, _ = s.GetScheduleByName(ctx, p.ID, "nightly")
	if !sch.NextFireAt.Equal(next) || sch.LastFireAt == nil || !sch.LastFireAt.Equal(due) {
		t.Fatalf("after advance = %+v", sch)
	}
	sch.Cron, sch.Enabled, sch.NextFireAt = "0 3 * * *", false, nil
	if sch, err = s.UpdateSchedule(ctx, sch); err != nil || sch.Cron != "0 3 * * *" || sch.NextFireAt != nil {
		t.Fatalf("UpdateSchedule = %+v, %v", sch, err)
	}
	for _, st := range []string{store.ScheduleStarted, store.ScheduleMissed} {
		if err := s.CreateScheduleEvent(ctx, store.ScheduleEvent{ScheduleID: sch.ID, FireAt: due, Status: st}); err != nil {
			t.Fatal(err)
		}
	}
	if ev, _ := s.ListScheduleEvents(ctx, sch.ID, 10); len(ev) != 2 || ev[0].Status != store.ScheduleMissed {
		t.Fatalf("ListScheduleEvents = %+v", ev)
	}
	if l, _ := s.ListSchedulesByJob(ctx, build.ID); len(l) != 2 {
		t.Fatalf("ListSchedulesByJob = %d", len(l))
	}
	_ = later

	// Webhooks: found by token; deliveries keep the newest.
	cred, _ := s.CreateCredential(ctx, store.NewCredential{ID: store.NewID(), ProjectID: p.ID, Name: "hook", Type: store.CredentialGeneric, SecretData: "x"})
	eq := "push"
	wh, err := s.CreateWebhook(ctx, store.NewWebhook{ProjectID: p.ID, JobID: deploy.ID, Name: "on-push", Token: "tok-123", AuthType: store.WebhookHMAC,
		SecretCredentialID: &cred.ID, SecretKey: "SECRET", Filters: []store.WebhookFilter{{Value: "${header.X-GitHub-Event}", Equals: &eq}},
		Options: map[string]string{"commit": "${payload.after}"}, Enabled: true})
	if err != nil || len(wh.Filters) != 1 || *wh.Filters[0].Equals != "push" {
		t.Fatalf("CreateWebhook = %+v, %v", wh, err)
	}
	if got, err := s.GetWebhookByToken(ctx, "tok-123"); err != nil || got.ID != wh.ID {
		t.Fatalf("GetWebhookByToken = %+v, %v", got, err)
	}
	if n, _ := s.CountCredentialReferences(ctx, cred.ID); n != 1 {
		t.Errorf("credential references = %d, want 1", n)
	}
	for i := range 5 {
		d := store.WebhookDelivery{WebhookID: wh.ID, ReceivedAt: now, Status: store.DeliveryAccepted, HTTPStatus: 202, Message: fmt.Sprint(i)}
		if err := s.RecordWebhookDelivery(ctx, d, 3); err != nil {
			t.Fatal(err)
		}
	}
	if ds, _ := s.ListWebhookDeliveries(ctx, wh.ID, 10); len(ds) != 3 || ds[0].Message != "4" || ds[2].Message != "2" {
		t.Fatalf("deliveries = %+v", ds)
	}
	wh.Enabled = false
	if wh, err = s.UpdateWebhook(ctx, wh); err != nil || wh.Enabled || wh.Token != "tok-123" {
		t.Fatalf("UpdateWebhook = %+v, %v", wh, err)
	}

	// Chain rules both ways.
	cr, err := s.CreateChainRule(ctx, store.NewChainRule{ProjectID: p.ID, Name: "build-then-deploy", FromJobID: build.ID, ToJobID: deploy.ID,
		On: store.ChainOnSucceeded, Options: map[string]string{"version": "${parent.outputs.version}"}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if from, _ := s.ListChainRulesFrom(ctx, build.ID); len(from) != 1 || from[0].ID != cr.ID {
		t.Fatalf("ListChainRulesFrom = %+v", from)
	}
	if to, _ := s.ListChainRulesTo(ctx, deploy.ID); len(to) != 1 || to[0].Options["version"] == "" {
		t.Fatalf("ListChainRulesTo = %+v", to)
	}

	// Executions: outputs and chain links.
	parent, _ := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindJob, Spec: json.RawMessage(`{}`), Trigger: "manual"})
	if err := s.SetExecutionOutputs(ctx, parent.ID, map[string]string{"version": "1.2"}); err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: p.ID, Kind: store.KindJob, Spec: json.RawMessage(`{}`),
		Trigger: "chain", ParentExecutionID: &parent.ID, ChainDepth: 1, TriggerID: cr.ID})
	if err != nil || *child.ParentExecutionID != parent.ID || child.ChainDepth != 1 || child.TriggerID != cr.ID {
		t.Fatalf("child = %+v, %v", child, err)
	}
	if got, _ := s.GetExecution(ctx, parent.ID); got.Outputs["version"] != "1.2" {
		t.Fatalf("outputs = %+v", got.Outputs)
	}
	if kids, _ := s.ListChildExecutions(ctx, parent.ID); len(kids) != 1 || kids[0].ID != child.ID {
		t.Fatalf("ListChildExecutions = %+v", kids)
	}

	// Deleting a job deletes its triggers.
	if err := s.DeleteJob(ctx, deploy.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetWebhook(ctx, wh.ID); err == nil {
		t.Fatal("webhook survived its job")
	}
	if _, err := s.GetChainRule(ctx, cr.ID); err == nil {
		t.Fatal("chain rule survived its target job")
	}
}
