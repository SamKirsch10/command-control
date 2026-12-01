package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/secrets"
)

func TestSSOSettings(t *testing.T) {
	f := newFixture(t)
	admin, pa, _, _, _ := f.projectWithRoles()
	ctx := context.Background()
	authn, err := auth.New(f.store, auth.Options{SessionKey: []byte("0123456789abcdef0123456789abcdef"), SessionTTL: time.Hour, SessionMaxAge: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}

	// Without a public URL there's no redirect URL, so SSO can't be on.
	f.svc.UseSSO("", authn)
	secret := "s3cret"
	in := SSOInput{SSOSettings: SSOSettings{Enabled: true, Issuer: "https://idp.example.com", ClientID: "cc", UsernameClaim: "email",
		Scopes: []string{"profile email"}, LocalLogin: true}, ClientSecret: &secret}
	if _, err := f.svc.UpdateSSO(admin, in); err == nil || !strings.Contains(err.Error(), "http.public_url") {
		t.Fatalf("without a public URL: %v", err)
	}
	f.svc.UseSSO("https://cc.example.com/", authn)

	_, err = f.svc.UpdateSSO(pa, in)
	wantKind(t, err, KindForbidden)
	v, err := f.svc.UpdateSSO(admin, in)
	if err != nil {
		t.Fatal(err)
	}
	if !v.ClientSecretSet || v.ClientSecret != "" || v.RedirectURL != "https://cc.example.com/auth/oidc/callback" ||
		strings.Join(v.Scopes, ",") != "openid,profile,email" {
		t.Fatalf("view = %+v", v)
	}
	if ok, label := authn.OIDCEnabled(); !ok || label != "single sign-on" {
		t.Fatalf("not applied: %v %q", ok, label)
	}

	// The setting is sealed: the secret isn't readable in the database.
	raw, _ := f.store.GetSetting(ctx, secrets.SSOSetting)
	if strings.Contains(raw.Value, "s3cret") || !secrets.IsSealed(raw.Value) {
		t.Fatalf("stored value isn't sealed: %q", raw.Value)
	}

	// A nil secret keeps the stored one; passwords can be limited to admins.
	in.ClientSecret = nil
	in.LocalLogin = false
	if v, err = f.svc.UpdateSSO(admin, in); err != nil || !v.ClientSecretSet {
		t.Fatalf("keep secret: %+v %v", v, err)
	}
	if set, _ := f.svc.LoadSSO(ctx); set.ClientSecret != "s3cret" {
		t.Fatalf("secret = %q", set.ClientSecret)
	}
	if !authn.PasswordsForAdminsOnly() {
		t.Fatal("admins-only not applied")
	}

	// Limiting passwords needs SSO; plain http only for this machine.
	_, err = f.svc.UpdateSSO(admin, SSOInput{SSOSettings: SSOSettings{LocalLogin: false}})
	wantKind(t, err, KindValidation)
	in.Issuer = "http://idp.example.com"
	_, err = f.svc.UpdateSSO(admin, in)
	wantKind(t, err, KindValidation)
	in.Issuer = "http://127.0.0.1:5556/dex"
	if _, err = f.svc.UpdateSSO(admin, in); err != nil {
		t.Fatalf("loopback http issuer: %v", err)
	}

	// Another server picks the change up on reload.
	other, _ := auth.New(f.store, auth.Options{SessionKey: []byte("0123456789abcdef0123456789abcdef"), SessionTTL: time.Hour, SessionMaxAge: 2 * time.Hour})
	svc2 := New(f.store, f.svc.keyring, nil)
	svc2.UseSSO("https://cc.example.com", other)
	if err := svc2.ReloadSSO(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, _ := other.OIDCEnabled(); !ok || !other.PasswordsForAdminsOnly() {
		t.Fatal("reload didn't apply the settings")
	}
	// Turning it off applies everywhere on the next reload.
	if _, err := f.svc.UpdateSSO(admin, SSOInput{SSOSettings: SSOSettings{LocalLogin: true}}); err != nil {
		t.Fatal(err)
	}
	_ = svc2.ReloadSSO(ctx)
	if ok, _ := other.OIDCEnabled(); ok || other.PasswordsForAdminsOnly() {
		t.Fatal("still on after turning off")
	}
}
