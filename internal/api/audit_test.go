package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/pkg/client"
)

func TestAuditAPI(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ssh := sshtest.Start(t)
	admin := e.user("root", true)
	alice := e.user("alice", false)

	admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"})
	admin.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{
		Name: "key", Type: "ssh-key", Fields: &client.StringMap{"username": "deploy"}, Secrets: &client.StringMap{"private_key": ssh.ClientKey},
	})
	admin.CreateInventoryWithResponse(ctx, "web", client.CreateInventoryJSONRequestBody{Name: "prod", DefaultCredential: ptr("key"), DefaultPort: ptr(ssh.Port)})
	admin.CreateNodeWithResponse(ctx, "web", "prod", client.CreateNodeJSONRequestBody{Name: "web-01", Hostname: ssh.Host})
	r, _ := admin.RunAdhocWithResponse(ctx, "web", client.RunAdhocJSONRequestBody{Inventory: "prod", Command: "true"})
	if r.StatusCode() != 201 {
		t.Fatalf("adhoc: %s", r.Body)
	}

	// The run decrypts the credential on behalf of root.
	var used []client.AuditEvent
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && len(used) == 0; time.Sleep(50 * time.Millisecond) {
		l, _ := admin.ListAuditEventsWithResponse(ctx, &client.ListAuditEventsParams{Action: ptr("credential.use")})
		used = l.JSON200.Items
	}
	if len(used) != 1 || used[0].Actor != "root" || used[0].Resource != "key" || used[0].Project != "web" || used[0].Details["execution"] != r.JSON201.Id {
		t.Fatalf("credential.use = %+v", used)
	}

	l, _ := admin.ListAuditEventsWithResponse(ctx, &client.ListAuditEventsParams{Project: ptr("web"), Limit: ptr(3)})
	if l.StatusCode() != 200 || len(l.JSON200.Items) != 3 || l.JSON200.NextCursor == nil {
		t.Fatalf("page 1: %s", l.Body)
	}
	l2, _ := admin.ListAuditEventsWithResponse(ctx, &client.ListAuditEventsParams{Project: ptr("web"), Cursor: l.JSON200.NextCursor})
	if len(l2.JSON200.Items) == 0 || l2.JSON200.Items[0].Id >= l.JSON200.Items[2].Id {
		t.Fatalf("page 2: %s", l2.Body)
	}
	if r, _ := alice.ListAuditEventsWithResponse(ctx, &client.ListAuditEventsParams{}); r.StatusCode() != 403 {
		t.Fatalf("non-admin: %d", r.StatusCode())
	}

	if r, _ := admin.UpdateAuditSettingsWithResponse(ctx, client.UpdateAuditSettingsJSONRequestBody{RetentionDays: 90}); r.StatusCode() != 200 {
		t.Fatalf("set retention: %s", r.Body)
	}
	if r, _ := admin.GetAuditSettingsWithResponse(ctx); r.JSON200.RetentionDays != 90 {
		t.Fatalf("retention = %s", r.Body)
	}
}
