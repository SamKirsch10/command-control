// Package opener selects and opens the store backend named by a DSN (STO-1).
// It lives apart from package store so the backends can import store's types.
package opener

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/postgres"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

// ParseDSN returns the dialect and the backend-specific target: a file path
// for "sqlite://<path>", or the DSN itself for "postgres://" / "postgresql://".
func ParseDSN(dsn string) (store.Dialect, string, error) {
	switch {
	case strings.HasPrefix(dsn, "sqlite://"):
		path := strings.TrimPrefix(dsn, "sqlite://")
		if path == "" {
			return "", "", fmt.Errorf("sqlite DSN %q has no path", dsn)
		}
		return store.DialectSQLite, path, nil
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		return store.DialectPostgres, dsn, nil
	default:
		return "", "", fmt.Errorf("unsupported database DSN: must start with sqlite:// or postgres://")
	}
}

// Open opens the store for dsn. It does not apply migrations.
func Open(ctx context.Context, dsn string, logger *slog.Logger) (store.Store, error) {
	dialect, target, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	switch dialect {
	case store.DialectSQLite:
		return sqlite.Open(ctx, target, logger)
	default:
		return postgres.Open(ctx, target, logger)
	}
}
