package service

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/secrets"
	"github.com/samkirsch10/command-control/internal/store"
)

// SSOSettings configure single sign-on (D-097, D-099). They are stored
// sealed in the settings table, because they include the client secret.
type SSOSettings struct {
	Enabled       bool     `json:"enabled"`
	Issuer        string   `json:"issuer"`
	ClientID      string   `json:"client_id"`
	ClientSecret  string   `json:"client_secret"`
	DisplayName   string   `json:"display_name"`
	Scopes        []string `json:"scopes"`
	UsernameClaim string   `json:"username_claim"`
	GroupsClaim   string   `json:"groups_claim"`
	// LocalLogin allows password sign-in for everyone; false keeps it for
	// global admins only.
	LocalLogin bool `json:"local_login"`
}

// DefaultSSOSettings are the settings before an admin saves any.
func DefaultSSOSettings() SSOSettings {
	return SSOSettings{DisplayName: "single sign-on", Scopes: []string{"openid", "profile", "email"},
		UsernameClaim: "preferred_username", GroupsClaim: "groups", LocalLogin: true}
}

// SSOInput changes the settings. A nil ClientSecret keeps the stored one.
type SSOInput struct {
	SSOSettings
	ClientSecret *string
	// ReplaceSecret means ClientSecret is a new secret, so it can't be
	// empty (removing one sets ClientSecret to "" without it).
	ReplaceSecret bool
}

// SSOView is the settings without the secret.
type SSOView struct {
	SSOSettings
	ClientSecretSet bool
	// RedirectURL is what to register with the provider ("" without a
	// public URL).
	RedirectURL string
}

// UseSSO connects single sign-on settings to the authenticator. publicURL
// is http.public_url, which the redirect URL is built from.
func (s *Service) UseSSO(publicURL string, authn *auth.Authenticator) {
	s.publicURL, s.authn = strings.TrimRight(publicURL, "/"), authn
}

// LoadSSO reads the stored settings, or the defaults.
func (s *Service) LoadSSO(ctx context.Context) (SSOSettings, error) {
	set, err := s.store.GetSetting(ctx, secrets.SSOSetting)
	if errors.Is(err, store.ErrNotFound) {
		return DefaultSSOSettings(), nil
	}
	if err != nil {
		return SSOSettings{}, err
	}
	raw, err := s.keyring.Open(set.Value, secrets.SettingAAD(secrets.SSOSetting))
	if err != nil {
		return SSOSettings{}, err
	}
	out := DefaultSSOSettings()
	if err := json.Unmarshal(raw, &out); err != nil {
		return SSOSettings{}, err
	}
	return out, nil
}

// ReloadSSO applies the stored settings to the authenticator. Servers call
// it at start and periodically, so a change made on one server reaches the
// others.
func (s *Service) ReloadSSO(ctx context.Context) error {
	if s.authn == nil {
		return nil
	}
	set, err := s.LoadSSO(ctx)
	if err != nil {
		return err
	}
	s.applySSO(set)
	return nil
}

func (s *Service) applySSO(set SSOSettings) {
	if !set.Enabled || s.publicURL == "" {
		s.authn.ConfigureOIDC(nil, nil)
		s.authn.SetPasswordsForAdminsOnly(false)
		return
	}
	s.authn.ConfigureOIDC(&auth.OIDCConfig{
		Issuer: set.Issuer, ClientID: set.ClientID, ClientSecret: set.ClientSecret, Scopes: set.Scopes,
		RedirectURL: s.publicURL + auth.OIDCCallbackPath, UsernameClaim: set.UsernameClaim, GroupsClaim: set.GroupsClaim,
		DisplayName: set.DisplayName,
	}, s.oidcHTTP)
	s.authn.SetPasswordsForAdminsOnly(!set.LocalLogin)
}

func (s *Service) ssoView(set SSOSettings) SSOView {
	v := SSOView{SSOSettings: set, ClientSecretSet: set.ClientSecret != ""}
	v.ClientSecret = ""
	if s.publicURL != "" {
		v.RedirectURL = s.publicURL + auth.OIDCCallbackPath
	}
	return v
}

// GetSSO returns the single sign-on settings (admin).
func (s *Service) GetSSO(ctx context.Context) (SSOView, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return SSOView{}, err
	}
	set, err := s.LoadSSO(ctx)
	if err != nil {
		return SSOView{}, err
	}
	return s.ssoView(set), nil
}

// issuerAllowed requires https, except for providers on this machine
// (local development and tests).
func issuerAllowed(issuer string) bool {
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Scheme == "http" && (host == "localhost" || (ip != nil && ip.IsLoopback()))
}

// normalizeSSO validates input merged with the stored secret.
func (s *Service) normalizeSSO(ctx context.Context, in SSOInput) (SSOSettings, error) {
	cur, err := s.LoadSSO(ctx)
	if err != nil {
		return SSOSettings{}, err
	}
	set := in.SSOSettings
	set.ClientSecret = cur.ClientSecret
	if in.ClientSecret != nil {
		set.ClientSecret = strings.TrimSpace(*in.ClientSecret)
	}
	set.Issuer = strings.TrimSpace(set.Issuer)
	set.ClientID = strings.TrimSpace(set.ClientID)
	set.DisplayName = strings.TrimSpace(set.DisplayName)
	if set.DisplayName == "" {
		set.DisplayName = "single sign-on"
	}
	set.UsernameClaim = strings.TrimSpace(set.UsernameClaim)
	set.GroupsClaim = strings.TrimSpace(set.GroupsClaim)
	var scopes []string
	for _, sc := range set.Scopes {
		for _, f := range strings.FieldsFunc(sc, func(r rune) bool { return r == ',' || r == ' ' }) {
			if !slices.Contains(scopes, f) {
				scopes = append(scopes, f)
			}
		}
	}
	if !slices.Contains(scopes, "openid") {
		scopes = append([]string{"openid"}, scopes...)
	}
	set.Scopes = scopes

	var v validator
	if set.Enabled {
		v.check(issuerAllowed(set.Issuer), "issuer", "must be an https:// URL (http:// only for a provider on this machine)")
		v.check(set.ClientID != "", "client_id", "required")
		v.check(set.UsernameClaim != "", "username_claim", "required")
		v.check(s.publicURL != "", "enabled", "set http.public_url in the server's configuration first: the provider sends people back to <public URL>%s", auth.OIDCCallbackPath)
	}
	v.check(set.Enabled || set.LocalLogin, "local_login", "password sign-in can only be limited to admins while single sign-on is on")
	v.check(len(set.DisplayName) <= 64, "display_name", "must be at most 64 characters")
	v.check(!in.ReplaceSecret || set.ClientSecret != "", "client_secret", "paste the new secret, or choose Keep or Remove")
	return set, v.err()
}

// UpdateSSO saves the single sign-on settings and applies them on this
// server at once (admin). Other servers pick them up within a few seconds.
func (s *Service) UpdateSSO(ctx context.Context, in SSOInput) (SSOView, error) {
	pr, err := requireAdmin(ctx)
	if err != nil {
		return SSOView{}, err
	}
	set, err := s.normalizeSSO(ctx, in)
	if err != nil {
		return SSOView{}, err
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return SSOView{}, err
	}
	sealed, err := s.keyring.Seal(raw, secrets.SettingAAD(secrets.SSOSetting))
	if err != nil {
		return SSOView{}, err
	}
	if _, err := s.store.PutSetting(ctx, secrets.SSOSetting, sealed); err != nil {
		return SSOView{}, err
	}
	if s.authn != nil {
		s.applySSO(set)
	}
	s.audit(ctx, "settings.sso.update", "settings", "single sign-on", nil, map[string]any{
		"enabled": set.Enabled, "issuer": set.Issuer, "client_id": set.ClientID, "local_login": set.LocalLogin,
		"client_secret_changed": in.ClientSecret != nil})
	s.logger.Info("single sign-on settings changed", "by", pr.User.Username, "enabled", set.Enabled, "issuer", set.Issuer,
		"local_login", set.LocalLogin)
	return s.ssoView(set), nil
}

// TestSSO checks that the issuer can be discovered, without saving (admin).
func (s *Service) TestSSO(ctx context.Context, in SSOInput) error {
	if _, err := requireAdmin(ctx); err != nil {
		return err
	}
	in.Enabled = true
	set, err := s.normalizeSSO(ctx, in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := auth.CheckOIDCIssuer(ctx, set.Issuer, s.oidcHTTP); err != nil {
		return &Error{Kind: KindValidation, Code: "issuer_unreachable", Message: "the issuer couldn't be discovered: " + err.Error(),
			Details: []FieldError{{Field: "issuer", Message: err.Error()}}}
	}
	return nil
}
