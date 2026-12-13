// Package ssh is the SSH executor (sdd/execution.md#ssh-executor).
package ssh

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/executor"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/workerapi"
)

// Executor connects to nodes over SSH.
type Executor struct {
	// DialTimeout bounds connection setup (default 15s).
	DialTimeout time.Duration
	// KillGrace is how long a cancelled command gets after SIGTERM before
	// SIGKILL and closing the session (default 5s).
	KillGrace time.Duration
	// KeepaliveInterval probes idle/blackholed SSH connections
	// (default 30s; negative disables).
	KeepaliveInterval time.Duration
}

var _ executor.Executor = (*Executor)(nil)

// HostKeyError means the node presented an untrusted host key.
type HostKeyError struct{ Msg string }

func (e *HostKeyError) Error() string { return e.Msg }

func (x *Executor) Connect(ctx context.Context, node workerapi.Node, learned func(string)) (executor.Conn, error) {
	if node.Username == "" {
		return nil, errors.New("no SSH username: set one on the node, the inventory or the credential")
	}
	auth, err := authMethods(node.Credential)
	if err != nil {
		return nil, err
	}
	timeout := x.DialTimeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	addr := net.JoinHostPort(node.Hostname, strconv.Itoa(node.Port))
	cfg := &ssh.ClientConfig{
		User:              node.Username,
		Auth:              auth,
		HostKeyCallback:   hostKeyCallback(node, learned),
		HostKeyAlgorithms: hostKeyAlgorithms(node),
		Timeout:           timeout,
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	nc, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	if dl, ok := dctx.Deadline(); ok {
		_ = nc.SetDeadline(dl)
	}
	c, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		var hk *HostKeyError
		if errors.As(err, &hk) {
			return nil, hk
		}
		return nil, fmt.Errorf("ssh %s@%s: %w", node.Username, addr, err)
	}
	_ = nc.SetDeadline(time.Time{})
	grace := x.KillGrace
	if grace == 0 {
		grace = 5 * time.Second
	}
	return newConn(ssh.NewClient(c, chans, reqs), grace, x.KeepaliveInterval), nil
}

func hostKeyAlgorithms(node workerapi.Node) []string {
	if node.HostKeyPolicy == store.HostKeyInsecure || len(node.HostKeys) == 0 {
		return nil
	}
	var algos []string
	add := func(a string) {
		if !slices.Contains(algos, a) {
			algos = append(algos, a)
		}
	}
	for _, k := range node.HostKeys {
		trusted, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k))
		if err != nil {
			continue
		}
		if trusted.Type() == ssh.KeyAlgoRSA {
			add(ssh.KeyAlgoRSASHA512)
			add(ssh.KeyAlgoRSASHA256)
			add(ssh.KeyAlgoRSA)
		} else {
			add(trusted.Type())
		}
	}
	return algos
}

func authMethods(c *workerapi.Credential) ([]ssh.AuthMethod, error) {
	if c == nil {
		return nil, errors.New("no credential: set one on the node or the inventory")
	}
	switch c.Type {
	case store.CredentialSSHKey:
		key := []byte(c.Secrets["private_key"])
		var signer ssh.Signer
		var err error
		if p := c.Secrets["passphrase"]; p != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(p))
		} else {
			signer, err = ssh.ParsePrivateKey(key)
		}
		if err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	case store.CredentialSSHPassword:
		pw := c.Secrets["password"]
		return []ssh.AuthMethod{
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = pw
				}
				return answers, nil
			}),
		}, nil
	default:
		return nil, fmt.Errorf("credential %s is a %s credential, not an SSH credential", c.Name, c.Type)
	}
}

// hostKeyCallback applies the inventory's host key policy (D-020).
func hostKeyCallback(node workerapi.Node, learned func(string)) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if node.HostKeyPolicy == store.HostKeyInsecure {
			return nil
		}
		presented := key.Marshal()
		for _, k := range node.HostKeys {
			trusted, _, _, _, err := ssh.ParseAuthorizedKey([]byte(k))
			if err != nil {
				continue
			}
			if subtle.ConstantTimeCompare(trusted.Marshal(), presented) == 1 {
				return nil
			}
		}
		fp := ssh.FingerprintSHA256(key)
		switch {
		case len(node.HostKeys) > 0:
			return &HostKeyError{fmt.Sprintf("host key for %s changed: presented %s %s does not match the trusted key. "+
				"If the host was rebuilt, a project admin can forget the old key", node.Hostname, key.Type(), fp)}
		case node.HostKeyPolicy == store.HostKeyStrict:
			return &HostKeyError{fmt.Sprintf("unknown host key %s %s for %s: the strict policy needs the key pre-loaded on the node",
				key.Type(), fp, node.Hostname)}
		default: // tofu, first contact
			if learned != nil {
				learned(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))))
			}
			return nil
		}
	}
}

type conn struct {
	client    *ssh.Client
	grace     time.Duration
	stop      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func newConn(client *ssh.Client, grace, keepalive time.Duration) *conn {
	c := &conn{client: client, grace: grace, stop: make(chan struct{})}
	if keepalive == 0 {
		keepalive = 30 * time.Second
	}
	if keepalive > 0 {
		go c.keepaliveLoop(keepalive)
	}
	return c
}

func (c *conn) keepaliveLoop(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	missed := 0
	for {
		select {
		case <-c.stop:
			return
		case <-t.C:
			if _, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				missed++
				if missed >= 3 {
					_ = c.Close()
					return
				}
			} else {
				missed = 0
			}
		}
	}
}

func (c *conn) Run(ctx context.Context, cmd string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	s, err := c.client.NewSession()
	if err != nil {
		return -1, fmt.Errorf("open session: %w", err)
	}
	defer s.Close()
	if stdin != nil {
		s.Stdin = stdin
	}
	s.Stdout, s.Stderr = stdout, stderr
	if err := s.Start(cmd); err != nil {
		return -1, fmt.Errorf("start command: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()

	select {
	case err := <-done:
		return exitCode(err)
	case <-ctx.Done():
		// Ask nicely, then escalate to SIGKILL and close the channel/client.
		_ = s.Signal(ssh.SIGTERM)
		select {
		case err := <-done:
			code, _ := exitCode(err)
			return code, ctx.Err()
		case <-time.After(c.grace):
			_ = s.Signal(ssh.SIGKILL)
			_ = s.Close()
			select {
			case <-done:
			case <-time.After(c.grace):
				_ = c.Close()
				<-done
			}
			return -1, ctx.Err()
		}
	}
}

func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		if ee.Signal() != "" {
			return -1, fmt.Errorf("killed by signal %s", ee.Signal())
		}
		return ee.ExitStatus(), nil
	}
	var missing *ssh.ExitMissingError
	if errors.As(err, &missing) {
		return -1, errors.New("the command ended without an exit status (connection lost?)")
	}
	return -1, err
}

func (c *conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.stop)
		c.closeErr = c.client.Close()
	})
	return c.closeErr
}
