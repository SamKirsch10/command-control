package ssh

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

func node(s *sshtest.Server, policy string, keys ...string) workerapi.Node {
	return workerapi.Node{
		Name: "n1", Hostname: s.Host, Port: s.Port, Username: "deploy", HostKeyPolicy: policy, HostKeys: keys,
		Credential: &workerapi.Credential{Name: "k", Type: store.CredentialSSHKey, Secrets: map[string]string{"private_key": s.ClientKey}},
	}
}

func TestRunCommand(t *testing.T) {
	s := sshtest.Start(t)
	x := &Executor{}
	var learned string
	c, err := x.Connect(context.Background(), node(s, store.HostKeyTOFU), func(k string) { learned = k })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if learned != s.HostKey {
		t.Fatalf("learned %q, want %q", learned, s.HostKey)
	}

	var out, errOut bytes.Buffer
	code, err := c.Run(context.Background(), "echo hello; echo oops >&2; exit 3", nil, &out, &errOut)
	if err != nil || code != 3 || out.String() != "hello\n" || errOut.String() != "oops\n" {
		t.Fatalf("Run = %d %v, stdout %q stderr %q", code, err, out.String(), errOut.String())
	}
	out.Reset()
	if code, err := c.Run(context.Background(), "cat", strings.NewReader("from stdin"), &out, &errOut); err != nil || code != 0 || out.String() != "from stdin" {
		t.Fatalf("stdin: %d %v %q", code, err, out.String())
	}
}

func TestHostKeyPolicies(t *testing.T) {
	s := sshtest.Start(t)
	other := sshtest.Start(t)
	x := &Executor{}
	ctx := context.Background()

	if c, err := x.Connect(ctx, node(s, store.HostKeyStrict, s.HostKey), nil); err != nil {
		t.Fatalf("strict with the right key: %v", err)
	} else {
		c.Close()
	}
	_, err := x.Connect(ctx, node(s, store.HostKeyStrict), nil)
	var hk *HostKeyError
	if !errors.As(err, &hk) || !strings.Contains(err.Error(), "strict policy") {
		t.Fatalf("strict without key: %v", err)
	}
	_, err = x.Connect(ctx, node(s, store.HostKeyTOFU, other.HostKey), func(string) { t.Fatal("learned a mismatching key") })
	if !errors.As(err, &hk) || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("tofu with a different known key: %v", err)
	}
	if c, err := x.Connect(ctx, node(s, store.HostKeyInsecure, other.HostKey), nil); err != nil {
		t.Fatalf("insecure: %v", err)
	} else {
		c.Close()
	}
}

func TestAuth(t *testing.T) {
	s := sshtest.Start(t)
	x := &Executor{}
	ctx := context.Background()
	n := node(s, store.HostKeyInsecure)
	n.Credential = &workerapi.Credential{Type: store.CredentialSSHPassword, Secrets: map[string]string{"password": s.Password}}
	if c, err := x.Connect(ctx, n, nil); err != nil {
		t.Fatalf("password auth: %v", err)
	} else {
		c.Close()
	}
	n.Credential.Secrets["password"] = "wrong"
	if _, err := x.Connect(ctx, n, nil); err == nil {
		t.Fatal("wrong password accepted")
	}
	n.Credential = nil
	if _, err := x.Connect(ctx, n, nil); err == nil || !strings.Contains(err.Error(), "no credential") {
		t.Fatalf("no credential: %v", err)
	}
	n = node(s, store.HostKeyInsecure)
	n.Username = ""
	if _, err := x.Connect(ctx, n, nil); err == nil || !strings.Contains(err.Error(), "no SSH username") {
		t.Fatalf("no username: %v", err)
	}
}

func TestCancel(t *testing.T) {
	s := sshtest.Start(t)
	x := &Executor{KillGrace: time.Second}
	c, err := x.Connect(context.Background(), node(s, store.HostKeyInsecure), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	var out lockedBuffer // stdout and stderr are copied concurrently
	_, err = c.Run(ctx, "echo started; sleep 30", nil, &out, &out)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second || !strings.Contains(out.String(), "started") {
		t.Fatalf("cancel: err %v after %s, output %q", err, time.Since(start), out.String())
	}

	// Process trapping SIGTERM still finishes within 2*KillGrace.
	c2, err := x.Connect(context.Background(), node(s, store.HostKeyInsecure), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	start2 := time.Now()
	_, err = c2.Run(ctx2, "trap '' TERM; while true; do sleep 1; done", nil, &out, &out)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start2) > 4*x.KillGrace {
		t.Fatalf("sigterm-ignoring cancel: err %v after %s", err, time.Since(start2))
	}
}

func TestHostKeyAlgorithms(t *testing.T) {
	s := sshtest.Start(t)
	if algos := hostKeyAlgorithms(node(s, store.HostKeyStrict, s.HostKey)); len(algos) != 1 || algos[0] != "ssh-ed25519" {
		t.Fatalf("ed25519 algos = %v", algos)
	}
	if algos := hostKeyAlgorithms(node(s, store.HostKeyInsecure, s.HostKey)); algos != nil {
		t.Fatalf("insecure algos = %v", algos)
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
