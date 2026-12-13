package api_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/api"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/engine"
	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
	"github.com/samkirsch10/command-control/pkg/client"
)

func ptr[T any](v T) *T { return &v }

func TestRunJobEndToEnd(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	ssh := sshtest.Start(t)
	admin := e.user("root", true)

	mustOK := func(code int, body []byte, want int) {
		t.Helper()
		if code != want {
			t.Fatalf("status %d, want %d: %s", code, want, body)
		}
	}
	r1, _ := admin.CreateProjectWithResponse(ctx, client.CreateProjectJSONRequestBody{Name: "web"})
	mustOK(r1.StatusCode(), r1.Body, 201)
	r2, _ := admin.CreateCredentialWithResponse(ctx, "web", client.CreateCredentialJSONRequestBody{
		Name: "key", Type: "ssh-key", Fields: &client.StringMap{"username": "deploy"}, Secrets: &client.StringMap{"private_key": ssh.ClientKey},
	})
	mustOK(r2.StatusCode(), r2.Body, 201)
	r3, _ := admin.CreateInventoryWithResponse(ctx, "web", client.CreateInventoryJSONRequestBody{
		Name: "prod", DefaultCredential: ptr("key"), DefaultPort: ptr(ssh.Port),
	})
	mustOK(r3.StatusCode(), r3.Body, 201)
	for _, n := range []string{"web-01", "web-02"} {
		r, _ := admin.CreateNodeWithResponse(ctx, "web", "prod", client.CreateNodeJSONRequestBody{Name: n, Hostname: ssh.Host, Tags: &[]string{"web"}})
		mustOK(r.StatusCode(), r.Body, 201)
	}

	spec := client.JobSpec{
		Options: &[]client.JobOption{{Name: "greeting", Default: ptr("hello")}},
		Targets: client.JobTargets{Inventory: "prod", Filter: ptr("tags:web")},
		Steps: []client.JobStep{
			{Name: ptr("Greet"), Command: ptr(`echo "${option.greeting} from ${node.name}"; echo '::set-output v=7'`)},
			{Name: ptr("Use output"), Command: ptr("echo v=${steps.greet.outputs.v}")},
		},
	}
	bad := spec
	bad.Steps = []client.JobStep{{Command: ptr("echo ${option.nope}")}}
	rb, _ := admin.CreateJobWithResponse(ctx, "web", client.CreateJobJSONRequestBody{Name: "bad", Spec: bad})
	if rb.StatusCode() != 400 || !strings.Contains(string(rb.Body), "spec.steps[0].command") {
		t.Fatalf("invalid job: %d %s", rb.StatusCode(), rb.Body)
	}
	rj, _ := admin.CreateJobWithResponse(ctx, "web", client.CreateJobJSONRequestBody{Name: "greet", Spec: spec})
	mustOK(rj.StatusCode(), rj.Body, 201)
	if rj.JSON201.Spec.Steps[0].Id == nil || *rj.JSON201.Spec.Steps[0].Id != "greet" {
		t.Fatalf("normalized spec = %+v", rj.JSON201.Spec.Steps[0])
	}

	rr, _ := admin.RunJobWithResponse(ctx, "web", "greet", client.RunJobJSONRequestBody{Options: &client.StringMap{"greeting": "hi"}})
	mustOK(rr.StatusCode(), rr.Body, 201)
	id := rr.JSON201.Id

	// Follow the SSE stream until the execution finishes.
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/projects/web/executions/"+id+"/output/stream", nil)
	req.Header.Set("Authorization", "Bearer "+e.tokenFor("root"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	var events, data []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if ev, ok := strings.CutPrefix(line, "event: "); ok {
				events = append(events, ev)
			}
			if d, ok := strings.CutPrefix(line, "data: "); ok {
				data = append(data, d)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("stream did not end")
	}
	all := strings.Join(data, "\n")
	if !strings.Contains(all, "hi from web-01") || !strings.Contains(all, "v=7") || events[len(events)-1] != "status" || data[len(data)-1] != "succeeded" {
		t.Fatalf("stream events %v\n%s", events, all)
	}

	rd, _ := admin.GetExecutionWithResponse(ctx, "web", id)
	mustOK(rd.StatusCode(), rd.Body, 200)
	d := rd.JSON200
	if d.Status != client.ExecutionStatusSucceeded || len(d.Nodes) != 2 || len(d.Steps) != 4 || d.Steps[0].Outputs["v"] != "7" || d.Options["greeting"] != "hi" {
		t.Fatalf("detail = %+v", d)
	}
	ro, _ := admin.GetExecutionOutputWithResponse(ctx, "web", id, &client.GetExecutionOutputParams{After: ptr(int64(0))})
	if ro.JSON200 == nil || len(ro.JSON200.Items) == 0 || ro.JSON200.More {
		t.Fatalf("output = %s", ro.Body)
	}
	// Reconnecting with Last-Event-ID after the last chunk only gets the status.
	req.Header.Set("Last-Event-ID", "1000000")
	resp2, _ := http.DefaultClient.Do(req)
	b2 := readAll(t, resp2)
	if strings.Contains(b2, "event: output") || !strings.Contains(b2, "data: succeeded") {
		t.Fatalf("resumed stream:\n%s", b2)
	}

	list, _ := admin.ListExecutionsWithResponse(ctx, "web", &client.ListExecutionsParams{Job: ptr("greet")})
	if list.JSON200 == nil || len(list.JSON200.Items) != 1 {
		t.Fatalf("list = %s", list.Body)
	}
	keys, _ := admin.ListHostKeysWithResponse(ctx, "web")
	if keys.JSON200 == nil || len(keys.JSON200.Items) != 1 || keys.JSON200.Items[0].PublicKey != ssh.HostKey {
		t.Fatalf("host keys = %s", keys.Body)
	}

	// Ad-hoc command and cancel.
	ra, _ := admin.RunAdhocWithResponse(ctx, "web", client.RunAdhocJSONRequestBody{Inventory: "prod", Filter: ptr("web-01"), Command: "sleep 30"})
	mustOK(ra.StatusCode(), ra.Body, 201)
	time.Sleep(300 * time.Millisecond)
	rc, _ := admin.CancelExecutionWithResponse(ctx, "web", ra.JSON201.Id)
	mustOK(rc.StatusCode(), rc.Body, 202)
	canceled := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !canceled; time.Sleep(50 * time.Millisecond) {
		r, _ := admin.GetExecutionWithResponse(ctx, "web", ra.JSON201.Id)
		canceled = r.JSON200.Status == client.ExecutionStatusCanceled
	}
	if !canceled {
		t.Fatal("ad-hoc execution was not canceled")
	}

	// Retry it; a canceled node didn't fail, so failed_only has nothing to do.
	rf, _ := admin.RetryExecutionWithResponse(ctx, "web", ra.JSON201.Id, client.RetryExecutionJSONRequestBody{FailedOnly: ptr(true)})
	if rf.StatusCode() != 409 || !strings.Contains(string(rf.Body), "no_failed_nodes") {
		t.Fatalf("retry failed only: %d %s", rf.StatusCode(), rf.Body)
	}
	rt, _ := admin.RetryExecutionWithResponse(ctx, "web", ra.JSON201.Id, client.RetryExecutionJSONRequestBody{})
	mustOK(rt.StatusCode(), rt.Body, 201)
	if rt.JSON201.RetryOf == nil || *rt.JSON201.RetryOf != ra.JSON201.Id || rt.JSON201.Trigger != "retry" {
		t.Fatalf("retry = %s", rt.Body)
	}
	admin.CancelExecutionWithResponse(ctx, "web", rt.JSON201.Id)
	rj2, _ := admin.RetryExecutionWithResponse(ctx, "web", id, client.RetryExecutionJSONRequestBody{})
	if rj2.StatusCode() != 409 || !strings.Contains(string(rj2.Body), "not_adhoc") {
		t.Fatalf("retry a job execution: %d %s", rj2.StatusCode(), rj2.Body)
	}
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		b.WriteString(sc.Text() + "\n")
	}
	return b.String()
}

func TestOutputStreamDroppedSubscriberFinishesCleanly(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	logs, err := logstore.NewFS(filepath.Join(t.TempDir(), "logs"))
	if err != nil {
		t.Fatal(err)
	}
	hub := logstore.NewHub()
	ring := secrets.EphemeralKeyring()
	svc := service.New(st, ring, nil)
	eng := engine.New(st, ring, logs, hub, nil, nil)
	svc.UseExecution(eng, logs, hub)

	u, _ := service.CreateUserUnchecked(ctx, st, service.CreateUserInput{Username: "root", Password: "root-password-123", IsAdmin: true})
	pctx := auth.WithPrincipal(ctx, &auth.Principal{User: u, Admin: true, Method: "session"})
	proj, _ := st.CreateProject(ctx, store.NewProject{Name: "web"})
	ex, _ := st.CreateExecution(ctx, store.NewExecution{
		ID: store.NewID(), ProjectID: proj.ID, Kind: store.KindJob, JobName: "t", Spec: []byte(`{}`), Trigger: "manual",
	})
	_, _ = st.MarkExecutionDispatched(ctx, ex.ID, "w", store.Now())
	_, _ = st.MarkExecutionRunning(ctx, ex.ID, "w", store.Now())

	stream, err := api.NewOutputStream(pctx, svc, "web", ex.ID, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Overflow the subscriber channel (>256 events) so Hub drops it, then finish
	// the execution before Serve processes the closed channel.
	for i := int64(1); i <= 300; i++ {
		c := []logstore.Chunk{{Seq: i, Time: time.Now(), Step: 0, Stream: logstore.Stdout, Data: fmt.Sprintf("line %d\n", i)}}
		_ = logs.Append(ctx, ex.ID, c)
		hub.Publish(ex.ID, logstore.Event{Chunks: c})
	}
	_, _ = st.FinishExecution(ctx, ex.ID, store.ExecSucceeded, "", store.Now())
	hub.Publish(ex.ID, logstore.Event{Status: store.ExecSucceeded})

	rec := httptest.NewRecorder()
	done := make(chan error, 1)
	go func() { done <- stream.Serve(rec) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve hung after dropped subscriber when execution finished")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "line 300") || !strings.Contains(body, "event: status\ndata: succeeded") {
		t.Fatalf("missing trailing output or final status:\n%s", body)
	}
}
