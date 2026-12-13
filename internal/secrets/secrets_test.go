package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

func mustKey(t *testing.T) Key {
	t.Helper()
	s, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	k, err := ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := NewKeyring(mustKey(t))
	sealed, err := k.Seal([]byte("hunter2"), "credential:1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "hunter2") || !IsSealed(sealed) || KeyID(sealed) != k.CurrentKeyID() {
		t.Fatalf("sealed = %q", sealed)
	}
	pt, err := k.Open(sealed, "credential:1")
	if err != nil || string(pt) != "hunter2" {
		t.Fatalf("Open = %q, %v", pt, err)
	}
	again, _ := k.Seal([]byte("hunter2"), "credential:1")
	if again == sealed {
		t.Fatal("sealing is deterministic; nonces/DEKs are not random")
	}

	// Bound to its record: moving a value to another row fails.
	if _, err := k.Open(sealed, "credential:2"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("open with other aad: %v", err)
	}
	parts := strings.Split(sealed, ".")
	tampered := strings.Join([]string{parts[0], parts[1], parts[2], parts[3][:len(parts[3])-4] + "AAAA"}, ".")
	if _, err := k.Open(tampered, "credential:1"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("open tampered: %v", err)
	}
	if _, err := NewKeyring(mustKey(t)).Open(sealed, "credential:1"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("open with another key: %v", err)
	}
	for _, bad := range []string{"", "v1.x", "v2.a.b.c", "v1.id.!!.!!"} {
		if _, err := k.Open(bad, "x"); !errors.Is(err, ErrDecrypt) {
			t.Errorf("Open(%q) = %v", bad, err)
		}
	}
}

func TestRotation(t *testing.T) {
	old, next := mustKey(t), mustKey(t)
	sealed, _ := NewKeyring(old).Seal([]byte("v"), "a")

	ring := NewKeyring(next, old)
	if pt, err := ring.Open(sealed, "a"); err != nil || string(pt) != "v" {
		t.Fatalf("open with previous key: %q %v", pt, err)
	}
	rewrapped, changed, err := ring.Rewrap(sealed, "a")
	if err != nil || !changed || KeyID(rewrapped) != next.ID {
		t.Fatalf("Rewrap = %q %v %v", rewrapped, changed, err)
	}
	if _, changed, _ := ring.Rewrap(rewrapped, "a"); changed {
		t.Fatal("rewrapping a current value changed it")
	}
	if pt, err := NewKeyring(next).Open(rewrapped, "a"); err != nil || string(pt) != "v" {
		t.Fatalf("rewrapped value needs the old key: %v", err)
	}
}

func TestParseKey(t *testing.T) {
	if _, err := ParseKey("c2hvcnQ="); err == nil {
		t.Error("short key accepted")
	}
	if _, err := ParseKey("not base64!!"); err == nil {
		t.Error("garbage accepted")
	}
	s, _ := GenerateKey()
	a, _ := ParseKey(s)
	b, _ := ParseKey("  " + s + "\n")
	if a.ID != b.ID || len(a.ID) != 8 {
		t.Errorf("IDs %q %q", a.ID, b.ID)
	}
}

func TestLoadKeyring(t *testing.T) {
	dir := t.TempDir()

	// SQLite without config: generate once, then reuse.
	k1, err := LoadKeyring(Source{DataDir: dir, Dialect: store.DialectSQLite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, GeneratedKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", fi, err)
	}
	k2, _ := LoadKeyring(Source{DataDir: dir, Dialect: store.DialectSQLite}, nil)
	if k1.CurrentKeyID() != k2.CurrentKeyID() {
		t.Fatal("generated key not reused")
	}

	// Postgres requires a configured key.
	if _, err := LoadKeyring(Source{DataDir: dir, Dialect: store.DialectPostgres}, nil); err == nil || !strings.Contains(err.Error(), "required with Postgres") {
		t.Fatalf("postgres without key: %v", err)
	}

	encoded, _ := GenerateKey()
	keyFile := filepath.Join(dir, "configured.key")
	if err := os.WriteFile(keyFile, []byte(encoded+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	k3, err := LoadKeyring(Source{KeyFile: keyFile, PreviousKeyFiles: []string{filepath.Join(dir, GeneratedKeyFile)}, Dialect: store.DialectPostgres}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if k3.CurrentKeyID() == k1.CurrentKeyID() {
		t.Fatal("configured key not used")
	}
	sealed, _ := k1.Seal([]byte("x"), "a")
	if _, err := k3.Open(sealed, "a"); err != nil {
		t.Fatalf("previous key not usable: %v", err)
	}
	if _, err := LoadKeyring(Source{Key: encoded, KeyFile: keyFile}, nil); err == nil {
		t.Fatal("both key and key file accepted")
	}
}

func newStore(t *testing.T) store.Store {
	t.Helper()
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "cc.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCanaryAndRewrapAll(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	old := mustKey(t)
	ring := NewKeyring(old)

	if err := VerifyCanary(ctx, st, ring); err != nil {
		t.Fatalf("first VerifyCanary: %v", err)
	}
	if err := VerifyCanary(ctx, st, ring); err != nil {
		t.Fatalf("second VerifyCanary: %v", err)
	}
	if err := VerifyCanary(ctx, st, NewKeyring(mustKey(t))); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("wrong key: %v", err)
	}

	p, _ := st.CreateProject(ctx, store.NewProject{Name: "p"})
	id := store.NewID()
	sealed, _ := ring.Seal([]byte(`{"password":"x"}`), CredentialAAD(id))
	if _, err := st.CreateCredential(ctx, store.NewCredential{ID: id, ProjectID: p.ID, Name: "c", Type: store.CredentialGeneric, SecretData: sealed}); err != nil {
		t.Fatal(err)
	}
	sessionKey, _ := ring.Seal([]byte("k"), SettingAAD("auth.session_key"))
	if _, err := st.PutSetting(ctx, "auth.session_key", sessionKey); err != nil {
		t.Fatal(err)
	}

	repo, err := st.CreateRepository(ctx, store.NewRepository{ProjectID: p.ID, Name: "r", URL: "https://example.com/r.git", Ref: "main", ResourceDir: ".command-control"})
	if err != nil {
		t.Fatal(err)
	}
	repoSecret, _ := ring.Seal([]byte("push"), RepositoryWebhookAAD(repo.ID))
	repo.WebhookSecret = repoSecret
	if _, err := st.UpdateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	job, _ := st.CreateJob(ctx, store.NewJob{ProjectID: p.ID, Name: "j", Spec: []byte(`{}`)})
	hookID := store.NewID()
	hookSecret, _ := ring.Seal([]byte("hook"), WebhookAAD(hookID))
	if _, err := st.CreateWebhook(ctx, store.NewWebhook{ID: hookID, ProjectID: p.ID, JobID: job.ID, Name: "h", Token: "t", AuthType: store.WebhookHMAC,
		Secret: hookSecret, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	exID := store.NewID()
	exSecret, _ := ring.Seal([]byte(`{"token":"s3cr3t"}`), ExecutionAAD(exID))
	if _, err := st.CreateExecution(ctx, store.NewExecution{ID: exID, ProjectID: p.ID, JobID: &job.ID, Kind: store.KindJob,
		JobName: "j", Spec: []byte(`{}`), SecretOptions: exSecret, Trigger: "manual"}); err != nil {
		t.Fatal(err)
	}

	next := mustKey(t)
	rotated := NewKeyring(next, old)
	n, err := RewrapAll(ctx, st, rotated)
	if err != nil || n != 6 {
		t.Fatalf("RewrapAll = %d, %v (want canary, session key, credential, repository, job webhook, and execution secret options)", n, err)
	}
	if n, _ := RewrapAll(ctx, st, rotated); n != 0 {
		t.Fatalf("second RewrapAll changed %d values", n)
	}

	// After rewrapping, the old key can be dropped.
	onlyNew := NewKeyring(next)
	if err := VerifyCanary(ctx, st, onlyNew); err != nil {
		t.Fatalf("canary after rewrap: %v", err)
	}
	if r, _ := st.GetRepository(ctx, repo.ID); r.WebhookSecret == repoSecret {
		t.Fatal("repository webhook secret wasn't rewrapped")
	} else if pt, err := onlyNew.Open(r.WebhookSecret, RepositoryWebhookAAD(repo.ID)); err != nil || string(pt) != "push" {
		t.Fatalf("repository webhook secret after rewrap: %q %v", pt, err)
	}
	if w, _ := st.GetWebhook(ctx, hookID); w.Secret == hookSecret {
		t.Fatal("webhook secret wasn't rewrapped")
	} else if pt, err := onlyNew.Open(w.Secret, WebhookAAD(hookID)); err != nil || string(pt) != "hook" {
		t.Fatalf("webhook secret after rewrap: %q %v", pt, err)
	}
	if ex, _ := st.GetExecution(ctx, exID); ex.SecretOptions == exSecret {
		t.Fatal("execution secret options weren't rewrapped")
	} else if pt, err := onlyNew.Open(ex.SecretOptions, ExecutionAAD(exID)); err != nil || string(pt) != `{"token":"s3cr3t"}` {
		t.Fatalf("execution secret options after rewrap: %q %v", pt, err)
	}
	c, _ := st.GetCredential(ctx, id)
	if pt, err := onlyNew.Open(c.SecretData, CredentialAAD(id)); err != nil || string(pt) != `{"password":"x"}` {
		t.Fatalf("credential after rewrap: %q %v", pt, err)
	}
}
