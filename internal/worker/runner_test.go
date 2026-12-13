package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/samkirsch10/command-control/internal/config"
	"github.com/samkirsch10/command-control/internal/executor"
	"github.com/samkirsch10/command-control/internal/executor/ssh"
	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// recorder is a Reporter that keeps everything in memory.
type recorder struct {
	mu        sync.Mutex
	started   bool
	status    string
	msg       string
	nodes     map[string]string
	steps     map[string]workerapi.StepResult // "index/node" -> final result
	chunks    []logstore.Chunk
	hostKeys  []string
	inventory []byte
	finishedC chan struct{}
}

func newRecorder() *recorder {
	return &recorder{nodes: map[string]string{}, steps: map[string]workerapi.StepResult{}, finishedC: make(chan struct{})}
}

func (r *recorder) Started(context.Context) error {
	r.mu.Lock()
	r.started = true
	r.mu.Unlock()
	return nil
}
func (r *recorder) NodeStatus(_ context.Context, node, status, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes[node] = status
	return nil
}
func (r *recorder) StepResult(_ context.Context, s workerapi.StepResult) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps[fmt.Sprintf("%d/%s", s.StepIndex, s.Node)] = s
	return nil
}
func (r *recorder) Output(_ context.Context, c []logstore.Chunk) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.chunks = append(r.chunks, c...)
	return nil
}
func (r *recorder) HostKeyLearned(_ context.Context, _ string, _ int, k string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hostKeys = append(r.hostKeys, k)
	return nil
}
func (r *recorder) InventoryResult(_ context.Context, data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.inventory = data
	return nil
}
func (r *recorder) Finished(_ context.Context, status, msg string) error {
	r.mu.Lock()
	r.status, r.msg = status, msg
	r.mu.Unlock()
	close(r.finishedC)
	return nil
}

func (r *recorder) output(node string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	sort.Slice(r.chunks, func(i, j int) bool { return r.chunks[i].Seq < r.chunks[j].Seq })
	var b strings.Builder
	for _, c := range r.chunks {
		if node == "" || c.Node == node {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

func (r *recorder) step(i int, node string) workerapi.StepResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.steps[fmt.Sprintf("%d/%s", i, node)]
}

func plan(s *sshtest.Server, spec jobs.Spec, nodeNames ...string) workerapi.Plan {
	spec.Normalize()
	var nodes []workerapi.Node
	for _, n := range nodeNames {
		nodes = append(nodes, workerapi.Node{
			Name: n, Hostname: s.Host, Port: s.Port, OwnPort: true, Username: "deploy", Tags: []string{"web"},
			Attributes: map[string]string{"env": "prod"}, HostKeyPolicy: store.HostKeyTOFU,
			Credential: &workerapi.Credential{Name: "k", Type: store.CredentialSSHKey, Secrets: map[string]string{"private_key": s.ClientKey}},
		})
	}
	return workerapi.Plan{ExecutionID: "01TESTEXEC", Project: "web", JobName: "test", Trigger: "manual", TriggeredBy: "alice", Spec: spec, Options: map[string]string{}, Nodes: nodes}
}

func run(t *testing.T, p workerapi.Plan, cancel <-chan struct{}) *recorder {
	t.Helper()
	rec := newRecorder()
	r := &Runner{Executor: &ssh.Executor{KillGrace: time.Second}, Logger: slog.New(slog.DiscardHandler)}
	done := make(chan struct{})
	go func() { r.Run(context.Background(), workerapi.Assignment{Plan: p, Cancel: cancel}, rec); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("execution did not finish")
	}
	return rec
}

func TestCommandsOutputsAndTemplating(t *testing.T) {
	s := sshtest.Start(t)
	p := plan(s, jobs.Spec{
		Options: []jobs.Option{{Name: "msg"}, {Name: "token", Type: jobs.OptionSecret}},
		Targets: jobs.Targets{Inventory: "x"},
		Steps: []jobs.Step{
			{ID: "greet", Command: `echo "hello ${node.name} env=${node.attr.env}"; echo '::set-output answer=42'; echo warn >&2`},
			{ID: "use", Command: "echo got=${steps.greet.outputs.answer} msg=${option.msg} env=$COMMAND_CONTROL_OPTION_MSG token=$COMMAND_CONTROL_OPTION_TOKEN"},
			{ID: "heredoc", Command: "printf '::set-output notes<<END\\nline one\\nline two\\nEND\\n'"},
		},
	}, "n1", "n2")
	p.Options = map[string]string{"msg": "it's; $(rm -rf /)", "token": "s3cr3t-token"}
	p.Masks = []string{"s3cr3t-token"}
	rec := run(t, p, nil)

	if rec.status != store.ExecSucceeded || !rec.started {
		t.Fatalf("status = %s (%s)\n%s", rec.status, rec.msg, rec.output(""))
	}
	out := rec.output("n1")
	for _, want := range []string{"hello n1 env=prod", "got=42", "msg=it's; $(rm -rf /)", "env=it's; $(rm -rf /)", "token=****", "warn"} {
		if !strings.Contains(out, want) {
			t.Errorf("n1 output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(rec.output(""), "s3cr3t-token") || strings.Contains(out, "::set-output") {
		t.Fatalf("secret or marker leaked:\n%s", rec.output(""))
	}
	if got := rec.step(0, "n2").Outputs["answer"]; got != "42" {
		t.Errorf("n2 outputs = %v", rec.step(0, "n2").Outputs)
	}
	if got := rec.step(2, "n1").Outputs["notes"]; got != "line one\nline two" {
		t.Errorf("heredoc output = %q", got)
	}
	if rec.nodes["n1"] != store.ResultSucceeded || len(rec.hostKeys) == 0 || rec.hostKeys[0] != s.HostKey {
		t.Errorf("nodes %v, host keys %v", rec.nodes, rec.hostKeys)
	}
}

func TestNodeFailurePolicies(t *testing.T) {
	s := sshtest.Start(t)
	spec := func(policy string) jobs.Spec {
		return jobs.Spec{
			Targets:  jobs.Targets{Inventory: "x"},
			Strategy: jobs.Strategy{Parallelism: 2, NodeFailure: policy},
			Steps: []jobs.Step{
				{ID: "check", Command: `test "${node.name}" != n2`},
				{ID: "after", Command: "echo after-${node.name}"},
			},
		}
	}

	rec := run(t, plan(s, spec(jobs.NodeFailureStop), "n1", "n2", "n3"), nil)
	if rec.status != store.ExecFailed || rec.nodes["n2"] != store.ResultFailed || rec.step(1, "n1").Status != store.ResultSkipped {
		t.Fatalf("stop: status %s nodes %v step1/n1 %+v", rec.status, rec.nodes, rec.step(1, "n1"))
	}
	if strings.Contains(rec.output(""), "after-") {
		t.Fatal("stop policy ran later steps")
	}

	rec = run(t, plan(s, spec(jobs.NodeFailureContinue), "n1", "n2", "n3"), nil)
	out := rec.output("")
	if rec.status != store.ExecFailed || !strings.Contains(out, "after-n1") || !strings.Contains(out, "after-n3") || strings.Contains(out, "after-n2") {
		t.Fatalf("continue: status %s output:\n%s", rec.status, out)
	}
	if rec.nodes["n1"] != store.ResultSucceeded || rec.nodes["n2"] != store.ResultFailed || rec.msg != "1 of 3 nodes failed" {
		t.Fatalf("continue: nodes %v msg %q", rec.nodes, rec.msg)
	}
}

func TestOnErrorContinueAndRetry(t *testing.T) {
	s := sshtest.Start(t)
	counter := filepath.Join(t.TempDir(), "count")
	p := plan(s, jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"},
		Steps: []jobs.Step{
			{ID: "flaky", Command: fmt.Sprintf(`n=$(cat %s 2>/dev/null || echo 0); n=$((n+1)); echo $n > %s; test $n -ge 3`, counter, counter),
				OnError: jobs.OnErrorRetry, Retry: &jobs.Retry{Attempts: 3}},
			{ID: "optional", Command: "exit 7", OnError: jobs.OnErrorContinue},
			{ID: "last", Command: "echo reached"},
		},
	}, "n1")
	rec := run(t, p, nil)
	if rec.status != store.ExecSucceeded || !strings.Contains(rec.output(""), "reached") {
		t.Fatalf("status %s:\n%s", rec.status, rec.output(""))
	}
	if r := rec.step(0, "n1"); r.Attempts != 3 || r.Status != store.ResultSucceeded {
		t.Errorf("retry result = %+v", r)
	}
	if r := rec.step(1, "n1"); r.Status != store.ResultFailed || r.ExitCode == nil || *r.ExitCode != 7 {
		t.Errorf("continue result = %+v", r)
	}
}

func TestScriptStep(t *testing.T) {
	s := sshtest.Start(t)
	p := plan(s, jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"},
		Steps: []jobs.Step{{ID: "script", Script: &jobs.Script{
			Inline: "#!/bin/sh\necho \"script args: $1 | $2\"\necho \"self: $0\"\n",
			Args:   []string{"${node.name}", "two words; $(x)"},
		}}},
	}, "n1")
	rec := run(t, p, nil)
	out := rec.output("")
	if rec.status != store.ExecSucceeded || !strings.Contains(out, "script args: n1 | two words; $(x)") {
		t.Fatalf("status %s:\n%s", rec.status, out)
	}
	// The uploaded file was removed.
	i := strings.Index(out, "self: ")
	path := strings.TrimSpace(out[i+len("self: "):])
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("script %s was not cleaned up", path)
	}
}

func TestNodeFirst(t *testing.T) {
	s := sshtest.Start(t)
	p := plan(s, jobs.Spec{
		Targets:  jobs.Targets{Inventory: "x"},
		Strategy: jobs.Strategy{Order: jobs.OrderNodeFirst, Parallelism: 1},
		Steps:    []jobs.Step{{ID: "a", Command: "echo a-${node.name}"}, {ID: "b", Command: "echo b-${node.name}"}},
	}, "n1", "n2")
	rec := run(t, p, nil)
	var order []string
	for _, line := range strings.Split(rec.output(""), "\n") {
		if strings.HasPrefix(line, "a-") || strings.HasPrefix(line, "b-") {
			order = append(order, line)
		}
	}
	if rec.status != store.ExecSucceeded || strings.Join(order, ",") != "a-n1,b-n1,a-n2,b-n2" {
		t.Fatalf("node-first order = %v", order)
	}
}

func TestTimeoutsAndCancel(t *testing.T) {
	s := sshtest.Start(t)
	stepTimeout := plan(s, jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"},
		Steps:   []jobs.Step{{ID: "slow", Command: "sleep 30", Timeout: jobs.Duration(300 * time.Millisecond)}},
	}, "n1")
	rec := run(t, stepTimeout, nil)
	if rec.status != store.ExecFailed || rec.step(0, "n1").Status != store.ResultTimedOut {
		t.Fatalf("step timeout: %s %+v", rec.status, rec.step(0, "n1"))
	}

	jobTimeout := plan(s, jobs.Spec{
		Targets: jobs.Targets{Inventory: "x"}, Timeout: jobs.Duration(300 * time.Millisecond),
		Steps: []jobs.Step{{ID: "slow", Command: "sleep 30"}, {ID: "never", Command: "echo never"}},
	}, "n1")
	rec = run(t, jobTimeout, nil)
	if rec.status != store.ExecTimedOut || rec.step(1, "n1").Status != store.ResultCanceled {
		t.Fatalf("job timeout: %s %+v", rec.status, rec.step(1, "n1"))
	}

	cancel := make(chan struct{})
	go func() { time.Sleep(300 * time.Millisecond); close(cancel) }()
	rec = run(t, plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{ID: "slow", Command: "sleep 30"}}}, "n1"), cancel)
	if rec.status != store.ExecCanceled || rec.nodes["n1"] != store.ResultCanceled {
		t.Fatalf("cancel: %s nodes %v", rec.status, rec.nodes)
	}
}

func TestConnectionFailure(t *testing.T) {
	s := sshtest.Start(t)
	p := plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{ID: "a", Command: "true"}}}, "n1")
	p.Nodes[0].HostKeys = []string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMk8q5Ql5C6Ow8Gk9C3Kz2zQ8z3w0wq2r9cS7W8xAZTx"}
	rec := run(t, p, nil)
	if rec.status != store.ExecFailed || !strings.Contains(rec.output(""), "host key for 127.0.0.1 changed") {
		t.Fatalf("status %s:\n%s", rec.status, rec.output(""))
	}
}

func TestBuildCommandWrapping(t *testing.T) {
	cred := &workerapi.Credential{Fields: map[string]string{}, Secrets: map[string]string{"become_password": "pw"}}
	rc, err := wrap("echo hi", true, "root", cred)
	if err != nil || !strings.HasPrefix(rc.Line, "sudo -S -p '' -u 'root' -- sh -c ") || rc.Stdin != "pw\n" ||
		!strings.Contains(rc.Line, "exec </dev/null; echo hi") {
		t.Fatalf("sudo with password = %+v, %v", rc, err)
	}
	rc, _ = wrap("echo hi", true, "app", &workerapi.Credential{})
	if !strings.HasPrefix(rc.Line, "sudo -n -u 'app' --") || rc.Stdin != "" {
		t.Fatalf("passwordless sudo = %+v", rc)
	}
	if _, err := wrap("x", true, "root", &workerapi.Credential{Fields: map[string]string{"become_method": "su"}}); err == nil {
		t.Fatal("su accepted")
	}
	rc, _ = wrap("echo hi", false, "", nil)
	if rc.Line != "sh -c 'echo hi'" {
		t.Fatalf("no become = %q", rc.Line)
	}
}

func TestMasker(t *testing.T) {
	m := newMasker([]string{"abc", "hunter2", "-----BEGIN KEY-----\nAAAABBBBCCCCDDDD\n-----END KEY-----"})
	got := m.mask("pw=hunter2 key-line=AAAABBBBCCCCDDDD short=abc")
	if got != "pw=**** key-line=**** short=abc" {
		t.Fatalf("mask = %q", got)
	}
	m.add("-----BEGIN OPENSSH PRIVATE KEY-----\nDYNAMICKEYLINE1234\n-----END OPENSSH PRIVATE KEY-----")
	got = m.mask("leaked DYNAMICKEYLINE1234 and hunter2")
	if got != "leaked **** and ****" {
		t.Fatalf("dynamic mask = %q", got)
	}
}

func TestMaskErrorFields(t *testing.T) {
	p := workerapi.Plan{
		ExecutionID: "01TESTMASKERR",
		Project:     "web",
		JobName:     "test",
		Trigger:     "manual",
		Spec: jobs.Spec{
			Targets: jobs.Targets{Inventory: "x"},
			Steps:   []jobs.Step{{ID: "bad", Command: "true"}},
		},
		Masks: []string{"super-secret-value"},
		Nodes: []workerapi.Node{{Name: "n1", Hostname: "127.0.0.1", Port: 22}},
	}
	rec := newRecorder()
	r := &Runner{
		Executor: errExecutor{err: fmt.Errorf("connect failed with token super-secret-value")},
		Logger:   slog.New(slog.DiscardHandler),
	}
	r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec)
	sr := rec.step(0, "n1")
	if strings.Contains(sr.Error, "super-secret-value") || !strings.Contains(sr.Error, "****") {
		t.Fatalf("StepResult.Error leaked secret: %q", sr.Error)
	}
}

type errExecutor struct{ err error }

func (e errExecutor) Connect(context.Context, workerapi.Node, func(string)) (executor.Conn, error) {
	return nil, e.err
}

func TestUploadScriptPermissions(t *testing.T) {
	if got := uploadScript(false).Line; !strings.Contains(got, "chmod 0700") {
		t.Fatalf("non-world-readable = %q", got)
	}
	if got := uploadScript(true).Line; !strings.Contains(got, "chmod 0755") {
		t.Fatalf("world-readable = %q", got)
	}
}

type slowSeqReporter struct {
	recorder
}

func (r *slowSeqReporter) Output(ctx context.Context, c []logstore.Chunk) error {
	time.Sleep(time.Millisecond)
	return r.recorder.Output(ctx, c)
}

func TestSinkFlushPreservesSeqOrder(t *testing.T) {
	rep := &slowSeqReporter{recorder: *newRecorder()}
	s := newSink(context.Background(), rep, newMasker(nil))
	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 250 {
				s.emit(0, fmt.Sprintf("n%d", g), logstore.Stdout, fmt.Sprintf("line %d\n", i))
			}
		}()
	}
	wg.Wait()
	s.close()

	rep.mu.Lock()
	defer rep.mu.Unlock()
	if len(rep.chunks) != 6*250 {
		t.Fatalf("chunks = %d, want %d", len(rep.chunks), 6*250)
	}
	for i, c := range rep.chunks {
		if c.Seq != int64(i+1) {
			t.Fatalf("chunk[%d].Seq = %d, want %d (out-of-order delivery)", i, c.Seq, i+1)
		}
	}
}

func TestHeredocOutputBounded(t *testing.T) {
	rec := newRecorder()
	s := newSink(context.Background(), rec, newMasker(nil))
	lw := newLineWriter(s, 0, "n1", logstore.Stdout)
	_, _ = lw.Write([]byte("::set-output big<<EOF\n"))
	chunk := strings.Repeat("x", 1024) + "\n"
	for range 100 { // > maxOutputBytes (64 KiB)
		_, _ = lw.Write([]byte(chunk))
	}
	lw.mu.Lock()
	h := lw.heredoc
	lw.mu.Unlock()
	if h == nil || !h.overflow || len(h.lines) != 0 {
		t.Fatalf("unterminated heredoc buffered unbounded data: %+v", h)
	}
	_, _ = lw.Write([]byte("EOF\n"))
	lw.Close()
	s.close()

	if _, ok := lw.outputs["big"]; ok {
		t.Fatal("oversized heredoc output was recorded")
	}
	if !strings.Contains(rec.output("n1"), "ignored output big: larger than") {
		t.Fatalf("expected ignored output warning, got %q", rec.output("n1"))
	}
}

type flakyExec struct {
	mu       sync.Mutex
	connects int
	runs     int
}

func (f *flakyExec) Connect(context.Context, workerapi.Node, func(string)) (executor.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connects++
	if f.connects == 1 {
		return nil, errors.New("transient dial error")
	}
	return &flakyConn{exec: f}, nil
}

type flakyConn struct{ exec *flakyExec }

func (c *flakyConn) Run(_ context.Context, _ string, _ io.Reader, stdout, _ io.Writer) (int, error) {
	c.exec.mu.Lock()
	c.exec.runs++
	n := c.exec.runs
	c.exec.mu.Unlock()
	if n == 2 {
		// Simulate connection drop mid-job on step 2 attempt 1.
		return -1, errors.New("open session: EOF")
	}
	_, _ = io.WriteString(stdout, "ok\n")
	return 0, nil
}

func (c *flakyConn) Close() error { return nil }

func TestRunnerReconnectsOnRetryAndConnectionDrop(t *testing.T) {
	p := workerapi.Plan{
		ExecutionID: "01RETRYCONN",
		Project:     "web",
		JobName:     "test",
		Trigger:     "manual",
		Spec: jobs.Spec{
			Targets: jobs.Targets{Inventory: "x"},
			Steps: []jobs.Step{
				{ID: "first", Command: "true", OnError: jobs.OnErrorRetry, Retry: &jobs.Retry{Attempts: 1}},
				{ID: "second", Command: "true", OnError: jobs.OnErrorRetry, Retry: &jobs.Retry{Attempts: 1}},
			},
		},
		Nodes: []workerapi.Node{{Name: "n1", Hostname: "10.0.0.1", Port: 22}},
	}
	rec := newRecorder()
	exec := &flakyExec{}
	r := &Runner{Executor: exec, Logger: slog.New(slog.DiscardHandler)}
	r.Run(context.Background(), workerapi.Assignment{Plan: p}, rec)
	if rec.status != store.ExecSucceeded {
		t.Fatalf("status = %s (%s)\n%s", rec.status, rec.msg, rec.output("n1"))
	}
	if exec.connects != 3 {
		t.Fatalf("connects = %d, want 3 (initial failure + reconnect + reconnect after EOF)", exec.connects)
	}
}

func TestWorkerShutdownCancels(t *testing.T) {
	s := sshtest.Start(t)
	p := plan(s, jobs.Spec{Targets: jobs.Targets{Inventory: "x"}, Steps: []jobs.Step{{ID: "slow", Command: "sleep 30"}, {ID: "next", Command: "true"}}}, "n1")
	rec := newRecorder()
	r := &Runner{Executor: &ssh.Executor{KillGrace: time.Second}, Logger: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }() // the drain timeout firing
	r.Run(ctx, workerapi.Assignment{Plan: p}, rec)
	if rec.status != store.ExecCanceled || !strings.Contains(rec.msg, "worker shut down") || rec.step(1, "n1").Status != store.ResultCanceled {
		t.Fatalf("status %s (%s), step 1 %+v", rec.status, rec.msg, rec.step(1, "n1"))
	}
}

type noopGateway struct{}

func (noopGateway) Next(context.Context) (workerapi.Assignment, workerapi.Reporter, error) {
	return workerapi.Assignment{}, nil, context.Canceled
}

func TestWorkerConnectedAndMetrics(t *testing.T) {
	remoteWorker, err := New(config.Worker{Name: "w-remote", Capacity: 3, DataDir: t.TempDir()}, slog.New(slog.DiscardHandler), nil)
	if err != nil {
		t.Fatal(err)
	}
	if remoteWorker.Connected() {
		t.Fatal("remote worker should report disconnected before Run")
	}

	embeddedWorker, err := New(config.Worker{Name: "w-emb", Capacity: 4, DataDir: t.TempDir()}, slog.New(slog.DiscardHandler), noopGateway{})
	if err != nil {
		t.Fatal(err)
	}
	if !embeddedWorker.Connected() {
		t.Fatal("embedded worker should report connected")
	}

	reg := prometheus.NewRegistry()
	embeddedWorker.UseMetrics(reg)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, mf := range mfs {
		if len(mf.GetMetric()) > 0 && mf.GetMetric()[0].GetGauge() != nil {
			got[mf.GetName()] = mf.GetMetric()[0].GetGauge().GetValue()
		}
	}
	if got["command_control_worker_connected"] != 1 || got["command_control_worker_capacity"] != 4 {
		t.Fatalf("worker metrics = %v", got)
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP command_control_worker_running Number of executions currently running on this worker.
# TYPE command_control_worker_running gauge
command_control_worker_running 0
`), "command_control_worker_running"); err != nil {
		t.Fatal(err)
	}
}
