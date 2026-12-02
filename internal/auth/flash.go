package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"
	"unicode/utf8"
)

// flashCookie carries a one-time message to the next page, such as "Added
// group ops as operator" after a form redirects back (D-109).
const flashCookie = "command_control_flash"

// maxFlash bounds a message, in bytes.
const maxFlash = 512

func (a *Authenticator) flashSig(body string) string {
	mac := hmac.New(sha256.New, a.codec.key)
	mac.Write([]byte("command-control flash v1\n" + body))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// SetFlash shows msg on the next page this browser renders. It is signed,
// so nobody can make the UI show words of theirs.
func (a *Authenticator) SetFlash(w http.ResponseWriter, msg string) {
	for len(msg) > maxFlash {
		_, size := utf8.DecodeLastRuneInString(msg)
		msg = msg[:len(msg)-size]
	}
	body := base64.RawURLEncoding.EncodeToString([]byte(msg))
	http.SetCookie(w, &http.Cookie{
		Name: flashCookie, Value: body + "." + a.flashSig(body), Path: "/", MaxAge: 60,
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode,
	})
}

// TakeFlash returns the pending message, if any, and clears it.
func (a *Authenticator) TakeFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: a.secureCookies, SameSite: http.SameSiteLaxMode})
	body, sig, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(a.flashSig(body))) {
		return ""
	}
	msg, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || !utf8.Valid(msg) {
		return ""
	}
	return string(msg)
}
