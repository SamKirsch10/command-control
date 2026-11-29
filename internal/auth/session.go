package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Session is the content of a signed session cookie. It carries no secrets;
// the signature only prevents forgery. Revocation works through Epoch: a
// session is valid only while it matches the user's current SessionEpoch.
type Session struct {
	UserID string `json:"u"`
	Epoch  int64  `json:"e"`
	// IssuedAt is when this cookie was (re)issued; idle expiry counts from here.
	IssuedAt int64 `json:"i"`
	// AuthTime is when the user logged in; absolute expiry counts from here.
	AuthTime int64 `json:"a"`
}

// ErrInvalidSession means a session cookie is malformed, forged or expired.
var ErrInvalidSession = errors.New("invalid session")

const sessionVersion = "v1"

// SessionCodec signs and verifies session cookies with HMAC-SHA256.
type SessionCodec struct {
	key    []byte
	ttl    time.Duration
	maxAge time.Duration
}

// NewSessionCodec derives a session-signing key from secret. ttl is the idle
// lifetime (sessions are renewed while in use); maxAge is the absolute limit.
func NewSessionCodec(secret []byte, ttl, maxAge time.Duration) (*SessionCodec, error) {
	if len(secret) < 32 {
		return nil, errors.New("session key must be at least 32 bytes")
	}
	if ttl <= 0 || maxAge < ttl {
		return nil, errors.New("session ttl must be positive and no longer than max age")
	}
	// Derive a purpose-specific key so the stored secret can back other MACs later.
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("command-control session " + sessionVersion))
	return &SessionCodec{key: mac.Sum(nil), ttl: ttl, maxAge: maxAge}, nil
}

// TTL is the idle lifetime, used as the cookie Max-Age.
func (c *SessionCodec) TTL() time.Duration { return c.ttl }

// Encode signs s.
func (c *SessionCodec) Encode(s Session) string {
	payload, _ := json.Marshal(s)
	body := sessionVersion + "." + base64.RawURLEncoding.EncodeToString(payload)
	return body + "." + base64.RawURLEncoding.EncodeToString(c.sign(body))
}

// Decode verifies the signature and expiry of a cookie value.
func (c *SessionCodec) Decode(value string, now time.Time) (Session, error) {
	i := strings.LastIndexByte(value, '.')
	if i < 0 {
		return Session{}, ErrInvalidSession
	}
	body, sig := value[:i], value[i+1:]
	want, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(want, c.sign(body)) {
		return Session{}, ErrInvalidSession
	}
	version, payload, ok := strings.Cut(body, ".")
	if !ok || version != sessionVersion {
		return Session{}, ErrInvalidSession
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Session{}, ErrInvalidSession
	}
	var s Session
	if err := json.Unmarshal(raw, &s); err != nil || s.UserID == "" {
		return Session{}, ErrInvalidSession
	}
	issued, authed := time.Unix(s.IssuedAt, 0), time.Unix(s.AuthTime, 0)
	if now.After(issued.Add(c.ttl)) || now.After(authed.Add(c.maxAge)) || issued.After(now.Add(time.Minute)) {
		return Session{}, ErrInvalidSession
	}
	return s, nil
}

// NeedsRenewal reports whether a valid session should be re-issued (sliding
// expiry): after half its idle lifetime, unless the absolute limit is near.
func (c *SessionCodec) NeedsRenewal(s Session, now time.Time) bool {
	return now.After(time.Unix(s.IssuedAt, 0).Add(c.ttl/2)) &&
		now.Before(time.Unix(s.AuthTime, 0).Add(c.maxAge))
}

func (c *SessionCodec) sign(body string) []byte {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(body))
	return mac.Sum(nil)
}
