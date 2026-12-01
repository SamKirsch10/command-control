package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/pkg/client"
)

func TestChainEndToEnd(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ssh := sshtest.Start(t)
	admin := e.user("root", true)
	ok := func(code int, body []byte, want int) {
		t.Helper()
		if code != want {
			t.Fatalf("status %d, want %d: %s", code, want, body)
		}
	}
	r1, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"})
	ok(r1.StatusCode(), r1.Body, 201)
	r2, _ := admin.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{
		Name: "key", Type: "ssh-key", Fields: &client.StringMap{"username": "deploy"}, Secrets: &client.StringMap{"private_key": ssh.ClientKey},
	})
	ok(r2.StatusCode(), r2.Body, 201)
	r3, _ := admin.CreateInventoryWithResponse(ctx, "web", client.CreateInventoryJSONRequestBody{Name: "prod", DefaultCredential: ptr("key"), DefaultPort: ptr(ssh.Port)})
	ok(r3.StatusCode(), r3.Body, 201)
	r4, _ := admin.CreateNodeWithResponse(ctx, "web", "prod", client.CreateNodeJSONRequestBody{Name: "web-01", Hostname: ssh.Host})
	ok(r4.StatusCode(), r4.Body, 201)

	build := client.JobSpec{
		Targets: client.JobTargets{Inventory: "prod"},
		Steps:   []client.JobStep{{Id: ptr("ver"), Command: ptr("echo '::set-output version=4.2'")}},
		Outputs: &client.StringMap{"version": "${steps.ver.outputs.version}"},
	}
	ship := client.JobSpec{
		Options: &[]client.JobOption{{Name: "version", Required: ptr(true)}},
		Targets: client.JobTargets{Inventory: "prod"},
		Steps:   []client.JobStep{{Command: ptr("echo shipping ${option.version}")}},
	}
	for name, sp := range map[string]client.JobSpec{"build": build, "ship": ship} {
		r, _ := admin.CreateJobWithResponse(ctx, "web", client.CreateJobJSONRequestBody{Name: name, Spec: sp})
		ok(r.StatusCode(), r.Body, 201)
	}
	rc, _ := admin.CreateChainRuleWithResponse(ctx, "web", client.CreateChainRuleJSONRequestBody{Name: "build-ship",
		Spec: client.ChainRuleSpec{From: "build", To: "ship", Options: &client.StringMap{"version": "${parent.outputs.version}"}}})
	ok(rc.StatusCode(), rc.Body, 201)
	rcy, _ := admin.CreateChainRuleWithResponse(ctx, "web", client.CreateChainRuleJSONRequestBody{Name: "back",
		Spec: client.ChainRuleSpec{From: "ship", To: "build"}})
	if rcy.StatusCode() != 400 || !strings.Contains(string(rcy.Body), "cycle") {
		t.Fatalf("cycle: %d %s", rcy.StatusCode(), rcy.Body)
	}

	// A schedule through the API, with its next fire times.
	rs, _ := admin.CreateScheduleWithResponse(ctx, "web", client.CreateScheduleJSONRequestBody{Name: "hourly",
		Spec: client.ScheduleSpec{Job: "build", Cron: "@hourly", Timezone: ptr("Europe/Berlin")}})
	ok(rs.StatusCode(), rs.Body, 201)
	if rs.JSON201.Upcoming == nil || len(*rs.JSON201.Upcoming) != 5 || rs.JSON201.NextFireAt == nil {
		t.Fatalf("schedule = %s", rs.Body)
	}
	rw, _ := admin.CreateWebhookWithResponse(ctx, "web", client.CreateWebhookJSONRequestBody{Name: "hook",
		Spec: client.WebhookSpec{Job: "ship", Auth: client.WebhookAuth{Type: client.WebhookAuthTypeHmacSha256}, Options: &client.StringMap{"version": "${payload.v}"}}})
	ok(rw.StatusCode(), rw.Body, 201)
	if rw.JSON201.Secret == nil || !strings.HasPrefix(rw.JSON201.Webhook.Url, "/api/v1/hooks/") {
		t.Fatalf("webhook = %s", rw.Body)
	}

	rr, _ := admin.RunJobWithResponse(ctx, "web", "build", client.RunJobJSONRequestBody{})
	ok(rr.StatusCode(), rr.Body, 201)
	var d *client.ExecutionDetail
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		r, _ := admin.GetExecutionWithResponse(ctx, "web", rr.JSON201.Id)
		if d = r.JSON200; d.Chained != nil {
			break
		}
	}
	if d.Status != client.ExecutionStatusSucceeded || d.Outputs == nil || (*d.Outputs)["version"] != "4.2" || d.Chained == nil {
		t.Fatalf("parent = %+v", d)
	}
	child := (*d.Chained)[0]
	var c *client.ExecutionDetail
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		r, _ := admin.GetExecutionWithResponse(ctx, "web", child.Id)
		if c = r.JSON200; c.FinishedAt != nil {
			break
		}
	}
	if c.Status != client.ExecutionStatusSucceeded || c.Options["version"] != "4.2" || c.Trigger != "chain" || deref(c.TriggerName) != "build-ship" ||
		deref(c.ParentExecution) != d.Id || deref(c.ChainDepth) != 1 {
		t.Fatalf("child = %+v", c)
	}
	out, _ := admin.GetExecutionOutputWithResponse(ctx, "web", d.Id, &client.GetExecutionOutputParams{})
	if !strings.Contains(string(out.Body), "chain build-ship started ship") {
		t.Fatalf("parent output = %s", out.Body)
	}
}
