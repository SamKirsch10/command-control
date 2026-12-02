package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFlash(t *testing.T) {
	a := newAuthenticator(t, newStore(t))
	set := httptest.NewRecorder()
	a.SetFlash(set, "Added group ops as an operator.")
	cookie := set.Result().Cookies()[0]

	take := func(c *http.Cookie) (string, *httptest.ResponseRecorder) {
		r := httptest.NewRequest("GET", "/", nil)
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		return a.TakeFlash(w, r), w
	}
	msg, w := take(cookie)
	if msg != "Added group ops as an operator." {
		t.Fatalf("flash = %q", msg)
	}
	if cleared := w.Result().Cookies(); len(cleared) != 1 || cleared[0].MaxAge >= 0 {
		t.Fatalf("the cookie wasn't cleared: %+v", cleared)
	}
	if msg, _ := take(nil); msg != "" {
		t.Fatalf("flash without a cookie = %q", msg)
	}

	// Someone else's words, or a changed message, aren't shown.
	_, sig, _ := strings.Cut(cookie.Value, ".")
	forged := *cookie
	forged.Value = "SGFja2Vk." + sig
	if msg, _ := take(&forged); msg != "" {
		t.Fatalf("forged flash shown: %q", msg)
	}
	other, _ := New(newStore(t), Options{SessionKey: []byte("another-key-another-key-another-k"), SessionTTL: 1, SessionMaxAge: 1})
	foreign := httptest.NewRecorder()
	other.SetFlash(foreign, "From another server")
	if msg, _ := take(foreign.Result().Cookies()[0]); msg != "" {
		t.Fatalf("flash signed with another key shown: %q", msg)
	}

	long := httptest.NewRecorder()
	a.SetFlash(long, strings.Repeat("é", 400))
	if msg, _ := take(long.Result().Cookies()[0]); len(msg) > maxFlash || !strings.HasPrefix(msg, "é") {
		t.Fatalf("long flash = %d bytes", len(msg))
	}
}
