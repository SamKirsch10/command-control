// Package store defines the persistence interface used by the rest of the
// application (D-019, sdd/storage.md). Implementations live in the sqlite and
// postgres subpackages; callers depend only on Store, Queries and the domain
// types declared here, never on sqlc-generated code.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Dialect identifies the database backend.
type Dialect string

const (
	DialectSQLite   Dialect = "sqlite"
	DialectPostgres Dialect = "postgres"
)

var (
	// ErrNotFound is returned when a requested record does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned when a write violates a uniqueness or reference constraint.
	ErrConflict = errors.New("conflict")
)

// MaxPageSize caps Page.Limit.
const MaxPageSize = 500

// Setting is a runtime setting stored in the database (CFG-6). Value is an
// opaque string; callers encode structured values as JSON.
type Setting struct {
	Key       string
	Value     string
	UpdatedAt time.Time
}

// Queries is the data access surface, usable both directly and inside a
// transaction (see Store.WithTx).
type Queries interface {
	SettingQueries
	UserQueries
	APITokenQueries
	ProjectQueries
	RoleBindingQueries
	CredentialQueries
	InventoryQueries
	NodeQueries
	JobQueries
	ExecutionQueries
	HostKeyQueries
	WorkerQueries
	RepositoryQueries
	TriggerQueries
	GroupQueries
	AuditQueries
}

// SettingQueries manages runtime settings.
type SettingQueries interface {
	GetSetting(ctx context.Context, key string) (Setting, error)
	ListSettings(ctx context.Context) ([]Setting, error)
	PutSetting(ctx context.Context, key, value string) (Setting, error)
	// CreateSetting inserts a setting, failing with ErrConflict if it exists.
	CreateSetting(ctx context.Context, key, value string) (Setting, error)
	DeleteSetting(ctx context.Context, key string) error
}

// Store is a database connection plus its schema management.
type Store interface {
	Queries
	// WithTx runs fn in a transaction, committing if it returns nil and
	// rolling back otherwise.
	WithTx(ctx context.Context, fn func(Queries) error) error

	Migrate(ctx context.Context) ([]Migration, error)
	MigrationStatus(ctx context.Context) ([]Migration, error)
	HasPendingMigrations(ctx context.Context) (bool, error)

	Ping(ctx context.Context) error
	Dialect() Dialect
	Close() error
}

// Now returns the current time at the precision every backend can store
// (Postgres timestamps are microsecond precision), so values round-trip exactly.
func Now() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// RunInTx runs fn in a transaction on db. It rolls back on error or panic.
func RunInTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
			}
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

// NormalizeLimit applies the default (100) and MaxPageSize to a page limit.
func NormalizeLimit(n int) int {
	switch {
	case n <= 0:
		return 100
	case n > MaxPageSize:
		return MaxPageSize
	default:
		return n
	}
}
