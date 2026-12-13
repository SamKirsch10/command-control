package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/store/sqlite"
)

func init() { UseFastHashingForTests() }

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

var testKey = []byte("0123456789abcdef0123456789abcdef")

func newAuthenticator(t *testing.T, s store.Store) *Authenticator {
	t.Helper()
	a, err := New(s, Options{SessionKey: testKey, SessionTTL: time.Hour, SessionMaxAge: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func createUser(t *testing.T, s store.Store, username, password string) store.User {
	t.Helper()
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(context.Background(), store.NewUser{Username: username, PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestPasswordHashing(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=64,t=1,p=1$") {
		t.Fatalf("unexpected hash format %q", hash)
	}
	if ok, err := VerifyPassword(hash, "correct horse battery"); err != nil || !ok {
		t.Fatalf("verify correct: %v %v", ok, err)
	}
	if ok, err := VerifyPassword(hash, "wrong"); ok || err != nil {
		t.Fatalf("wrong password verified: %v %v", ok, err)
	}
	if ok, err := VerifyPassword(hash, strings.Repeat("a", MaxPasswordLength+1)); ok || err != nil {
		t.Fatalf("overlong password verified: %v %v", ok, err)
	}
	if ok, err := VerifyPassword("", "x"); ok || err != nil {
		t.Fatal("empty hash must never verify")
	}
	if _, err := VerifyPassword("$bcrypt$nope", "x"); err == nil {
		t.Fatal("malformed hash should error")
	}
	// Hashes made with other parameters still verify (parameters are read from the hash).
	saved := params
	params = hashParams{memoryKiB: 128, time: 2, threads: 2, saltLen: 8, keyLen: 16}
	other, _ := HashPassword("pw-with-other-params")
	params = saved
	if ok, _ := VerifyPassword(other, "pw-with-other-params"); !ok {
		t.Fatal("hash with different params did not verify")
	}

	if err := ValidatePassword("short"); err == nil {
		t.Error("short password accepted")
	}
	if err := ValidatePassword(strings.Repeat("x", 257)); err == nil {
		t.Error("overlong password accepted")
	}
	if err := ValidatePassword("twelve chars"); err != nil {
		t.Errorf("valid password rejected: %v", err)
	}
	pw, _ := GeneratePassword(24)
	if len(pw) != 24 || strings.ContainsAny(pw, "0O1lI") {
		t.Errorf("GeneratePassword = %q", pw)
	}
}

func TestTokens(t *testing.T) {
	g, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(g.Token, TokenPrefix+g.ID+"_") {
		t.Fatalf("token %q does not embed id %q", g.Token, g.ID)
	}
	id, secret, ok := ParseToken(g.Token)
	if !ok || id != g.ID || !SecretMatches(secret, g.SecretHash) {
		t.Fatalf("ParseToken = %q %q %v", id, secret, ok)
	}
	if SecretMatches(secret+"x", g.SecretHash) {
		t.Fatal("altered secret matched")
	}
	for _, bad := range []string{"", "cmdctl_", "ghp_abc", TokenPrefix + "short_secret", TokenPrefix + g.ID} {
		if _, _, ok := ParseToken(bad); ok {
			t.Errorf("ParseToken(%q) accepted", bad)
		}
	}
}

func TestSessionCodec(t *testing.T) {
	c, err := NewSessionCodec(testKey, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	s := Session{UserID: "u1", Epoch: 3, IssuedAt: now.Unix(), AuthTime: now.Unix()}
	v := c.Encode(s)

	got, err := c.Decode(v, now.Add(time.Minute))
	if err != nil || got != s {
		t.Fatalf("Decode = %+v, %v", got, err)
	}
	if c.NeedsRenewal(s, now.Add(10*time.Minute)) {
		t.Error("renewal too early")
	}
	if !c.NeedsRenewal(s, now.Add(31*time.Minute)) {
		t.Error("no renewal after half the ttl")
	}

	invalid := map[string]string{
		"tampered payload": strings.Replace(v, v[3:8], "AAAAA", 1),
		"tampered sig":     v[:len(v)-2] + "AA",
		"no signature":     "v1.abc",
		"garbage":          "nonsense",
	}
	for name, val := range invalid {
		if _, err := c.Decode(val, now); !errors.Is(err, ErrInvalidSession) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := c.Decode(v, now.Add(61*time.Minute)); err == nil {
		t.Error("idle-expired session accepted")
	}
	renewed := Session{UserID: "u1", IssuedAt: now.Add(23*time.Hour + 30*time.Minute).Unix(), AuthTime: now.Unix()}
	if _, err := c.Decode(c.Encode(renewed), now.Add(24*time.Hour+time.Minute)); err == nil {
		t.Error("session past max age accepted")
	}

	other, _ := NewSessionCodec([]byte("another-key-another-key-another-key"), time.Hour, 24*time.Hour)
	if _, err := other.Decode(v, now); err == nil {
		t.Error("session signed with another key accepted")
	}
	if _, err := NewSessionCodec([]byte("short"), time.Hour, time.Hour); err == nil {
		t.Error("short key accepted")
	}
}

func TestRBACMatrix(t *testing.T) {
	// Spot checks against the D-041 matrix in sdd/security.md.
	cases := []struct {
		role string
		perm Permission
		want bool
	}{
		{store.RoleViewer, PermProjectView, true},
		{store.RoleViewer, PermExecutionRun, false},
		{store.RoleOperator, PermExecutionRun, true},
		{store.RoleOperator, PermAdhocRun, false},
		{store.RoleOperator, PermCredentialUse, false},
		{store.RoleEditor, PermAdhocRun, true},
		{store.RoleEditor, PermJobEdit, true},
		{store.RoleEditor, PermCredentialManage, false},
		{store.RoleEditor, PermRoleBindingsManage, false},
		{store.RoleProjectAdmin, PermCredentialManage, true},
		{store.RoleProjectAdmin, PermHostKeyAccept, true},
		{store.RoleProjectAdmin, PermRoleBindingsManage, true},
		{"superuser", PermProjectView, false},
	}
	for _, c := range cases {
		if got := RoleAllows(c.role, c.perm); got != c.want {
			t.Errorf("RoleAllows(%s, %s) = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
	for _, r := range Roles {
		if !ValidRole(r) || !RoleAllows(r, PermProjectView) {
			t.Errorf("role %s must be valid and able to view", r)
		}
	}
}

func TestLoginLimiter(t *testing.T) {
	l := NewLoginLimiter(3, time.Minute)
	now := time.Now()
	for i := 0; i < 3; i++ {
		if l.Blocked(now, "ip:1") {
			t.Fatalf("blocked after %d failures", i)
		}
		l.Fail(now, "ip:1")
	}
	if !l.Blocked(now, "ip:1") || !l.Blocked(now, "ip:2", "ip:1") {
		t.Fatal("not blocked after max failures")
	}
	if l.Blocked(now.Add(time.Minute), "ip:1") {
		t.Fatal("still blocked after window")
	}
	l.Fail(now, "user:a")
	l.Reset("user:a")
	if l.Blocked(now, "user:a") {
		t.Fatal("reset did not clear")
	}
}

func TestLogin(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	ctx := context.Background()
	alice := createUser(t, s, "alice", "alice-password-1")

	u, err := a.Login(ctx, "  Alice ", "alice-password-1", "10.0.0.1")
	if err != nil || u.ID != alice.ID {
		t.Fatalf("Login = %+v, %v", u, err)
	}
	if got, _ := s.GetUser(ctx, alice.ID); got.LastLoginAt == nil {
		t.Error("last login not recorded")
	}
	if _, err := a.Login(ctx, "alice", "wrong-password", "10.0.0.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := a.Login(ctx, "nobody", "whatever-password", "10.0.0.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("unknown user: %v", err)
	}

	alice.Disabled = true
	if _, err := s.UpdateUser(ctx, alice); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Login(ctx, "alice", "alice-password-1", "10.0.0.2"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("disabled user: %v", err)
	}

	createUser(t, s, "bob", "bob-password-123")
	for i := 0; i < 10; i++ {
		_, _ = a.Login(ctx, "bob", "wrong", "10.0.0.3")
	}
	if _, err := a.Login(ctx, "bob", "bob-password-123", "10.0.0.4"); !errors.Is(err, ErrRateLimited) {
		t.Errorf("after 10 failures for user: %v", err)
	}
}

func request(cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func TestSessionAuthentication(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	ctx := context.Background()
	u := createUser(t, s, "alice", "alice-password-1")

	cookie := a.SessionCookie(u)
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 3600 {
		t.Fatalf("cookie attributes: %+v", cookie)
	}
	p, set, err := a.Authenticate(request(cookie))
	if err != nil || p == nil || p.User.ID != u.ID || p.Method != "session" || set != nil {
		t.Fatalf("Authenticate = %+v %+v %v", p, set, err)
	}

	// Anonymous.
	if p, set, err := a.Authenticate(request()); p != nil || set != nil || err != nil {
		t.Fatalf("anonymous = %+v %+v %v", p, set, err)
	}
	// Garbage cookie is cleared.
	if p, set, _ := a.Authenticate(request(&http.Cookie{Name: SessionCookieName, Value: "junk"})); p != nil || set == nil || set.MaxAge >= 0 {
		t.Fatalf("garbage cookie = %+v %+v", p, set)
	}

	// Sliding renewal after half the TTL.
	a.now = func() time.Time { return time.Now().Add(31 * time.Minute) }
	_, set, _ = a.Authenticate(request(cookie))
	if set == nil || set.Value == cookie.Value {
		t.Fatal("session not renewed")
	}
	a.now = time.Now

	// Bumping the epoch revokes the session.
	if _, err := s.BumpSessionEpoch(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if p, set, _ := a.Authenticate(request(cookie)); p != nil || set == nil {
		t.Fatalf("revoked session still valid: %+v", p)
	}

	// The renewed cookie after a password change keeps working.
	u, _ = s.GetUser(ctx, u.ID)
	fresh := a.RenewedSessionCookie(request(cookie), u)
	if p, _, _ := a.Authenticate(request(fresh)); p == nil {
		t.Fatal("renewed cookie rejected")
	}

	// Deleted users' sessions are cleared.
	if err := s.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if p, set, _ := a.Authenticate(request(fresh)); p != nil || set == nil {
		t.Fatal("deleted user's session accepted")
	}
}

func TestTokenAuthentication(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	ctx := context.Background()
	u := createUser(t, s, "ci", "ci-password-1234")

	g, _ := GenerateToken()
	if _, err := s.CreateAPIToken(ctx, store.NewAPIToken{ID: g.ID, UserID: u.ID, Name: "ci", SecretHash: g.SecretHash}); err != nil {
		t.Fatal(err)
	}
	bearer := func(tok string) *http.Request {
		r := request()
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}

	p, _, err := a.Authenticate(bearer(g.Token))
	if err != nil || p == nil || p.Method != "token" || p.TokenID != g.ID {
		t.Fatalf("token auth = %+v, %v", p, err)
	}
	if tok, _ := s.GetAPIToken(ctx, g.ID); tok.LastUsedAt == nil {
		t.Error("last used not recorded")
	}

	id, secret, _ := ParseToken(g.Token)
	for name, tok := range map[string]string{
		"wrong secret": TokenPrefix + id + "_" + secret + "x",
		"unknown id":   TokenPrefix + store.NewID() + "_" + secret,
		"not a token":  "hunter2",
	} {
		if p, _, err := a.Authenticate(bearer(tok)); p != nil || !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
	r := request()
	r.Header.Set("Authorization", "Basic abc")
	if _, _, err := a.Authenticate(r); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("basic auth: %v", err)
	}

	past := time.Now().Add(-time.Hour)
	g2, _ := GenerateToken()
	if _, err := s.CreateAPIToken(ctx, store.NewAPIToken{ID: g2.ID, UserID: u.ID, Name: "old", SecretHash: g2.SecretHash, ExpiresAt: &past}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Authenticate(bearer(g2.Token)); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("expired token: %v", err)
	}

	u.Disabled = true
	if _, err := s.UpdateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Authenticate(bearer(g.Token)); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("disabled user's token: %v", err)
	}
}

func TestMiddleware(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	u := createUser(t, s, "alice", "alice-password-1")

	var got *Principal
	h := a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = FromContext(r.Context())
	}))
	h.ServeHTTP(httptest.NewRecorder(), request(a.SessionCookie(u)))
	if got == nil || got.User.Username != "alice" {
		t.Fatalf("principal = %+v", got)
	}
	h.ServeHTTP(httptest.NewRecorder(), request())
	if got != nil {
		t.Fatalf("anonymous principal = %+v", got)
	}
}

func TestLoadSessionKey(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	ring := secrets.EphemeralKeyring()
	k1, err := LoadSessionKey(ctx, s, ring, "")
	if err != nil || len(k1) != 32 {
		t.Fatalf("generated key = %d bytes, %v", len(k1), err)
	}
	stored, _ := s.GetSetting(ctx, SessionKeySetting)
	if !secrets.IsSealed(stored.Value) {
		t.Fatalf("session key stored unsealed: %q", stored.Value)
	}
	k2, _ := LoadSessionKey(ctx, s, ring, "")
	if string(k1) != string(k2) {
		t.Fatal("generated key not stable across loads")
	}
	if _, err := LoadSessionKey(ctx, s, secrets.EphemeralKeyring(), ""); err == nil {
		t.Fatal("session key opened with the wrong master key")
	}
	configured := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64 of 32 bytes
	if k, err := LoadSessionKey(ctx, s, ring, configured); err != nil || string(k) != string(testKey) {
		t.Fatalf("configured key = %q, %v", k, err)
	}
	if _, err := LoadSessionKey(ctx, s, ring, "c2hvcnQ="); err == nil {
		t.Fatal("short configured key accepted")
	}
}

func TestLoadSessionKeySealsLegacyPlaintext(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	ring := secrets.EphemeralKeyring()
	legacy := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // as stored by milestone 2
	if _, err := s.PutSetting(ctx, SessionKeySetting, legacy); err != nil {
		t.Fatal(err)
	}
	k, err := LoadSessionKey(ctx, s, ring, "")
	if err != nil || string(k) != string(testKey) {
		t.Fatalf("legacy key = %q, %v", k, err)
	}
	stored, _ := s.GetSetting(ctx, SessionKeySetting)
	if !secrets.IsSealed(stored.Value) {
		t.Fatal("legacy plaintext key was not sealed")
	}
	if k, _ := LoadSessionKey(ctx, s, ring, ""); string(k) != string(testKey) {
		t.Fatal("sealed legacy key changed value")
	}
}

func TestBootstrapAdmin(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()

	pw, created, err := BootstrapAdmin(ctx, s, "")
	if err != nil || !created || len(pw) != 24 {
		t.Fatalf("BootstrapAdmin = %q %v %v", pw, created, err)
	}
	admin, err := s.GetUserByUsername(ctx, BootstrapAdminUsername)
	if err != nil || !admin.IsAdmin {
		t.Fatalf("admin = %+v, %v", admin, err)
	}
	if ok, _ := VerifyPassword(admin.PasswordHash, pw); !ok {
		t.Fatal("generated password does not verify")
	}
	if pw, created, err := BootstrapAdmin(ctx, s, ""); pw != "" || created || err != nil {
		t.Fatalf("second bootstrap = %q %v %v", pw, created, err)
	}

	s2 := newStore(t)
	if pw, created, err := BootstrapAdmin(ctx, s2, "configured-password"); pw != "" || !created || err != nil {
		t.Fatalf("configured bootstrap = %q %v %v", pw, created, err)
	}
	if _, _, err := BootstrapAdmin(ctx, newStore(t), "short"); err == nil {
		t.Fatal("weak configured password accepted")
	}
}

func TestPasswordsForAdminsOnly(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	a := newAuthenticator(t, s)
	a.SetPasswordsForAdminsOnly(true)
	createUser(t, s, "alice", "alice-password-1")
	root := createUser(t, s, "root", "root-password-1")
	root.IsAdmin = true
	if _, err := s.UpdateUser(ctx, root); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Login(ctx, "alice", "alice-password-1", "10.0.0.1"); !errors.Is(err, ErrPasswordLoginOff) {
		t.Fatalf("non-admin: %v", err)
	}
	// A wrong password still just fails, without saying more.
	if _, err := a.Login(ctx, "alice", "wrong-password", "10.0.0.1"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := a.Login(ctx, "root", "root-password-1", "10.0.0.1"); err != nil {
		t.Fatalf("break-glass admin: %v", err)
	}
	// Non-admin attempts with the right password under adminsOnly must still
	// feed the rate limiter and must not reset it (alice already had 2 prior failures).
	for range 8 {
		if _, err := a.Login(ctx, "alice", "alice-password-1", "10.0.0.2"); !errors.Is(err, ErrPasswordLoginOff) {
			t.Fatalf("expected ErrPasswordLoginOff, got %v", err)
		}
	}
	if _, err := a.Login(ctx, "alice", "alice-password-1", "10.0.0.2"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited after 10 attempts, got %v", err)
	}
}

func TestLoginLimiterCapAndSweep(t *testing.T) {
	l := NewLoginLimiter(5, 10*time.Minute)
	now := time.Now()
	for i := range maxLimitEntries + 100 {
		l.Fail(now, fmt.Sprintf("ip:%d", i))
	}
	if len(l.entries) != maxLimitEntries {
		t.Fatalf("entries = %d, want cap %d", len(l.entries), maxLimitEntries)
	}
	// Sweep is throttled to once per minute even when >10,000 entries exist.
	l.lastSweep = now
	later := now.Add(11 * time.Minute)
	l.Fail(now.Add(30*time.Second), "ip:0")
	if !l.lastSweep.Equal(now) {
		t.Fatalf("swept too early: %v", l.lastSweep)
	}
	l.Fail(later, "ip:new")
	if !l.lastSweep.Equal(later) {
		t.Fatalf("expected sweep at %v, got %v", later, l.lastSweep)
	}
	if len(l.entries) != 1 {
		t.Fatalf("entries after sweep = %d, want 1", len(l.entries))
	}
}

func TestOIDCHTTPClientRedirects(t *testing.T) {
	c := oidcHTTPClient(time.Second)
	httpsURL, _ := url.Parse("https://idp.example.com/.well-known/openid-configuration")
	httpURL, _ := url.Parse("http://169.254.169.254/latest/meta-data/")
	httpsNext, _ := url.Parse("https://idp.example.com/v2/.well-known/openid-configuration")

	// HTTPS -> HTTP downgrade is rejected.
	err := c.CheckRedirect(&http.Request{URL: httpURL}, []*http.Request{{URL: httpsURL}})
	if err == nil || !strings.Contains(err.Error(), "non-https") {
		t.Fatalf("expected https->http rejection, got %v", err)
	}
	// HTTPS -> HTTPS within 5 hops is allowed.
	if err := c.CheckRedirect(&http.Request{URL: httpsNext}, []*http.Request{{URL: httpsURL}}); err != nil {
		t.Fatalf("valid redirect rejected: %v", err)
	}
	// >5 redirects are rejected.
	via := make([]*http.Request, 5)
	for i := range via {
		via[i] = &http.Request{URL: httpsURL}
	}
	if err := c.CheckRedirect(&http.Request{URL: httpsNext}, via); err == nil {
		t.Fatal("expected >5 redirects to be rejected")
	}
}

func TestGroupAdminPrincipal(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	ctx := context.Background()
	alice := createUser(t, s, "alice", "alice-password-1")
	req := httptest.NewRequest("GET", "/", nil)
	req.AddCookie(a.SessionCookie(alice))
	if p, _, err := a.Authenticate(req); err != nil || p.Admin {
		t.Fatalf("before: %+v %v", p, err)
	}
	g, _ := s.CreateGroup(ctx, store.NewGroup{Name: "admins", Source: store.GroupLocal, IsAdmin: true})
	if err := s.AddGroupMember(ctx, g.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	if p, _, err := a.Authenticate(req); err != nil || !p.Admin || p.User.IsAdmin {
		t.Fatalf("after joining an admin group: %+v %v", p, err)
	}
}

type missingUserQueries struct{ store.Store }

func (missingUserQueries) GetUser(context.Context, string) (store.User, error) {
	return store.User{}, store.ErrNotFound
}

func TestAuthenticateTokenClockAndMissingUser(t *testing.T) {
	s := newStore(t)
	a := newAuthenticator(t, s)
	ctx := context.Background()
	alice := createUser(t, s, "alice", "alice-password-1")
	g, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAPIToken(ctx, store.NewAPIToken{ID: g.ID, UserID: alice.ID, Name: "ci", SecretHash: g.SecretHash}); err != nil {
		t.Fatal(err)
	}

	fixed := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return fixed }
	if _, err := a.authenticateToken(ctx, g.Token); err != nil {
		t.Fatalf("authenticateToken: %v", err)
	}
	tok, err := s.GetAPIToken(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tok.LastUsedAt == nil || !tok.LastUsedAt.Equal(fixed) {
		t.Fatalf("LastUsedAt = %v, want %v", tok.LastUsedAt, fixed)
	}

	a2 := newAuthenticator(t, missingUserQueries{s})
	if _, err := a2.authenticateToken(ctx, g.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("missing user error = %v, want ErrInvalidToken", err)
	}
}
