package service

import (
	"testing"

	"github.com/samkirsch10/command-control/internal/triggers"
)

// Names of jobs and triggers may have capitals and spaces, and are unique
// ignoring case (D-104).
func TestReadableNames(t *testing.T) {
	f := newFixture(t)
	_, pa, editor, _, _ := f.projectWithRoles()
	f.inventoryWithNodes(editor)

	j, err := f.svc.CreateJob(editor, "web", JobInput{Name: "Deploy web (prod)", Spec: testSpec()})
	if err != nil {
		t.Fatal(err)
	}
	if j.Name != "Deploy web (prod)" {
		t.Fatalf("name = %q", j.Name)
	}
	if got, err := f.svc.GetJob(editor, "web", "deploy WEB (prod)"); err != nil || got.ID != j.ID {
		t.Fatalf("lookup ignoring case = %+v, %v", got.ID, err)
	}
	_, err = f.svc.CreateJob(editor, "web", JobInput{Name: "deploy web (PROD)", Spec: testSpec()})
	wantKind(t, err, KindConflict)

	for _, bad := range []string{"two  spaces", "a/b", "what?", "#1", "${x}", "New"} {
		_, err := f.svc.CreateJob(editor, "web", JobInput{Name: bad, Spec: testSpec()})
		wantKind(t, err, KindValidation)
	}

	spec := triggers.ScheduleSpec{Job: j.Name, Cron: "0 2 * * *", Options: map[string]string{"count": "1"}}
	if _, err := f.svc.CreateSchedule(editor, "web", ScheduleInput{Name: "Nightly deploy", Spec: spec}); err != nil {
		t.Fatal(err)
	}
	// Routes such as /schedules/preview would shadow these.
	_, err = f.svc.CreateSchedule(editor, "web", ScheduleInput{Name: "Preview", Spec: spec})
	wantKind(t, err, KindValidation)

	if _, err := f.svc.CreateCredential(pa, "web", CredentialInput{Name: "Deploy key", Type: "generic", Secrets: map[string]string{"A": "b"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateInventory(editor, "web", InventoryInput{Name: "Staging (EU)"}); err != nil {
		t.Fatal(err)
	}
	// Nodes keep identifier names: node filters and Ansible use them.
	_, err = f.svc.CreateNode(editor, "web", "Staging (EU)", NodeInput{Name: "web 01", Hostname: "10.0.0.1"})
	wantKind(t, err, KindValidation)
}
