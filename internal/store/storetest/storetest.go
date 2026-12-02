// Package storetest is the conformance suite every store.Store implementation
// must pass, so the SQLite and Postgres backends stay equivalent (STO-5).
package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

// Run executes the suite. newStore must return a fresh, unmigrated store.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Run("Migrations", func(t *testing.T) { testMigrations(t, newStore(t)) })

	tests := []struct {
		name string
		fn   func(*testing.T, store.Store)
	}{
		{"Ping", testPing},
		{"Settings", testSettings},
		{"WithTxCommit", testWithTxCommit},
		{"WithTxRollback", testWithTxRollback},
		{"Users", testUsers},
		{"APITokens", testAPITokens},
		{"Projects", testProjects},
		{"RoleBindings", testRoleBindings},
		{"Credentials", testCredentials},
		{"InventoriesAndNodes", testInventoriesAndNodes},
		{"ProjectDeleteCascades", testProjectDeleteCascadesThroughReferences},
		{"Jobs", testJobs},
		{"Executions", testExecutions},
		{"HostKeys", testHostKeys},
		{"Workers", testWorkers},
		{"JoinTokens", testJoinTokens},
		{"Repositories", testRepositories},
		{"Triggers", testTriggers},
		{"Groups", testGroups},
		{"Audit", testAudit},
		{"Retention", testRetention},
		{"Logs", testLogs},
		{"StepChildren", testStepChildren},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			if _, err := s.Migrate(context.Background()); err != nil {
				t.Fatalf("Migrate: %v", err)
			}
			tt.fn(t, s)
		})
	}
}

func testMigrations(t *testing.T, s store.Store) {
	ctx := context.Background()
	pending, err := s.HasPendingMigrations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !pending {
		t.Fatal("fresh database should have pending migrations")
	}
	applied, err := s.Migrate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) == 0 {
		t.Fatal("Migrate applied nothing")
	}
	if pending, err = s.HasPendingMigrations(ctx); err != nil || pending {
		t.Fatalf("after Migrate: pending=%v err=%v", pending, err)
	}
	status, err := s.MigrationStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(status) != len(applied) {
		t.Fatalf("status lists %d migrations, applied %d", len(status), len(applied))
	}
	for _, m := range status {
		if m.State != store.MigrationApplied || m.Name == "" || m.AppliedAt.IsZero() {
			t.Errorf("unexpected status %+v", m)
		}
	}
	again, err := s.Migrate(ctx)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Migrate: applied=%d err=%v", len(again), err)
	}
}

func testPing(t *testing.T, s store.Store) {
	if err := s.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func testSettings(t *testing.T, s store.Store) {
	ctx := context.Background()

	if _, err := s.GetSetting(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("GetSetting(missing) err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteSetting(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteSetting(missing) err = %v, want ErrNotFound", err)
	}

	before := store.Now()
	first, err := s.PutSetting(ctx, "ui.theme", `"dark"`)
	if err != nil {
		t.Fatal(err)
	}
	if first.Key != "ui.theme" || first.Value != `"dark"` || first.UpdatedAt.Before(before) {
		t.Fatalf("PutSetting returned %+v", first)
	}
	got, err := s.GetSetting(ctx, "ui.theme")
	if err != nil {
		t.Fatal(err)
	}
	if !got.UpdatedAt.Equal(first.UpdatedAt) || got.UpdatedAt.Location() != time.UTC {
		t.Errorf("timestamp did not round-trip: put %v, got %v", first.UpdatedAt, got.UpdatedAt)
	}

	updated, err := s.PutSetting(ctx, "ui.theme", `"light"`)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Value != `"light"` || updated.UpdatedAt.Before(first.UpdatedAt) {
		t.Errorf("upsert returned %+v", updated)
	}

	unicode := `{"greeting":"héllo wörld ✓"}`
	if _, err := s.PutSetting(ctx, "a.unicode", unicode); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Key != "a.unicode" || list[0].Value != unicode || list[1].Key != "ui.theme" {
		t.Fatalf("ListSettings = %+v", list)
	}

	created, err := s.CreateSetting(ctx, "b.created", "v1")
	if err != nil || created.Value != "v1" {
		t.Fatalf("CreateSetting = %+v, %v", created, err)
	}
	_, err = s.CreateSetting(ctx, "b.created", "v2")
	wantErr(t, err, store.ErrConflict, "CreateSetting existing key")
	if got, _ := s.GetSetting(ctx, "b.created"); got.Value != "v1" {
		t.Fatalf("CreateSetting overwrote existing value: %q", got.Value)
	}
	if err := s.DeleteSetting(ctx, "b.created"); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteSetting(ctx, "ui.theme"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSetting(ctx, "ui.theme"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("after delete err = %v", err)
	}
}

func testWithTxCommit(t *testing.T, s store.Store) {
	ctx := context.Background()
	err := s.WithTx(ctx, func(q store.Queries) error {
		if _, err := q.PutSetting(ctx, "k1", "v1"); err != nil {
			return err
		}
		_, err := q.PutSetting(ctx, "k2", "v2")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListSettings(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("after commit: %+v, %v", list, err)
	}
}

func testWithTxRollback(t *testing.T, s store.Store) {
	ctx := context.Background()
	boom := errors.New("boom")
	err := s.WithTx(ctx, func(q store.Queries) error {
		if _, err := q.PutSetting(ctx, "k1", "v1"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("WithTx err = %v, want boom", err)
	}
	if _, err := s.GetSetting(ctx, "k1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("write survived rollback: %v", err)
	}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic was swallowed")
			}
		}()
		_ = s.WithTx(ctx, func(q store.Queries) error {
			if _, err := q.PutSetting(ctx, "k2", "v2"); err != nil {
				return err
			}
			panic("inside tx")
		})
	}()
	if _, err := s.GetSetting(ctx, "k2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("write survived panic: %v", err)
	}
}
