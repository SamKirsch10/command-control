package ui

import (
	"net/url"
	"strings"
	"testing"

	"github.com/samkirsch10/command-control/internal/store"
)

func TestThemePreference(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)

	_, body := e.do(pa, "GET", "/account", nil)
	if !strings.Contains(body, "Appearance") || !strings.Contains(body, `value="system" checked`) || strings.Contains(body, "data-theme=") {
		t.Fatalf("account page:\n%s", body)
	}
	resp, body := e.do(pa, "POST", "/account/theme", url.Values{"theme": {"dark"}})
	wantRedirect(t, resp, body, "/account#appearance")
	for _, path := range []string{"/account", "/projects/web", "/api/docs"} {
		if _, body := e.do(pa, "GET", path, nil); !strings.Contains(body, `<html lang="en" data-theme="dark">`) {
			t.Fatalf("%s doesn't force dark", path)
		}
	}
	if _, body = e.do(pa, "GET", "/account", nil); !strings.Contains(body, `value="dark" checked`) {
		t.Fatal("the account page doesn't show the choice")
	}
	if resp, _ := e.do(pa, "POST", "/account/theme", url.Values{"theme": {"sepia"}}); resp.StatusCode != 400 {
		t.Fatalf("bad theme: %d", resp.StatusCode)
	}
	e.do(pa, "POST", "/account/theme", url.Values{"theme": {"system"}})
	if _, body = e.do(pa, "GET", "/projects/web", nil); strings.Contains(body, "data-theme=") {
		t.Fatal("system still forces a theme")
	}
}

func TestTimezonePreference(t *testing.T) {
	e := newEnv(t)
	pa := e.signIn("pa", store.RoleProjectAdmin, false)
	e.do(pa, "POST", "/account/tokens", url.Values{"name": {"laptop"}})

	_, body := e.do(pa, "GET", "/account", nil)
	if !strings.Contains(body, `name="timezone" value="UTC"`) || !strings.Contains(body, " UTC</td>") {
		t.Fatalf("account page:\n%s", body)
	}
	resp, body := e.do(pa, "POST", "/account/timezone", url.Values{"timezone": {"Asia/Tokyo"}})
	wantRedirect(t, resp, body, "/account#timezone")
	// A token's creation time, now shown in Tokyo's zone.
	if _, body = e.do(pa, "GET", "/account", nil); !strings.Contains(body, `value="Asia/Tokyo"`) || !strings.Contains(body, " JST</td>") || strings.Contains(body, " UTC</td>") {
		t.Fatalf("account page in Tokyo:\n%s", body)
	}
	if resp, body := e.do(pa, "POST", "/account/timezone", url.Values{"timezone": {"Mars/Olympus"}}); resp.StatusCode != 400 || !strings.Contains(body, "isn&#39;t an IANA time zone") {
		t.Fatalf("bad time zone: %d\n%s", resp.StatusCode, body)
	}
	// Another user still sees UTC.
	other := e.signIn("other", store.RoleProjectAdmin, false)
	if _, body = e.do(other, "GET", "/account", nil); strings.Contains(body, " JST</td>") {
		t.Fatal("the zone leaked to another user")
	}
}
