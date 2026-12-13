package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// SessionCookieName is the cookie holding the signed session.
const SessionCookieName = "command_control_session"

// Principal is the authenticated caller of a request.
type Principal struct {
	User store.User
	// Admin is the effective global admin role: the user's own, or an
	// admin group's.
	Admin bool
	// Method is "session" or "token".
	Method  string
	TokenID string
}

var (
	// ErrBadCredentials means the username or password is wrong, or the user is disabled.
	ErrBadCredentials = errors.New("invalid username or password")
	// ErrRateLimited means too many failed logins from this client or for this user.
	ErrRateLimited = errors.New("too many failed login attempts; try again later")
	// ErrPasswordLoginOff means password sign-in is limited to admins
	// (auth.local_login: false).
	ErrPasswordLoginOff = errors.New("password sign-in is turned off; use single sign-on")
	// ErrInvalidToken means a bearer token was presented but is not valid.
	ErrInvalidToken = errors.New("invalid or expired API token")
)

// Queries is the store access the authenticator needs.
type Queries interface {
	GetUser(ctx context.Context, id string) (store.User, error)
	GetUserByUsername(ctx context.Context, username string) (store.User, error)
	RecordUserLogin(ctx context.Context, id string, at time.Time) error
	GetAPIToken(ctx context.Context, id string) (store.APIToken, error)
	TouchAPIToken(ctx context.Context, id string, at time.Time) error
	IsUserGroupAdmin(ctx context.Context, userID string) (bool, error)
}

// Options configures an Authenticator.
type Options struct {
	SessionKey    []byte
	SessionTTL    time.Duration
	SessionMaxAge time.Duration
	// SecureCookies sets the cookie Secure flag (HTTPS deployments).
	SecureCookies bool
	Logger        *slog.Logger
}

// Authenticator authenticates requests and performs password logins.
type Authenticator struct {
	q             Queries
	codec         *SessionCodec
	secureCookies bool
	limiter       *LoginLimiter
	logger        *slog.Logger
	now           func() time.Time
	dummyHash     string
	// Single sign-on settings change at run time (D-099).
	adminsOnly atomic.Bool
	oidc       atomic.Pointer[oidcClient]
}

// New creates an Authenticator.
func New(q Queries, opts Options) (*Authenticator, error) {
	codec, err := NewSessionCodec(opts.SessionKey, opts.SessionTTL, opts.SessionMaxAge)
	if err != nil {
		return nil, err
	}
	// Verifying unknown usernames against a real hash keeps login timing
	// independent of whether the user exists.
	dummy, err := HashPassword("not-a-real-password")
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Authenticator{
		q:             q,
		codec:         codec,
		secureCookies: opts.SecureCookies,
		limiter:       NewLoginLimiter(10, 10*time.Minute),
		logger:        logger,
		now:           time.Now,
		dummyHash:     dummy,
	}, nil
}

// PasswordsForAdminsOnly reports whether password sign-in is limited to
// global admins, because everyone else uses single sign-on.
func (a *Authenticator) PasswordsForAdminsOnly() bool { return a.adminsOnly.Load() }

// SetPasswordsForAdminsOnly limits password sign-in to global admins
// (break-glass), or lifts the limit.
func (a *Authenticator) SetPasswordsForAdminsOnly(on bool) { a.adminsOnly.Store(on) }

// NormalizeUsername lowercases and trims a username; usernames are case-insensitive.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Login verifies a username and password. clientIP feeds the rate limiter.
func (a *Authenticator) Login(ctx context.Context, username, password, clientIP string) (store.User, error) {
	username = NormalizeUsername(username)
	now := a.now()
	ipKey, userKey := "ip:"+clientIP, "user:"+username
	if a.limiter.Blocked(now, ipKey, userKey) {
		return store.User{}, ErrRateLimited
	}

	u, err := a.q.GetUserByUsername(ctx, username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.User{}, err
	}
	hash := a.dummyHash
	if err == nil && u.PasswordHash != "" {
		hash = u.PasswordHash
	}
	ok, verr := VerifyPassword(hash, password)
	if verr != nil {
		a.logger.Error("stored password hash is malformed", "user", username, "error", verr)
	}
	if err != nil || !ok || u.PasswordHash == "" || u.Disabled {
		a.limiter.Fail(now, ipKey, userKey)
		return store.User{}, ErrBadCredentials
	}

	if a.adminsOnly.Load() && !u.IsAdmin {
		a.limiter.Fail(now, ipKey, userKey)
		return store.User{}, ErrPasswordLoginOff
	}
	a.limiter.Reset(userKey)
	if err := a.q.RecordUserLogin(ctx, u.ID, store.Now()); err != nil {
		a.logger.Warn("recording login time", "user", username, "error", err)
	}
	return u, nil
}

// SessionCookie starts a new session for u.
func (a *Authenticator) SessionCookie(u store.User) *http.Cookie {
	now := a.now().Unix()
	return a.cookie(Session{UserID: u.ID, Epoch: u.SessionEpoch, IssuedAt: now, AuthTime: now})
}

// RenewedSessionCookie re-issues the caller's session for u, keeping the
// original login time. Use it after u.SessionEpoch changed (password change)
// so the current session stays valid while all others are revoked.
func (a *Authenticator) RenewedSessionCookie(r *http.Request, u store.User) *http.Cookie {
	s := Session{UserID: u.ID, Epoch: u.SessionEpoch, IssuedAt: a.now().Unix(), AuthTime: a.now().Unix()}
	if c, err := r.Cookie(SessionCookieName); err == nil {
		if old, err := a.codec.Decode(c.Value, a.now()); err == nil && old.UserID == u.ID {
			s.AuthTime = old.AuthTime
		}
	}
	return a.cookie(s)
}

// ClearSessionCookie expires the session cookie.
func (a *Authenticator) ClearSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name: SessionCookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode,
	}
}

func (a *Authenticator) cookie(s Session) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    a.codec.Encode(s),
		Path:     "/",
		MaxAge:   int(a.codec.TTL().Seconds()),
		HttpOnly: true,
		Secure:   a.secureCookies,
		SameSite: http.SameSiteLaxMode,
	}
}

// Authenticate resolves the request's principal. It returns a nil principal
// for anonymous requests, and a cookie to set when the session was renewed
// or should be cleared. A bearer token takes precedence over the cookie.
func (a *Authenticator) Authenticate(r *http.Request) (*Principal, *http.Cookie, error) {
	ctx := r.Context()
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, token, _ := strings.Cut(h, " ")
		if !strings.EqualFold(scheme, "Bearer") {
			return nil, nil, ErrInvalidToken
		}
		p, err := a.authenticateToken(ctx, strings.TrimSpace(token))
		return p, nil, err
	}

	c, err := r.Cookie(SessionCookieName)
	if err != nil {
		return nil, nil, nil
	}
	now := a.now()
	s, err := a.codec.Decode(c.Value, now)
	if err != nil {
		return nil, a.ClearSessionCookie(), nil
	}
	u, err := a.q.GetUser(ctx, s.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, a.ClearSessionCookie(), nil
	}
	if err != nil {
		return nil, nil, err
	}
	if u.Disabled || u.SessionEpoch != s.Epoch {
		return nil, a.ClearSessionCookie(), nil
	}
	var renewed *http.Cookie
	if a.codec.NeedsRenewal(s, now) {
		s.IssuedAt = now.Unix()
		renewed = a.cookie(s)
	}
	p, err := a.principal(ctx, u, "session", "")
	return p, renewed, err
}

// principal builds the principal for u, with its effective admin role.
func (a *Authenticator) principal(ctx context.Context, u store.User, method, tokenID string) (*Principal, error) {
	p := &Principal{User: u, Admin: u.IsAdmin, Method: method, TokenID: tokenID}
	if !p.Admin {
		ok, err := a.q.IsUserGroupAdmin(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		p.Admin = ok
	}
	return p, nil
}

func (a *Authenticator) authenticateToken(ctx context.Context, token string) (*Principal, error) {
	id, secret, ok := ParseToken(token)
	if !ok {
		return nil, ErrInvalidToken
	}
	t, err := a.q.GetAPIToken(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	now := a.now()
	if !SecretMatches(secret, t.SecretHash) || (t.ExpiresAt != nil && now.After(*t.ExpiresAt)) {
		return nil, ErrInvalidToken
	}
	u, err := a.q.GetUser(ctx, t.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, ErrInvalidToken
	}
	// Record usage at most once a minute to avoid a write per request.
	if t.LastUsedAt == nil || now.Sub(*t.LastUsedAt) > time.Minute {
		if err := a.q.TouchAPIToken(ctx, t.ID, now); err != nil {
			a.logger.Warn("recording API token use", "token", t.ID, "error", err)
		}
	}
	return a.principal(ctx, u, "token", t.ID)
}

type ctxKey struct{}

type ipKey struct{}

// RequestIP is the client address of the request ctx belongs to, or "".
func RequestIP(ctx context.Context) string {
	ip, _ := ctx.Value(ipKey{}).(string)
	return ip
}

// WithRequestIP records a client address, for code outside the middleware.
func WithRequestIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ipKey{}, ip)
}

type authResult struct {
	principal *Principal
	err       error
}

// Middleware authenticates every request and stores the result in the
// context. It never rejects a request: the API and UI layers decide what
// anonymous or failed authentication means for them.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, cookie, err := a.Authenticate(r)
		if cookie != nil {
			http.SetCookie(w, cookie)
		}
		if err != nil && !errors.Is(err, ErrInvalidToken) {
			a.logger.Error("authenticating request", "error", err)
		}
		ctx := context.WithValue(r.Context(), ipKey{}, ClientIP(r))
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, ctxKey{}, authResult{p, err})))
	})
}

// WithPrincipal returns a context carrying p, for callers outside HTTP
// (CLI admin commands, tests).
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, authResult{principal: p})
}

// FromContext returns the request's principal (nil if anonymous) and any
// authentication error, such as an invalid bearer token.
func FromContext(ctx context.Context) (*Principal, error) {
	res, _ := ctx.Value(ctxKey{}).(authResult)
	return res.principal, res.err
}

// ClientIP is the request's remote IP. Proxy headers are not trusted.
func ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// SessionKeySetting is where a generated session key is stored.
const SessionKeySetting = "auth.session_key"

// LoadSessionKey returns the session signing key: the configured base64 key,
// or one generated once and stored in the database, sealed with the master
// key, so all replicas share it. A plaintext key stored by an older version
// is sealed in place.
func LoadSessionKey(ctx context.Context, st store.SettingQueries, keyring *secrets.Keyring, configured string) ([]byte, error) {
	if configured != "" {
		key, err := decodeKey(configured)
		if err != nil {
			return nil, fmt.Errorf("auth.session_key: %w", err)
		}
		return key, nil
	}
	aad := secrets.SettingAAD(SessionKeySetting)
	s, err := st.GetSetting(ctx, SessionKeySetting)
	if errors.Is(err, store.ErrNotFound) {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		sealed, err := keyring.Seal([]byte(base64.StdEncoding.EncodeToString(key)), aad)
		if err != nil {
			return nil, err
		}
		s, err = st.CreateSetting(ctx, SessionKeySetting, sealed)
		if errors.Is(err, store.ErrConflict) {
			// Another replica created it first; use theirs.
			s, err = st.GetSetting(ctx, SessionKeySetting)
		}
		if err != nil {
			return nil, fmt.Errorf("store session key: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("load session key: %w", err)
	}

	if !secrets.IsSealed(s.Value) {
		key, err := decodeKey(s.Value)
		if err != nil {
			return nil, fmt.Errorf("stored session key: %w", err)
		}
		sealed, err := keyring.Seal([]byte(s.Value), aad)
		if err != nil {
			return nil, err
		}
		if _, err := st.PutSetting(ctx, SessionKeySetting, sealed); err != nil {
			return nil, fmt.Errorf("seal stored session key: %w", err)
		}
		return key, nil
	}
	pt, err := keyring.Open(s.Value, aad)
	if err != nil {
		return nil, fmt.Errorf("stored session key: %w", err)
	}
	return decodeKey(string(pt))
}

func decodeKey(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if key, err = base64.RawURLEncoding.DecodeString(s); err != nil {
			return nil, errors.New("must be base64")
		}
	}
	if len(key) < 32 {
		return nil, fmt.Errorf("must decode to at least 32 bytes, got %d", len(key))
	}
	return key, nil
}

// BootstrapAdminUsername is the initial admin account's username.
const BootstrapAdminUsername = "admin"

// BootstrapAdmin creates the initial admin if no users exist. If password is
// empty, a random one is generated and returned so the caller can show it once.
// created is false when users already exist (including when another replica
// bootstrapped concurrently).
func BootstrapAdmin(ctx context.Context, st store.UserQueries, password string) (generated string, created bool, err error) {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return "", false, err
	}
	if password == "" {
		if password, err = GeneratePassword(24); err != nil {
			return "", false, err
		}
		generated = password
	} else if err := ValidatePassword(password); err != nil {
		return "", false, fmt.Errorf("auth.bootstrap_admin_password: %w", err)
	}
	hash, err := HashPassword(password)
	if err != nil {
		return "", false, err
	}
	_, err = st.CreateUser(ctx, store.NewUser{
		Username: BootstrapAdminUsername, DisplayName: "Administrator", PasswordHash: hash, IsAdmin: true,
	})
	if errors.Is(err, store.ErrConflict) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return generated, true, nil
}
