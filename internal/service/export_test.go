package service

import (
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/gitsync"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/triggers"
)

// Export, commit, adopt: local resources move into a repository and keep
// their identity (D-112).
func TestExportAndAdopt(t *testing.T) {
	f := newFixture(t)
	f.withExecution(t)
	_, pa, editor, _, viewer := f.projectWithRoles()
	f.inventoryWithNodes(editor)
	mirrors, err := gitsync.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.UseGit(mirrors, GitOptions{AllowLocalURLs: true})

	spec := testSpec()
	job, err := f.svc.CreateJob(editor, "web", JobInput{Name: "Deploy web app", Description: "Ship it", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	sched, err := f.svc.CreateSchedule(editor, "web", ScheduleInput{Name: "Nightly", Spec: triggers.ScheduleSpec{Job: "Deploy web app", Cron: "0 2 * * *",
		Options: map[string]string{"count": "1"}}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.svc.CreateJob(editor, "web", JobInput{Name: "Unrelated", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}

	// Export: everything, or what's named.
	all, err := f.svc.Export(viewer, "web", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kind: Inventory", "name: prod", "kind: Job", "name: Deploy web app", "description: Ship it", "kind: Schedule", "name: Unrelated"} {
		if !strings.Contains(all, want) {
			t.Fatalf("export lacks %q:\n%s", want, all)
		}
	}
	some, err := f.svc.Export(viewer, "web", []string{"job/deploy WEB app", "schedules"})
	if err != nil || strings.Contains(some, "Unrelated") || strings.Contains(some, "kind: Inventory") || !strings.Contains(some, "kind: Schedule") {
		t.Fatalf("named export: %v\n%s", err, some)
	}
	if _, err := f.svc.Export(viewer, "web", []string{"bogus/x"}); AsError(err).Kind != KindValidation {
		t.Fatalf("bad kind: %v", err)
	}
	if _, err := f.svc.Export(viewer, "web", []string{"job/missing"}); AsError(err).Kind != KindNotFound {
		t.Fatalf("missing job: %v", err)
	}

	// Commit the export; a plain sync refuses to take over local resources.
	src := newGitSource(t)
	src.write(".command-control/web.yaml", some)
	src.commit("move to git")
	if _, _, err := f.svc.CreateRepository(pa, "web", RepositoryInput{Name: "infra", URL: src.dir}); err != nil {
		t.Fatal(err)
	}
	rec, _ := f.svc.SyncRepository(editor, "web", "infra")
	if rec.Status != store.SyncFailed || !strings.Contains(rec.Error, "already exists locally") {
		t.Fatalf("plain sync = %+v", rec)
	}
	if _, err := f.svc.AdoptRepository(editor, "web", "infra"); AsError(err).Kind != KindForbidden {
		t.Fatalf("editors can't adopt: %v", err)
	}
	rec, err = f.svc.AdoptRepository(pa, "web", "infra")
	if err != nil || rec.Status != store.SyncSucceeded || len(rec.Summary.Adopted) != 2 || len(rec.Summary.Created)+len(rec.Summary.Updated)+len(rec.Summary.Deleted) != 0 {
		t.Fatalf("adopting sync = %+v, %v", rec, err)
	}
	j, _ := f.svc.GetJob(viewer, "web", "Deploy web app")
	if j.ID != job.ID || j.OriginRepository != "infra" {
		t.Fatalf("adopted job = %s from %q, want %s from infra", j.ID, j.OriginRepository, job.ID)
	}
	if s, _ := f.svc.GetSchedule(viewer, "web", "Nightly"); s.ID != sched.ID || s.OriginRepository != "infra" {
		t.Fatalf("adopted schedule = %+v", s)
	}
	if u, err := f.svc.GetJob(viewer, "web", "Unrelated"); err != nil || u.ID != other.ID || u.OriginRepository != "" {
		t.Fatalf("an unrelated local job was touched: %+v, %v", u, err)
	}
	// From now on the repository manages them; later syncs are ordinary.
	if _, err := f.svc.UpdateJob(editor, "web", "Deploy web app", JobUpdate{Spec: &spec}); AsError(err).Code != "read_only" {
		t.Fatalf("editing an adopted job: %v", err)
	}
	if rec, _ = f.svc.SyncRepository(editor, "web", "infra"); rec.Status != store.SyncSucceeded {
		t.Fatalf("next sync = %+v", rec)
	}
}
