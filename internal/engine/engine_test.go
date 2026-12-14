package engine

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
	"github.com/samkirsch10/command-control/internal/worker"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

type env struct {
	t       *testing.T
	st      store.Store
	eng     *Engine
	logs    *logstore.FS
	ring    *secrets.Keyring
	ssh     *sshtest.Server
	project store.Project
	inv     store.Inventory
}

func newEnv(t *testing.T, capacity int) *env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := sqlite.Open(ctx, filepath.Join(dir, "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	logs, err := logstore.NewFS(filepath.Join(dir, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	ring := secrets.EphemeralKeyring()
	e := &env{t: t, st: st, logs: logs, ring: ring, ssh: sshtest.Start(t)}
	e.eng = New(st, ring, logs, logstore.NewHub(), nil, nil)

	e.project, _ = st.CreateProject(ctx, store.NewProject{Name: "web"})
	credID := store.NewID()
	sealed, _ := ring.Seal([]byte(`{"private_key":`+jsonString(e.ssh.ClientKey)+`,"become_password":"becomepw"}`), secrets.CredentialAAD(credID))
	cred, err := st.CreateCredential(ctx, store.NewCredential{ID: credID, ProjectID: e.project.ID, Name: "key", Type: store.CredentialSSHKey,
		Fields: map[string]string{"username": "deploy"}, SecretKeys: []string{"private_key"}, SecretData: sealed})
	if err != nil {
		t.Fatal(err)
	}
	e.inv, err = st.CreateInventory(ctx, store.NewInventory{ProjectID: e.project.ID, Name: "prod", Kind: store.InventoryStatic,
		HostKeyPolicy: store.HostKeyTOFU, DefaultPort: e.ssh.Port, DefaultCredentialID: &cred.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"web-01", "web-02", "db-01"} {
		tags := []string{"web"}
		if strings.HasPrefix(n, "db") {
			tags = []string{"db"}
		}
		if _, err := st.CreateNode(ctx, store.NewNode{InventoryID: e.inv.ID, Name: n, Hostname: e.ssh.Host, Tags: tags}); err != nil {
			t.Fatal(err)
		}
	}

	if capacity == 0 {
		return e // the test claims work itself
	}
	w, err := worker.New(config.Worker{Name: "test-worker", Capacity: capacity}, slog.New(slog.DiscardHandler), e.eng.Gateway(workerapi.WorkerInfo{Name: "test-worker", Capabilities: []string{"ssh", "ansible-host", "ansible-container"}}))
	if err != nil {
		t.Fatal(err)
	}
	wctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Run(wctx); close(done) }()
	t.Cleanup(func() { stop(); <-done })
	return e
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// queue stores an execution of spec, as the service would.
func (e *env) queue(spec jobs.Spec, jobID *string, options, secretOptions map[string]string) store.Execution {
	e.t.Helper()
	spec.Normalize()
	if probs := jobs.Validate(spec); len(probs) > 0 {
		e.t.Fatalf("invalid spec: %+v", probs)
	}
	raw, _ := json.Marshal(spec)
	id := store.NewID()
	sealed := ""
	if len(secretOptions) > 0 {
		b, _ := json.Marshal(secretOptions)
		sealed, _ = e.ring.Seal(b, secrets.ExecutionAAD(id))
	}
	ex, err := e.st.CreateExecution(context.Background(), store.NewExecution{
		ID: id, ProjectID: e.project.ID, JobID: jobID, Kind: store.KindJob, JobName: "test", Spec: raw,
		Options: options, SecretOptions: sealed, Trigger: "manual", TriggeredByName: "alice",
	})
	if err != nil {
		e.t.Fatal(err)
	}
	e.eng.Notify()
	return ex
}

func (e *env) wait(id string) store.Execution {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		ex, err := e.st.GetExecution(context.Background(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		if store.ExecutionFinished(ex.Status) {
			return ex
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatalf("execution %s did not finish", id)
	return store.Execution{}
}

func (e *env) output(id string) string {
	e.t.Helper()
	chunks, _, err := e.logs.Read(context.Background(), id, 0, 10000)
	if err != nil {
		e.t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.Data)
	}
	return b.String()
}

func TestEndToEnd(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	ex := e.queue(jobs.Spec{
		Options: []jobs.Option{{Name: "who"}, {Name: "token", Type: jobs.OptionSecret}},
		Targets: jobs.Targets{Inventory: "prod", Filter: "tags:web"},
		Steps: []jobs.Step{
			{ID: "hello", Command: `echo "hi ${option.who} from ${node.name} token=${option.token}"`},
			{ID: "creds", Command: `echo "pk=$(printf %s "$X")"; echo becomepw`},
		},
	}, nil, map[string]string{"who": "bob"}, map[string]string{"token": "tok-12345"})

	done := e.wait(ex.ID)
	out := e.output(ex.ID)
	if done.Status != store.ExecSucceeded || done.StartedAt == nil || done.Worker != "test-worker" || done.SecretOptions != "" {
		t.Fatalf("execution = %+v\n%s", done, out)
	}
	if !strings.Contains(out, "hi bob from web-01 token=****") || strings.Contains(out, "tok-12345") || strings.Contains(out, "becomepw") {
		t.Fatalf("output (secrets must be masked):\n%s", out)
	}
	if strings.Contains(out, "db-01") {
		t.Fatal("filter not applied")
	}
	nodes, _ := e.st.ListExecutionNodes(ctx, ex.ID)
	if len(nodes) != 2 || nodes[0].Status != store.ResultSucceeded || nodes[0].FinishedAt == nil {
		t.Fatalf("nodes = %+v", nodes)
	}
	results, _ := e.st.ListStepResults(ctx, ex.ID)
	if len(results) != 4 || results[0].Status != store.ResultSucceeded || results[0].ExitCode == nil {
		t.Fatalf("step results = %+v", results)
	}
	// The host key was learned on first use and is trusted from now on.
	if k, err := e.st.GetHostKey(ctx, e.project.ID, e.ssh.Host, e.ssh.Port); err != nil || k.PublicKey != e.ssh.HostKey || !strings.HasPrefix(k.Fingerprint, "SHA256:") {
		t.Fatalf("host key = %+v, %v", k, err)
	}
	// Output was finalized (compressed) and is still readable.
	if err := e.logs.Append(ctx, ex.ID, []logstore.Chunk{{Seq: 1e9}}); err == nil {
		t.Fatal("output not finalized")
	}
}

func TestPlanFailures(t *testing.T) {
	e := newEnv(t, 1)
	ex := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "missing"}, Steps: []jobs.Step{{ID: "a", Command: "true"}}}, nil, nil, nil)
	if done := e.wait(ex.ID); done.Status != store.ExecFailed || !strings.Contains(done.Error, "inventory missing doesn't exist") {
		t.Fatalf("missing inventory: %+v", done)
	}
	if !strings.Contains(e.output(ex.ID), "could not start") {
		t.Fatalf("output: %s", e.output(ex.ID))
	}
	ex = e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod", Filter: "tags:nothing"}, Steps: []jobs.Step{{ID: "a", Command: "true"}}}, nil, nil, nil)
	if done := e.wait(ex.ID); done.Status != store.ExecFailed || !strings.Contains(done.Error, "no nodes") {
		t.Fatalf("no nodes: %+v", done)
	}
}

func TestNodeListOptionNarrowsTargets(t *testing.T) {
	e := newEnv(t, 1)
	ex := e.queue(jobs.Spec{
		Options: []jobs.Option{{Name: "nodes", Type: jobs.OptionNodeList}},
		Targets: jobs.Targets{Inventory: "prod"},
		Steps:   []jobs.Step{{ID: "a", Command: "echo ran-${node.name}"}},
	}, nil, map[string]string{"nodes": "web-02,db-01"}, nil)
	e.wait(ex.ID)
	out := e.output(ex.ID)
	if !strings.Contains(out, "ran-web-02") || !strings.Contains(out, "ran-db-01") || strings.Contains(out, "ran-web-01") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestNodeFilterOptionNarrowsTargets(t *testing.T) {
	e := newEnv(t, 1)
	ex := e.queue(jobs.Spec{
		Options: []jobs.Option{{Name: "limit", Type: jobs.OptionNodeFilter}},
		Targets: jobs.Targets{Inventory: "prod", Filter: "name:web-* || name:db-*"},
		Steps:   []jobs.Step{{ID: "a", Command: "echo ran-${node.name}"}},
	}, nil, map[string]string{"limit": "name:*-02 || name:db-*"}, nil)
	e.wait(ex.ID)
	out := e.output(ex.ID)
	if !strings.Contains(out, "ran-web-02") || !strings.Contains(out, "ran-db-01") || strings.Contains(out, "ran-web-01") {
		t.Fatalf("output:\n%s", out)
	}
}

func TestCancel(t *testing.T) {
	e := newEnv(t, 1)
	ctx := context.Background()
	slow := jobs.Spec{Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"}, Steps: []jobs.Step{{ID: "a", Command: "echo started; sleep 30"}}}
	running := e.queue(slow, nil, nil, nil)
	queued := e.queue(slow, nil, nil, nil) // capacity 1: waits behind the first

	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if strings.Contains(e.output(running.ID), "started") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first execution never started")
		}
	}
	if ok, err := e.eng.Cancel(ctx, queued.ID); !ok || err != nil {
		t.Fatalf("cancel queued: %v %v", ok, err)
	}
	if got := e.wait(queued.ID); got.Status != store.ExecCanceled || got.StartedAt != nil {
		t.Fatalf("queued after cancel = %+v", got)
	}
	start := time.Now()
	if ok, err := e.eng.Cancel(ctx, running.ID); !ok || err != nil {
		t.Fatalf("cancel running: %v %v", ok, err)
	}
	if got := e.wait(running.ID); got.Status != store.ExecCanceled || time.Since(start) > 10*time.Second {
		t.Fatalf("running after cancel = %+v after %s", got, time.Since(start))
	}
	if ok, _ := e.eng.Cancel(ctx, running.ID); ok {
		t.Fatal("cancelled a finished execution")
	}
}

func TestConcurrencyQueuePolicy(t *testing.T) {
	e := newEnv(t, 2)
	ctx := context.Background()
	job, _ := e.st.CreateJob(ctx, store.NewJob{ProjectID: e.project.ID, Name: "serial", Spec: json.RawMessage(`{}`)})
	spec := jobs.Spec{
		Targets: jobs.Targets{Inventory: "prod", Filter: "web-01"}, Concurrency: jobs.ConcurrencyQueue,
		Steps: []jobs.Step{{ID: "a", Command: "sleep 0.3"}},
	}
	first := e.queue(spec, &job.ID, nil, nil)
	second := e.queue(spec, &job.ID, nil, nil)
	a, b := e.wait(first.ID), e.wait(second.ID)
	if a.Status != store.ExecSucceeded || b.Status != store.ExecSucceeded {
		t.Fatalf("statuses %s %s", a.Status, b.Status)
	}
	if b.StartedAt.Before(*a.FinishedAt) {
		t.Fatalf("queue policy overlapped: second started %s, first finished %s", b.StartedAt, a.FinishedAt)
	}
}

func TestRecoverMarksLost(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1)
	ex := e.queue(jobs.Spec{Targets: jobs.Targets{Inventory: "prod"}, Steps: []jobs.Step{{ID: "a", Command: "true"}}}, nil, nil, nil)
	e.wait(ex.ID)
	// Simulate an execution left running by a crashed worker.
	orphan, _ := e.st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: e.project.ID, Kind: store.KindJob, Spec: json.RawMessage(`{}`), Trigger: "manual"})
	e.st.MarkExecutionDispatched(ctx, orphan.ID, "crashed-worker", store.Now())
	e.st.MarkExecutionRunning(ctx, orphan.ID, "crashed-worker", store.Now())
	if err := e.eng.Recover(ctx, "crashed-worker"); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.st.GetExecution(ctx, orphan.ID); got.Status != store.ExecLost || !strings.Contains(e.output(orphan.ID), "lost") {
		t.Fatalf("orphan = %+v", got)
	}
}

func TestEngineWorkersAndStepMetrics(t *testing.T) {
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
	reg := prometheus.NewRegistry()
	eng := New(st, secrets.EphemeralKeyring(), logs, logstore.NewHub(), slog.New(slog.DiscardHandler), reg)

	disc1 := eng.Connect(workerapi.WorkerInfo{Name: "w1", Capacity: 2})
	disc2 := eng.Connect(workerapi.WorkerInfo{Name: "w2", Capacity: 2})
	if v := testutil.ToFloat64(eng.metrics.workersConnected); v != 2 {
		t.Fatalf("workers_connected = %v, want 2", v)
	}
	disc1()
	if v := testutil.ToFloat64(eng.metrics.workersConnected); v != 1 {
		t.Fatalf("workers_connected after disconnect = %v, want 1", v)
	}
	disc2()
	if v := testutil.ToFloat64(eng.metrics.workersConnected); v != 0 {
		t.Fatalf("workers_connected after all disconnected = %v, want 0", v)
	}

	proj, _ := st.CreateProject(ctx, store.NewProject{Name: "web"})
	ex, _ := st.CreateExecution(ctx, store.NewExecution{ID: store.NewID(), ProjectID: proj.ID, Kind: store.KindAdhoc, Spec: json.RawMessage(`{}`), Trigger: "manual"})
	rep := &reporter{e: eng, ex: ex, start: time.Now()}
	start := time.Now().Add(-2 * time.Second)
	end := time.Now()
	if err := rep.StepResult(ctx, workerapi.StepResult{StepIndex: 0, StepID: "s0", Node: "n1", Status: store.ResultSucceeded, StartedAt: &start, FinishedAt: &end}); err != nil {
		t.Fatal(err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	foundStep := false
	for _, mf := range mfs {
		if mf.GetName() == "command_control_step_duration_seconds" && mf.GetMetric()[0].GetHistogram().GetSampleCount() == 1 {
			foundStep = true
		}
	}
	if !foundStep {
		t.Fatal("command_control_step_duration_seconds sample count != 1")
	}
}
