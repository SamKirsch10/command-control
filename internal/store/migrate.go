package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// MigrationState is whether a migration has been applied.
type MigrationState string

const (
	MigrationApplied MigrationState = "applied"
	MigrationPending MigrationState = "pending"
)

// Migration describes one schema migration.
type Migration struct {
	Version   int64
	Name      string
	State     MigrationState
	AppliedAt time.Time
}

// Migrator applies the embedded goose migrations for one dialect (STO-4, STO-9).
// Store implementations embed it.
type Migrator struct {
	provider *goose.Provider
}

// NewMigrator creates a migrator over migrations (a directory of goose .sql
// files) plus any Go migrations.
func NewMigrator(dialect Dialect, db *sql.DB, migrations fs.FS, logger *slog.Logger, goMigrations ...*goose.Migration) (*Migrator, error) {
	opts := []goose.ProviderOption{goose.WithDisableGlobalRegistry(true)}
	if len(goMigrations) > 0 {
		opts = append(opts, goose.WithGoMigrations(goMigrations...))
	}
	if logger != nil {
		opts = append(opts, goose.WithSlog(logger.With("component", "migrate")))
	}
	var gooseDialect goose.Dialect
	switch dialect {
	case DialectSQLite:
		gooseDialect = goose.DialectSQLite3
	case DialectPostgres:
		gooseDialect = goose.DialectPostgres
		// Several server replicas may start at once; an advisory lock makes
		// them apply migrations one at a time. Waiters retry every second
		// (goose defaults to 5s) for up to 5 minutes.
		locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(1, 300))
		if err != nil {
			return nil, fmt.Errorf("migration locker: %w", err)
		}
		opts = append(opts, goose.WithSessionLocker(locker))
	default:
		return nil, fmt.Errorf("unsupported dialect %q", dialect)
	}
	p, err := goose.NewProvider(gooseDialect, db, migrations, opts...)
	if err != nil {
		return nil, fmt.Errorf("migration provider: %w", err)
	}
	return &Migrator{provider: p}, nil
}

// Migrate applies all pending migrations and returns the ones it applied.
func (m *Migrator) Migrate(ctx context.Context) ([]Migration, error) {
	results, err := m.provider.Up(ctx)
	if err != nil {
		return nil, fmt.Errorf("apply migrations: %w", err)
	}
	applied := make([]Migration, 0, len(results))
	for _, r := range results {
		applied = append(applied, Migration{
			Version: r.Source.Version,
			Name:    migrationName(r.Source.Path),
			State:   MigrationApplied,
		})
	}
	return applied, nil
}

// MigrationStatus lists every known migration and whether it is applied.
func (m *Migrator) MigrationStatus(ctx context.Context) ([]Migration, error) {
	statuses, err := m.provider.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("migration status: %w", err)
	}
	out := make([]Migration, 0, len(statuses))
	for _, s := range statuses {
		state := MigrationPending
		if s.State == goose.StateApplied {
			state = MigrationApplied
		}
		out = append(out, Migration{
			Version:   s.Source.Version,
			Name:      migrationName(s.Source.Path),
			State:     state,
			AppliedAt: s.AppliedAt,
		})
	}
	return out, nil
}

// HasPendingMigrations reports whether any migration has not been applied.
func (m *Migrator) HasPendingMigrations(ctx context.Context) (bool, error) {
	pending, err := m.provider.HasPending(ctx)
	if err != nil {
		return false, fmt.Errorf("check pending migrations: %w", err)
	}
	return pending, nil
}

// migrationName turns "migrations/00001_settings.sql" into "settings".
func migrationName(p string) string {
	name := strings.TrimSuffix(path.Base(p), ".sql")
	if _, rest, ok := strings.Cut(name, "_"); ok && rest != "" {
		return rest
	}
	return name
}
