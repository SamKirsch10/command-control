package opener

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/postgres"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

func TestParseDSN(t *testing.T) {
	tests := []struct {
		dsn     string
		dialect store.Dialect
		target  string
		wantErr bool
	}{
		{"sqlite:///var/lib/cc/cc.db", store.DialectSQLite, "/var/lib/cc/cc.db", false},
		{"sqlite://data/cc.db", store.DialectSQLite, "data/cc.db", false},
		{"sqlite://", "", "", true},
		{"postgres://u:p@db:5432/cc?sslmode=require", store.DialectPostgres, "postgres://u:p@db:5432/cc?sslmode=require", false},
		{"postgresql://db/cc", store.DialectPostgres, "postgresql://db/cc", false},
		{"mysql://db/cc", "", "", true},
		{"", "", "", true},
	}
	for _, tt := range tests {
		dialect, target, err := ParseDSN(tt.dsn)
		if (err != nil) != tt.wantErr || dialect != tt.dialect || target != tt.target {
			t.Errorf("ParseDSN(%q) = %q, %q, %v", tt.dsn, dialect, target, err)
		}
	}
}

// TestMigrationsInLockstep enforces STO-9: both dialects define the same
// migration versions with the same names, so a version means the same schema.
// A SQLite migration that must be written in Go (a table rebuild) stands in
// for the Postgres file of the same version.
func TestMigrationsInLockstep(t *testing.T) {
	names := func(fsys fs.FS, goVersions map[int64]string) []string {
		entries, err := fs.Glob(fsys, "*.sql")
		if err != nil {
			t.Fatal(err)
		}
		for v, name := range goVersions {
			entries = append(entries, fmt.Sprintf("%05d_%s.sql", v, name))
		}
		slices.Sort(entries)
		return entries
	}
	sq, pg := names(sqlite.Migrations(), sqlite.GoMigrationNames()), names(postgres.Migrations(), nil)
	if len(sq) == 0 {
		t.Fatal("no migrations found")
	}
	if !reflect.DeepEqual(sq, pg) {
		t.Fatalf("migration files differ between dialects:\n  sqlite:   %v\n  postgres: %v", sq, pg)
	}
}

// TestSharedAdaptersInSync checks that the adapter files shared between the
// dialects are identical apart from the package clause and gen import.
func TestSharedAdaptersInSync(t *testing.T) {
	for _, name := range []string{"executions.go", "workers.go", "repositories.go", "triggers.go", "groups.go", "audit.go", "logs.go"} {
		read := func(dialect string) string {
			b, err := os.ReadFile(filepath.Join("..", dialect, name))
			if err != nil {
				t.Fatal(err)
			}
			s := strings.Replace(string(b), "package "+dialect+"\n", "package X\n", 1)
			return strings.Replace(s, "internal/store/"+dialect+"/gen\"", "internal/store/X/gen\"", 1)
		}
		if read("sqlite") != read("postgres") {
			t.Errorf("%s differs between sqlite and postgres; regenerate one from the other", name)
		}
	}
}
