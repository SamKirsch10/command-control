package ui

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/auth/oidctest"
	"github.com/samkirsch10/command-control/internal/store"
)

// follow follows a redirect chain across servers by hand (the browser doesn't
// follow redirects) and returns the last response.
func (e *env) follow(b *http.Client, start string, hops int) (*http.Response, string) {
	e.t.Helper()
	next := start
	for range hops {
		resp, err := b.Get(next)
		if err != nil {
			e.t.Fatal(err)
		}
		resp.Body.Close()
		loc := resp.Header.Get("Location")
		if loc == "" || resp.StatusCode < 300 || resp.StatusCode > 399 {
			return resp, next
		}
		u, _ := url.Parse(next)
		ref, _ := url.Parse(loc)
		next = u.ResolveReference(ref).String()
	}
	return nil, next
}

func TestOIDCSignIn(t *testing.T) {
	e := newEnv(t)
	idp := oidctest.Start(t)
	ctx := context.Background()
	p, _ := e.st.CreateProject(ctx, store.NewProject{Name: "web"})
	ops, _ := e.st.CreateGroup(ctx, store.NewGroup{Name: "ops", Source: store.GroupOIDC})
	if _, err := e.st.SetGroupRoleBinding(ctx, p.ID, ops.ID, store.RoleOperator); err != nil {
		t.Fatal(err)
	}
	// An admin sets single sign-on up on the Settings page.
	e.ui.svc.UseSSO(e.srv.URL, e.ui.authn)
	root := e.signIn("root", "", true)
	if resp, _ := e.do(e.signIn("carol", store.RoleEditor, false), "GET", "/admin/settings", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin settings page = %d", resp.StatusCode)
	}
	_, body := e.do(root, "GET", "/admin/settings", nil)
	if !strings.Contains(body, e.srv.URL+auth.OIDCCallbackPath) {
		t.Fatalf("settings page lacks the redirect URI:\n%s", body)
	}
	form := url.Values{"enabled": {"1"}, "issuer": {idp.Issuer()}, "client_id": {idp.ClientID}, "client_secret": {idp.ClientSecret},
		"display_name": {"Corp SSO"}, "scopes": {"openid profile"}, "username_claim": {"preferred_username"}, "groups_claim": {"groups"},
		"passwords": {"all"}, "op": {"test"}}
	resp, body := e.do(root, "POST", "/admin/settings/sso", form)
	if resp.StatusCode != 200 || !strings.Contains(body, "discovery document looks usable") {
		t.Fatalf("test connection: %d\n%s", resp.StatusCode, body)
	}
	bad := url.Values{"enabled": {"1"}, "issuer": {"http://idp.example.com"}, "client_id": {"x"}, "username_claim": {"sub"}, "op": {"save"}}
	if resp, body := e.do(root, "POST", "/admin/settings/sso", bad); resp.StatusCode != 400 || !strings.Contains(body, "must be an https:// URL") {
		t.Fatalf("plain-http issuer: %d\n%s", resp.StatusCode, body)
	}
	form.Set("op", "save")
	resp, body = e.do(root, "POST", "/admin/settings/sso", form)
	wantRedirect(t, resp, body, "/admin/settings?saved=1#sso")
	if _, body := e.do(root, "GET", "/admin/settings", nil); !strings.Contains(body, `value="keep" checked`) {
		t.Fatal("the secret isn't shown as set")
	}
	idp.SetClaims(map[string]any{"sub": "jane-1", "preferred_username": "jane", "name": "Jane Doe", "groups": []string{"ops"}})

	b := e.browser()
	_, body = e.do(b, "GET", "/login?next=/projects/web", nil)
	if !strings.Contains(body, "Sign in with Corp SSO") || !strings.Contains(body, `href="/auth/oidc/login?next=%2fprojects%2fweb"`) {
		t.Fatalf("login page:\n%s", body)
	}

	// Login → provider → callback → the page asked for, signed in.
	resp, last := e.follow(b, e.srv.URL+"/auth/oidc/login?next=/projects/web", 5)
	if resp == nil || resp.StatusCode != 200 || !strings.HasSuffix(last, "/projects/web") {
		t.Fatalf("flow ended at %s (%v)", last, resp)
	}
	_, body = e.do(b, "GET", "/projects/web", nil)
	if !strings.Contains(body, "operator") {
		t.Fatalf("jane's role through her group isn't operator:\n%s", body)
	}
	_, body = e.do(b, "GET", "/account", nil)
	for _, want := range []string{"Jane Doe", "single sign-on", ">ops<", "API tokens"} {
		if !strings.Contains(body, want) {
			t.Errorf("account page lacks %q", want)
		}
	}
	if strings.Contains(body, "Change password") {
		t.Error("SSO users have no password to change")
	}

	// SSO users get API tokens from the account page.
	resp, body = e.do(b, "POST", "/account/tokens", url.Values{"name": {"laptop"}, "expires_days": {"30"}})
	if resp.StatusCode != 200 || !strings.Contains(body, "cmdctl_") || !strings.Contains(body, "--token-stdin") {
		t.Fatalf("create token: %d\n%s", resp.StatusCode, body)
	}
	u, _ := e.st.GetUserByOIDC(ctx, idp.Issuer(), "jane-1")
	toks, _ := e.st.ListAPITokens(ctx, u.ID)
	if len(toks) != 1 {
		t.Fatalf("tokens = %+v", toks)
	}
	resp, _ = e.do(b, "POST", "/account/tokens/"+toks[0].ID+"/delete", url.Values{})
	if toks, _ := e.st.ListAPITokens(ctx, u.ID); resp.StatusCode != http.StatusSeeOther || len(toks) != 0 {
		t.Fatal("token not deleted")
	}

	// A callback that doesn't match the browser's sign-in fails.
	other := e.browser()
	resp, _ = e.do(other, "GET", auth.OIDCCallbackPath+"?code=x&state=forged", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("forged callback = %d", resp.StatusCode)
	}

	// A local account's username isn't taken over.
	e.signIn("bob", "", false)
	idp.SetClaims(map[string]any{"sub": "bob-sso", "preferred_username": "bob"})
	resp, _ = e.follow(e.browser(), e.srv.URL+"/auth/oidc/login", 5)
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("takeover attempt = %v", resp)
	}
}

func TestPasswordsForAdminsOnlySetting(t *testing.T) {
	e := newEnv(t)
	idp := oidctest.Start(t)
	e.ui.svc.UseSSO(e.srv.URL, e.ui.authn)
	root := e.signIn("root", "", true)
	e.signIn("dave", "", false)
	form := url.Values{"enabled": {"1"}, "issuer": {idp.Issuer()}, "client_id": {idp.ClientID}, "username_claim": {"preferred_username"},
		"passwords": {"admins"}, "op": {"save"}}
	resp, body := e.do(root, "POST", "/admin/settings/sso", form)
	wantRedirect(t, resp, body, "/admin/settings?saved=1#sso")

	_, body = e.do(e.browser(), "GET", "/login", nil)
	if !strings.Contains(body, "Administrator sign-in with a password") {
		t.Fatalf("login page:\n%s", body)
	}
	resp, _ = e.do(e.browser(), "POST", "/login", url.Values{"username": {"dave"}, "password": {"dave-password-123"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin password sign-in: %d", resp.StatusCode)
	}
	if resp, _ := e.do(e.browser(), "POST", "/login", url.Values{"username": {"root"}, "password": {"root-password-123"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("break-glass admin: %d", resp.StatusCode)
	}

	// Turning single sign-on off brings passwords back for everyone.
	resp, body = e.do(root, "POST", "/admin/settings/sso", url.Values{"passwords": {"all"}, "op": {"save"}})
	wantRedirect(t, resp, body, "/admin/settings?saved=1#sso")
	if resp, _ := e.do(e.browser(), "POST", "/login", url.Values{"username": {"dave"}, "password": {"dave-password-123"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("password sign-in after turning SSO off: %d", resp.StatusCode)
	}
}

// A provider that refuses the client's credentials (Authentik's
// "invalid_client") gets an error page that says what to check.
func TestOIDCClientRejected(t *testing.T) {
	e := newEnv(t)
	idp := oidctest.Start(t)
	e.ui.svc.UseSSO(e.srv.URL, e.ui.authn)
	root := e.signIn("root", "", true)
	idp.SetClaims(map[string]any{"sub": "jane-1", "preferred_username": "jane"})
	signIn := func() (int, string) {
		t.Helper()
		b := e.browser()
		next := e.srv.URL + "/auth/oidc/login"
		for range 5 {
			resp, err := b.Get(next)
			if err != nil {
				t.Fatal(err)
			}
			body := readBody(t, resp)
			loc := resp.Header.Get("Location")
			if loc == "" {
				return resp.StatusCode, body
			}
			u, _ := url.Parse(next)
			ref, _ := url.Parse(loc)
			next = u.ResolveReference(ref).String()
		}
		t.Fatal("too many redirects")
		return 0, ""
	}
	// action is "" before a secret is stored, then keep, replace or remove.
	save := func(action, secret string) (*http.Response, string) {
		t.Helper()
		form := url.Values{"enabled": {"1"}, "issuer": {idp.Issuer()}, "client_id": {idp.ClientID}, "client_secret": {secret},
			"scopes": {"openid profile"}, "username_claim": {"preferred_username"}, "passwords": {"all"}, "op": {"save"}}
		if action != "" {
			form.Set("secret_action", action)
		}
		return e.do(root, "POST", "/admin/settings/sso", form)
	}
	saved := func(action, secret string) {
		t.Helper()
		resp, body := save(action, secret)
		wantRedirect(t, resp, body, "/admin/settings?saved=1#sso")
	}

	saved("", idp.ClientSecret)
	if status, _ := signIn(); status != http.StatusOK {
		t.Fatalf("right secret: %d", status)
	}
	// Saving again with a browser-filled box but "Keep" keeps the secret.
	if _, body := e.do(root, "GET", "/admin/settings", nil); !strings.Contains(body, `value="keep" checked`) || !strings.Contains(body, `autocomplete="new-password"`) {
		t.Fatalf("settings page:\n%s", body)
	}
	saved("keep", "root-password-123")
	if status, _ := signIn(); status != http.StatusOK {
		t.Fatalf("after re-saving with Keep: %d", status)
	}
	if resp, body := save("replace", ""); resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "paste the new secret") {
		t.Fatalf("replace with nothing: %d", resp.StatusCode)
	}

	saved("replace", "not-the-secret")
	status, body := signIn()
	if status != http.StatusBadRequest || !strings.Contains(body, "invalid_client") ||
		!strings.Contains(body, "Check that the client ID and secret on Admin → Settings match") {
		t.Fatalf("wrong secret: %d\n%s", status, body)
	}
	saved("remove", "")
	if status, body = signIn(); status != http.StatusBadRequest || !strings.Contains(body, "No client secret is set") {
		t.Fatalf("no secret: %d\n%s", status, body)
	}
}
