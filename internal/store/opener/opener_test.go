package opener

import (
	"io/fs"
	"reflect"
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
func TestMigrationsInLockstep(t *testing.T) {
	names := func(fsys fs.FS) []string {
		entries, err := fs.Glob(fsys, "*.sql")
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	sq, pg := names(sqlite.Migrations()), names(postgres.Migrations())
	if len(sq) == 0 {
		t.Fatal("no migrations found")
	}
	if !reflect.DeepEqual(sq, pg) {
		t.Fatalf("migration files differ between dialects:\n  sqlite:   %v\n  postgres: %v", sq, pg)
	}
}
