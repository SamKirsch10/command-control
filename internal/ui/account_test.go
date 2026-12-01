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
