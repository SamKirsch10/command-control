// Package sqlite implements store.Store on SQLite using the pure-Go
// modernc.org/sqlite driver (no cgo, STO-11). It is the default backend for
// standalone mode and supports exactly one server process (STO-2, STO-3).
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/sqlite/gen"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// timeLayout is fixed-width so stored timestamps sort lexically.
const timeLayout = "2006-01-02T15:04:05.000000Z"

// Migrations returns the embedded goose migrations.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

type keyLock struct {
	ch   chan struct{}
	refs int
}

// Store is a SQLite-backed store.Store.
type Store struct {
	*store.Migrator
	queries
	db *sql.DB

	locksMu sync.Mutex
	locks   map[string]*keyLock
}

var _ store.Store = (*Store)(nil)

// Open opens (creating if needed) the database file at path in WAL mode.
func Open(ctx context.Context, path string, logger *slog.Logger) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("invalid sqlite path %q", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	// The database will hold credentials. Create it owner-only; SQLite gives
	// the -wal and -shm files the same permissions.
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	f.Close()
	// busy_timeout plus BEGIN IMMEDIATE (_txlock) lets concurrent writers wait
	// for the lock instead of failing with SQLITE_BUSY on lock upgrade.
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(ON)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	m, err := store.NewMigrator(store.DialectSQLite, db, Migrations(), logger, goMigrations()...)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{Migrator: m, queries: queries{q: gen.New(db)}, db: db}, nil
}

func (s *Store) Dialect() store.Dialect { return store.DialectSQLite }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) Close() error { return s.db.Close() }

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
	return toSetting(row)
}

func (q queries) ListSettings(ctx context.Context) ([]store.Setting, error) {
	rows, err := q.q.ListSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.Setting, 0, len(rows))
	for _, r := range rows {
		s, err := toSetting(r)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (q queries) PutSetting(ctx context.Context, key, value string) (store.Setting, error) {
	row, err := q.q.PutSetting(ctx, gen.PutSettingParams{
		Key:       key,
		Value:     value,
		UpdatedAt: store.Now().Format(timeLayout),
	})
	if err != nil {
		return store.Setting{}, err
	}
	return toSetting(row)
}

func (q queries) CreateSetting(ctx context.Context, key, value string) (store.Setting, error) {
	row, err := q.q.CreateSetting(ctx, gen.CreateSettingParams{Key: key, Value: value, UpdatedAt: ts(store.Now())})
	if err != nil {
		return store.Setting{}, mapErr(err, "create setting "+key)
	}
	return toSetting(row)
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

func toSetting(r gen.Setting) (store.Setting, error) {
	t, err := time.Parse(timeLayout, r.UpdatedAt)
	if err != nil {
		return store.Setting{}, fmt.Errorf("setting %q: parse updated_at: %w", r.Key, err)
	}
	return store.Setting{Key: r.Key, Value: r.Value, UpdatedAt: t}, nil
}

// WithLock serializes callers on key within this process while honoring ctx.
func (s *Store) WithLock(ctx context.Context, key string, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.locksMu.Lock()
	if s.locks == nil {
		s.locks = map[string]*keyLock{}
	}
	kl := s.locks[key]
	if kl == nil {
		kl = &keyLock{ch: make(chan struct{}, 1)}
		s.locks[key] = kl
	}
	kl.refs++
	s.locksMu.Unlock()

	releaseRef := func() {
		s.locksMu.Lock()
		kl.refs--
		if kl.refs == 0 && s.locks[key] == kl {
			delete(s.locks, key)
		}
		s.locksMu.Unlock()
	}

	select {
	case kl.ch <- struct{}{}:
	case <-ctx.Done():
		releaseRef()
		return ctx.Err()
	}
	defer func() {
		<-kl.ch
		releaseRef()
	}()
	return fn()
}
