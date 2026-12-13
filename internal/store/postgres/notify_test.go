package postgres_test

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store/postgres"
)

func openTest(t *testing.T) *postgres.Store {
	t.Helper()
	dsn := os.Getenv(EnvTestDSN)
	if dsn == "" {
		t.Skipf("%s not set; skipping Postgres tests", EnvTestDSN)
	}
	s, err := postgres.Open(context.Background(), dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestNotifyListen(t *testing.T) {
	a, b := openTest(t), openTest(t) // two servers
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, got := make(chan struct{}), make(chan string, 1)
	go func() { _ = b.Listen(ctx, "cc_test_channel", func() { close(ready) }, func(p string) { got <- p }) }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("not listening")
	}
	if err := a.Notify(ctx, "cc_test_channel", "hello 01H"); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if p != "hello 01H" {
			t.Fatalf("payload = %q", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
	}
}

func TestWithLock(t *testing.T) {
	a, b := openTest(t), openTest(t)
	ctx := context.Background()
	key := "test:" + time.Now().Format(time.RFC3339Nano)
	var inside, overlap atomic.Int32
	run := func(s *postgres.Store, done chan<- error) {
		done <- s.WithLock(ctx, key, func() error {
			if inside.Add(1) > 1 {
				overlap.Add(1)
			}
			time.Sleep(100 * time.Millisecond)
			inside.Add(-1)
			return nil
		})
	}
	done := make(chan error, 4)
	go run(a, done)
	go run(b, done)
	go run(a, done)
	go run(b, done)
	for range 4 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if overlap.Load() != 0 {
		t.Fatal("two holders at once")
	}
}

func TestWithLockDoesNotExhaustPool(t *testing.T) {
	s := openTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Exceed s.db's MaxOpenConns(20) concurrently while issuing DB queries inside fn.
	const callers = 25
	errs := make(chan error, callers)
	for i := range callers {
		go func(i int) {
			key := time.Now().Format(time.RFC3339Nano) + "-" + string(rune('a'+i))
			errs <- s.WithLock(ctx, key, func() error {
				return s.Ping(ctx)
			})
		}(i)
	}
	for range callers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}
