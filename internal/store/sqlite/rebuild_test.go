package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestRebuildKeepsRows applies the table-rebuild migration to a database
// with data: rows referencing the rebuilt tables must survive (no cascade),
// and the widened constraints must accept the new kinds.
func TestRebuildKeepsRows(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, s.db, Migrations(), goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(goMigrations()...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 5); err != nil {
		t.Fatal(err)
	}
	const now = "2026-01-01T00:00:00.000000Z"
	for _, stmt := range []string{
		`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('p', 'web', '` + now + `', '` + now + `')`,
		`INSERT INTO inventories (id, project_id, name, created_at, updated_at) VALUES ('i', 'p', 'prod', '` + now + `', '` + now + `')`,
		`INSERT INTO nodes (id, inventory_id, name, hostname, created_at, updated_at) VALUES ('n', 'i', 'web-01', 'h', '` + now + `', '` + now + `')`,
		`INSERT INTO executions (id, project_id, kind, spec, trigger, status, queued_at) VALUES ('e', 'p', 'job', '{}', 'manual', 'succeeded', '` + now + `')`,
		`INSERT INTO execution_nodes (execution_id, name, position, hostname, status) VALUES ('e', 'web-01', 0, 'h', 'succeeded')`,
		`INSERT INTO step_results (execution_id, step_index, step_id, node_name, status) VALUES ('e', 0, 'a', 'web-01', 'succeeded')`,
	} {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := p.UpTo(ctx, 6); err != nil {
		t.Fatal(err)
	}
	for table, want := range map[string]int{"nodes": 1, "execution_nodes": 1, "step_results": 1, "inventories": 1, "executions": 1} {
		var n int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d rows (%v), want %d", table, n, err, want)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO executions (id, project_id, kind, spec, trigger, status, queued_at) VALUES ('s', 'p', 'system', '{}', 'sync', 'queued', '`+now+`')`); err != nil {
		t.Errorf("system execution refused: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE inventories SET kind = 'ansible-file' WHERE id = 'i'`); err != nil {
		t.Errorf("ansible-file inventory refused: %v", err)
	}
	var fk int
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d after the migration", fk)
	}
	// Deleting the inventory still cascades to its nodes.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM inventories WHERE id = 'i'`); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRowContext(ctx, "SELECT count(*) FROM nodes").Scan(&n)
	if n != 0 {
		t.Errorf("nodes left after deleting the inventory: %d", n)
	}
	// Downgrading needs rows the old constraints accept.
	if _, err := s.db.ExecContext(ctx, `DELETE FROM executions WHERE kind = 'system'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Down(ctx); err != nil { // and back
		t.Fatalf("down: %v", err)
	}
}
