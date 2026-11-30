package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/store"
)

func testWorkers(t *testing.T, s store.Store) {
	ctx := context.Background()
	exp := store.Now().Add(30 * 24 * time.Hour)
	w, err := s.CreateWorker(ctx, store.NewWorker{
		ID: store.NewID(), Name: "dmz-1", PinnedLabels: map[string]string{"zone": "dmz"}, CertSerial: "01", CertExpiresAt: &exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if w.PinnedLabels["zone"] != "dmz" || w.LastSeenAt != nil || w.Labels == nil || !w.CertExpiresAt.Equal(exp) {
		t.Fatalf("CreateWorker = %+v", w)
	}
	_, err = s.CreateWorker(ctx, store.NewWorker{ID: store.NewID(), Name: "dmz-1"})
	wantErr(t, err, store.ErrConflict, "duplicate worker name")

	at := store.Now()
	reg := store.WorkerRegistration{Labels: map[string]string{"zone": "lan", "os": "linux"}, Capabilities: []string{"ssh", "ansible-host"}, Capacity: 4, Version: "1.0"}
	if err := s.RegisterWorker(ctx, w.ID, reg, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWorkerByName(ctx, "dmz-1")
	if err != nil || got.Capacity != 4 || len(got.Capabilities) != 2 || got.LastSeenAt == nil || !got.LastSeenAt.Equal(at) {
		t.Fatalf("after register = %+v, %v", got, err)
	}
	if l := got.EffectiveLabels(); l["zone"] != "dmz" || l["os"] != "linux" {
		t.Fatalf("pinned labels must win: %v", l)
	}
	later := at.Add(time.Minute)
	if err := s.TouchWorker(ctx, w.ID, later); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateWorkerCertificate(ctx, w.ID, "02", exp.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetWorker(ctx, w.ID)
	if !got.LastSeenAt.Equal(later) || got.CertSerial != "02" {
		t.Fatalf("after touch and renew = %+v", got)
	}
	wantErr(t, s.TouchWorker(ctx, "nope", later), store.ErrNotFound, "touch missing worker")

	if ok, _ := s.RevokeWorker(ctx, w.ID, later); !ok {
		t.Fatal("revoke failed")
	}
	if ok, _ := s.RevokeWorker(ctx, w.ID, later); ok {
		t.Fatal("revoked twice")
	}
	wantErr(t, s.UpdateWorkerCertificate(ctx, w.ID, "03", exp), store.ErrNotFound, "renew a revoked worker")
	if all, _ := s.ListWorkers(ctx); len(all) != 1 || all[0].RevokedAt == nil {
		t.Fatalf("ListWorkers = %+v", all)
	}
	if err := s.DeleteWorker(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	_, err = s.GetWorker(ctx, w.ID)
	wantErr(t, err, store.ErrNotFound, "deleted worker")
}

func testJoinTokens(t *testing.T, s store.Store) {
	ctx := context.Background()
	u := mustUser(t, s, "admin", true)
	now := store.Now()
	tok, err := s.CreateJoinToken(ctx, store.NewJoinToken{
		ID: store.NewID(), Description: "dmz", SecretHash: "h", Labels: map[string]string{"zone": "dmz"},
		MaxUses: 2, ExpiresAt: now.Add(time.Hour), CreatedBy: &u.ID, CreatedByName: "admin",
	})
	if err != nil || tok.Uses != 0 || tok.Labels["zone"] != "dmz" || !tok.Usable(now) {
		t.Fatalf("CreateJoinToken = %+v, %v", tok, err)
	}
	for i := range 2 {
		if ok, err := s.UseJoinToken(ctx, tok.ID, now); !ok || err != nil {
			t.Fatalf("use %d: %v %v", i, ok, err)
		}
	}
	if ok, _ := s.UseJoinToken(ctx, tok.ID, now); ok {
		t.Fatal("used past max_uses")
	}

	unlimited, _ := s.CreateJoinToken(ctx, store.NewJoinToken{ID: store.NewID(), SecretHash: "h2", MaxUses: 0, ExpiresAt: now.Add(time.Hour)})
	for range 3 {
		if ok, _ := s.UseJoinToken(ctx, unlimited.ID, now); !ok {
			t.Fatal("unlimited token refused")
		}
	}
	if ok, _ := s.UseJoinToken(ctx, unlimited.ID, now.Add(2*time.Hour)); ok {
		t.Fatal("expired token accepted")
	}
	if ok, _ := s.RevokeJoinToken(ctx, unlimited.ID, now); !ok {
		t.Fatal("revoke failed")
	}
	if ok, _ := s.UseJoinToken(ctx, unlimited.ID, now); ok {
		t.Fatal("revoked token accepted")
	}
	got, _ := s.GetJoinToken(ctx, unlimited.ID)
	if got.Uses != 3 || got.RevokedAt == nil || got.Usable(now) {
		t.Fatalf("GetJoinToken = %+v", got)
	}
	if all, _ := s.ListJoinTokens(ctx); len(all) != 2 || all[0].ID != unlimited.ID {
		t.Fatalf("ListJoinTokens = %+v", all)
	}
}
