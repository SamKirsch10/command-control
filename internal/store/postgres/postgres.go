// Package postgres implements store.Store on PostgreSQL via pgx/v5 (STO-11).
// It is required for multi-server (HA) deployments (STO-3).
package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the embedded goose migrations.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

// Store is a Postgres-backed store.Store.
type Store struct {
	*store.Migrator
	queries
	db     *sql.DB
	lockDB *sql.DB
	dsn    string
}

var (
	_ store.Store    = (*Store)(nil)
	_ store.Notifier = (*Store)(nil)
)

// Open connects using a postgres:// DSN.
func Open(ctx context.Context, dsn string, logger *slog.Logger) (*Store, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxIdleTime(5 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	m, err := store.NewMigrator(store.DialectPostgres, db, Migrations(), logger)
	if err != nil {
		db.Close()
		return nil, err
	}
	lockDB, err := sql.Open("pgx", dsn)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open postgres lock pool: %w", err)
	}
	lockDB.SetMaxIdleConns(4)
	lockDB.SetConnMaxIdleTime(2 * time.Minute)
	return &Store{Migrator: m, queries: queries{q: gen.New(db)}, db: db, lockDB: lockDB, dsn: dsn}, nil
}

func (s *Store) Dialect() store.Dialect { return store.DialectPostgres }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) Close() error { return errors.Join(s.db.Close(), s.lockDB.Close()) }

func (s *Store) WithTx(ctx context.Context, fn func(store.Queries) error) error {
	return store.RunInTx(ctx, s.db, func(tx *sql.Tx) error {
		return fn(queries{q: s.q.WithTx(tx)})
	})
}

// queries adapts the sqlc-generated code to store.Queries.
type queries struct {
	q *gen.Queries
}

func (q queries) GetSetting(ctx context.Context, key string) (store.Setting, error) {
	row, err := q.q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Setting{}, fmt.Errorf("setting %q: %w", key, store.ErrNotFound)
	}
	if err != nil {
		return store.Setting{}, err
	}
	return toSetting(row), nil
}

func (q queries) ListSettings(ctx context.Context) ([]store.Setting, error) {
	rows, err := q.q.ListSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.Setting, 0, len(rows))
	for _, r := range rows {
		out = append(out, toSetting(r))
	}
	return out, nil
}

func (q queries) PutSetting(ctx context.Context, key, value string) (store.Setting, error) {
	row, err := q.q.PutSetting(ctx, gen.PutSettingParams{Key: key, Value: value, UpdatedAt: store.Now()})
	if err != nil {
		return store.Setting{}, err
	}
	return toSetting(row), nil
}

func (q queries) CreateSetting(ctx context.Context, key, value string) (store.Setting, error) {
	row, err := q.q.CreateSetting(ctx, gen.CreateSettingParams{Key: key, Value: value, UpdatedAt: store.Now()})
	if err != nil {
		return store.Setting{}, mapErr(err, "create setting "+key)
	}
	return toSetting(row), nil
}

func (q queries) DeleteSetting(ctx context.Context, key string) error {
	n, err := q.q.DeleteSetting(ctx, key)
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("setting %q: %w", key, store.ErrNotFound)
	}
	return nil
}

func toSetting(r gen.Setting) store.Setting {
	return store.Setting{Key: r.Key, Value: r.Value, UpdatedAt: r.UpdatedAt.UTC()}
}
