package postgres

import (
	"context"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// WithLock holds a session-scoped advisory lock on key while fn runs.
// It uses a dedicated connection pool outside s.db so locks never starve
// query connections or leave idle-in-transaction state.
func (s *Store) WithLock(ctx context.Context, key string, fn func() error) error {
	conn, err := s.lockDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("lock %s: %w", key, err)
	}
	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", "command-control:"+key); err != nil {
		_ = conn.Close()
		return fmt.Errorf("lock %s: %w", key, err)
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(uctx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", "command-control:"+key); err != nil {
			_ = conn.Raw(func(driverConn any) error {
				if sc, ok := driverConn.(*stdlib.Conn); ok {
					_ = sc.Conn().Close(uctx)
				}
				return driver.ErrBadConn
			})
		}
		_ = conn.Close()
	}()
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
