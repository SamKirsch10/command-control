package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// WithLock holds a transaction-scoped advisory lock on key while fn runs.
// The lock lives on its own connection; fn may use any other.
func (s *Store) WithLock(ctx context.Context, key string, fn func() error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("lock %s: %w", key, err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("lock %s: %w", key, err)
	}
	defer tx.Rollback() //nolint:errcheck // nothing was written; this releases the lock
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "command-control:"+key); err != nil {
		return fmt.Errorf("lock %s: %w", key, err)
	}
	return fn()
}

// Notify sends payload on channel to every listening server.
func (s *Store) Notify(ctx context.Context, channel, payload string) error {
	_, err := s.db.ExecContext(ctx, "SELECT pg_notify($1, $2)", channel, payload)
	return err
}

// Listen holds a connection of its own, outside the pool, for as long as
// it listens.
func (s *Store) Listen(ctx context.Context, channel string, ready func(), fn func(payload string)) error {
	conn, err := pgx.Connect(ctx, s.dsn)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	if ready != nil {
		ready()
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		fn(n.Payload)
	}
}
