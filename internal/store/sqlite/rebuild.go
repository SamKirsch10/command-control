package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3"
)

// GoMigrationNames names the Go migrations by version, matching the
// Postgres migration files of the same version (STO-9).
func GoMigrationNames() map[int64]string { return map[int64]string{6: "kinds"} }

// goMigrations are migrations SQL alone can't do in SQLite.
func goMigrations() []*goose.Migration {
	return []*goose.Migration{
		// 00006: allow system executions (inventory syncs) and Ansible
		// inventories. SQLite can only change a CHECK constraint by
		// rebuilding the table.
		goose.NewGoMigration(6,
			&goose.GoFunc{RunDB: func(ctx context.Context, db *sql.DB) error {
				return rebuild(ctx, db, map[string][2]string{
					"executions":  {"CHECK (kind IN ('job', 'adhoc'))", "CHECK (kind IN ('job', 'adhoc', 'system'))"},
					"inventories": {"CHECK (kind IN ('static'))", "CHECK (kind IN ('static', 'ansible-file', 'ansible-plugin'))"},
				})
			}},
			&goose.GoFunc{RunDB: func(ctx context.Context, db *sql.DB) error {
				return rebuild(ctx, db, map[string][2]string{
					"executions":  {"CHECK (kind IN ('job', 'adhoc', 'system'))", "CHECK (kind IN ('job', 'adhoc'))"},
					"inventories": {"CHECK (kind IN ('static', 'ansible-file', 'ansible-plugin'))", "CHECK (kind IN ('static'))"},
				})
			}},
		),
	}
}

// rebuild replaces text in tables' definitions by recreating them, following
// SQLite's procedure (https://sqlite.org/lang_altertable.html#otheralter):
// on one connection with foreign keys off, so dropping the old table doesn't
// cascade to the rows that reference it, then checking the keys before commit.
// The new definitions are the stored ones with the replacement applied, so
// column order and indexes stay exactly as they were.
func rebuild(ctx context.Context, db *sql.DB, edits map[string][2]string) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON") //nolint:errcheck
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	for table, edit := range edits {
		var def string
		if err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = ?", table).Scan(&def); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
		if strings.Count(def, edit[0]) != 1 {
			return fmt.Errorf("%s: expected definition text %q not found", table, edit[0])
		}
		var indexes []string
		rows, err := tx.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL", table)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				return err
			}
			indexes = append(indexes, s)
		}
		rows.Close()
		// The stored text names the table, quoted after an earlier rename; the
		// definition proper starts at the column list.
		def = strings.Replace(def, edit[0], edit[1], 1)
		newDef := "CREATE TABLE " + table + "_new " + def[strings.Index(def, "("):]
		for _, stmt := range []string{
			newDef,
			"INSERT INTO " + table + "_new SELECT * FROM " + table,
			"DROP TABLE " + table,
			"ALTER TABLE " + table + "_new RENAME TO " + table,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		for _, idx := range indexes {
			if _, err := tx.ExecContext(ctx, idx); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
	}
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	bad := rows.Next()
	rows.Close()
	if bad {
		return fmt.Errorf("foreign key violations after rebuilding tables")
	}
	return tx.Commit()
}
