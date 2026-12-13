package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCConfig configures single sign-on (SEC-A3, D-097).
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	// RedirectURL is <public URL>/auth/oidc/callback.
	RedirectURL   string
	Scopes        []string
	UsernameClaim string
	GroupsClaim   string
	DisplayName   string
}

// OIDCIdentity is who an OIDC sign-in proved the user to be.
type OIDCIdentity struct {
	Issuer, Subject string
	Username        string
	Name, Email     string
	// Groups is nil when the provider sent no groups claim, so memberships
	// are left alone, and empty when it sent an empty list.
	Groups []string
}

// oidcStateCookie carries the state, nonce and PKCE verifier of a sign-in
// in progress, signed so it can't be forged.
const oidcStateCookie = "command_control_oidc"

// oidcStateTTL bounds how long a sign-in at the provider may take.
const oidcStateTTL = 10 * time.Minute

// OIDCCallbackPath is where the provider sends the browser back.
const OIDCCallbackPath = "/auth/oidc/callback"

// oidcClient talks to the provider. Discovery happens on first use (and is
// retried after a failure), so a provider that is down doesn't stop the
// server from starting.
type oidcClient struct {
	cfg OIDCConfig
	key []byte // signs the state cookie

	mu       sync.Mutex
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
	// httpClient is used for discovery and token calls (tests swap it).
	httpClient *http.Client
}

type oidcState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"x"`
	Expires  int64  `json:"e"`
}

// ConfigureOIDC turns single sign-on on with cfg, or off with nil. It can
// be called at any time (D-099); an unchanged cfg keeps the discovered
// provider. httpClient may be nil.
func (a *Authenticator) ConfigureOIDC(cfg *OIDCConfig, httpClient *http.Client) {
	if cfg == nil {
		a.oidc.Store(nil)
		return
	}
	if cur := a.oidc.Load(); cur != nil && reflect.DeepEqual(cur.cfg, *cfg) {
		return
	}
	mac := hmac.New(sha256.New, a.codec.key)
	mac.Write([]byte("command-control oidc state v1"))
	if httpClient == nil {
		httpClient = oidcHTTPClient(30 * time.Second)
	}
	a.oidc.Store(&oidcClient{cfg: *cfg, key: mac.Sum(nil), httpClient: httpClient})
}

// OIDCEnabled reports whether single sign-on is configured, and the label
// of its button.
func (a *Authenticator) OIDCEnabled() (bool, string) {
	c := a.oidc.Load()
	if c == nil {
		return false, ""
	}
	return true, c.cfg.DisplayName
}

// oidcHTTPClient builds an HTTP client that caps redirects and blocks HTTPS -> HTTP downgrades.
func oidcHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			for _, prev := range via {
				if prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("refusing redirect from https to non-https URL")
				}
			}
			return nil
		},
	}
}

// CheckOIDCIssuer runs discovery against an issuer, to test settings
// before saving them.
func CheckOIDCIssuer(ctx context.Context, issuer string, httpClient *http.Client) error {
	if httpClient == nil {
		httpClient = oidcHTTPClient(15 * time.Second)
	}
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, httpClient), issuer)
	if err != nil {
		return err
	}
	if p.Endpoint().AuthURL == "" || p.Endpoint().TokenURL == "" {
		return errors.New("the discovery document has no authorization or token endpoint")
	}
	return nil
}

func (c *oidcClient) setup(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.provider != nil {
		return nil
	}
	ctx = oidc.ClientContext(ctx, c.httpClient)
	p, err := oidc.NewProvider(ctx, c.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("reaching the identity provider: %w", err)
	}
	c.provider = p
	c.verifier = p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID})
	c.oauth = &oauth2.Config{
		ClientID: c.cfg.ClientID, ClientSecret: c.cfg.ClientSecret, Endpoint: p.Endpoint(),
		RedirectURL: c.cfg.RedirectURL, Scopes: c.cfg.Scopes,
	}
	return nil
}

func randomString() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *oidcClient) sign(body string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// BeginOIDC starts a sign-in: it sets the state cookie and returns the
// provider URL to redirect to. next is where to go afterwards.
func (a *Authenticator) BeginOIDC(ctx context.Context, w http.ResponseWriter, next string) (string, error) {
	c := a.oidc.Load()
	if c == nil {
		return "", errors.New("single sign-on is not configured")
	}
	if err := c.setup(ctx); err != nil {
		return "", err
	}
	st := oidcState{State: randomString(), Nonce: randomString(), Verifier: oauth2.GenerateVerifier(), Next: next,
		Expires: a.now().Add(oidcStateTTL).Unix()}
	raw, _ := json.Marshal(st)
	body := base64.RawURLEncoding.EncodeToString(raw)
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie, Value: body + "." + c.sign(body), Path: "/auth/oidc", MaxAge: int(oidcStateTTL.Seconds()),
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode,
	})
	return c.oauth.AuthCodeURL(st.State, oidc.Nonce(st.Nonce), oauth2.S256ChallengeOption(st.Verifier)), nil
}

// FinishOIDC completes a sign-in on the callback: it checks the state,
// exchanges the code (with the PKCE verifier) and verifies the ID token.
// It returns the identity and where to go next.
func (a *Authenticator) FinishOIDC(ctx context.Context, w http.ResponseWriter, r *http.Request) (OIDCIdentity, string, error) {
	c := a.oidc.Load()
	if c == nil {
		return OIDCIdentity{}, "", errors.New("single sign-on is not configured")
	}
	http.SetCookie(w, &http.Cookie{Name: oidcStateCookie, Value: "", Path: "/auth/oidc", MaxAge: -1, HttpOnly: true,
		Secure: a.secureCookies, SameSite: http.SameSiteLaxMode})
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		return OIDCIdentity{}, "", fmt.Errorf("the identity provider refused: %s %s", e, q.Get("error_description"))
	}
	st, err := c.readState(r, a.now())
	if err != nil {
		return OIDCIdentity{}, "", err
	}
	if q.Get("state") == "" || !hmac.Equal([]byte(q.Get("state")), []byte(st.State)) {
		return OIDCIdentity{}, "", errors.New("the sign-in response doesn't match this browser's sign-in; start again")
	}
	if err := c.setup(ctx); err != nil {
		return OIDCIdentity{}, "", err
	}
	ctx = oidc.ClientContext(ctx, c.httpClient)
	tok, err := c.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return OIDCIdentity{}, "", fmt.Errorf("exchanging the authorization code: %w%s", err, exchangeHint(err, c.cfg.ClientSecret != ""))
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		return OIDCIdentity{}, "", errors.New("the identity provider returned no ID token")
	}
	idt, err := c.verifier.Verify(ctx, rawID)
	if err != nil {
		return OIDCIdentity{}, "", fmt.Errorf("verifying the ID token: %w", err)
	}
	if !hmac.Equal([]byte(idt.Nonce), []byte(st.Nonce)) {
		return OIDCIdentity{}, "", errors.New("the ID token's nonce doesn't match")
	}
	claims := map[string]any{}
	if err := idt.Claims(&claims); err != nil {
		return OIDCIdentity{}, "", fmt.Errorf("reading the ID token: %w", err)
	}
	// Some providers only put some claims in the userinfo response.
	_, hasUser := claims[c.cfg.UsernameClaim]
	_, hasGroups := claims[c.cfg.GroupsClaim]
	if !hasUser || (c.cfg.GroupsClaim != "" && !hasGroups) {
		if ui, err := c.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil && ui.Subject == idt.Subject {
			extra := map[string]any{}
			if ui.Claims(&extra) == nil {
				for k, v := range extra {
					if _, ok := claims[k]; !ok {
						claims[k] = v
					}
				}
			}
		}
	}
	id := OIDCIdentity{Issuer: idt.Issuer, Subject: idt.Subject}
	id.Username, _ = claims[c.cfg.UsernameClaim].(string)
	id.Name, _ = claims["name"].(string)
	id.Email, _ = claims["email"].(string)
	if id.Username == "" {
		return OIDCIdentity{}, "", fmt.Errorf("the identity provider sent no %q claim to use as the username", c.cfg.UsernameClaim)
	}
	if c.cfg.GroupsClaim != "" {
		switch g := claims[c.cfg.GroupsClaim].(type) {
		case []any:
			id.Groups = []string{}
			for _, v := range g {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					id.Groups = append(id.Groups, strings.TrimSpace(s))
				}
			}
		case string:
			id.Groups = []string{}
			for _, s := range strings.FieldsFunc(g, func(r rune) bool { return r == ',' || r == ' ' }) {
				id.Groups = append(id.Groups, s)
			}
		}
	}
	return id, st.Next, nil
}

func (c *oidcClient) readState(r *http.Request, now time.Time) (oidcState, error) {
	var st oidcState
	ck, err := r.Cookie(oidcStateCookie)
	if err != nil {
		return st, errors.New("the sign-in expired or was started in another browser; start again")
	}
	body, sig, ok := strings.Cut(ck.Value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(c.sign(body))) {
		return st, errors.New("invalid sign-in state; start again")
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(raw, &st) != nil {
		return st, errors.New("invalid sign-in state; start again")
	}
	if now.Unix() > st.Expires {
		return st, errors.New("the sign-in took too long; start again")
	}
	return st, nil
}

// exchangeHint explains the provider refusing the client's credentials,
// the most common setup mistake: it names what to check on the Settings
// page and at the provider.
func exchangeHint(err error, hasSecret bool) string {
	var re *oauth2.RetrieveError
	// ErrorCode is only parsed from a JSON response; some providers label
	// theirs wrongly.
	if !errors.As(err, &re) || (re.ErrorCode != "invalid_client" && !bytes.Contains(re.Body, []byte(`"invalid_client"`))) {
		return ""
	}
	if !hasSecret {
		return ". No client secret is set: if the provider's client is confidential (the usual default, as in " +
			"Authentik and Keycloak), paste its secret on Admin → Settings; if it is public, check the client ID"
	}
	return ". Check that the client ID and secret on Admin → Settings match the provider's client " +
		"(copy the secret again, or regenerate it), and that the client is confidential; for a public client, remove the secret"
}
