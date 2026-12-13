package ui

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

const accountURL = "/account"

type accountData struct {
	Crumbs   []crumb
	User     store.User
	Admin    bool
	Groups   []store.Group
	Roles    []store.RoleBinding
	Tokens   []store.APIToken
	NewToken string // shown once
	SSO      bool
	Notice   string
	Error    string
	BaseURL  string
	Themes   []struct{ Value, Label string }
}

func (u *UI) accountPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	d := accountData{}
	if r.URL.Query().Get("changed") == "1" {
		d.Notice = "Password changed. Other sessions were signed out."
	}
	u.renderAccount(w, r, http.StatusOK, d)
}

func (u *UI) renderAccount(w http.ResponseWriter, r *http.Request, status int, d accountData) {
	ctx := r.Context()
	p := requireUser(w, r)
	if p == nil {
		return
	}
	user, roles, err := u.svc.Me(ctx)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.User, d.Roles, d.Admin, d.SSO = user, roles, p.Admin, user.OIDCSubject != ""
	d.Themes = themeChoices
	if d.Groups, err = u.svc.MyGroups(ctx); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Tokens, err = u.svc.ListMyTokens(ctx); err != nil {
		u.fail(w, r, err)
		return
	}
	d.BaseURL = u.baseURL(r)
	d.Crumbs = []crumb{{Label: "Account"}}
	u.render(w, r, status, "account", d)
}

func (u *UI) createToken(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	var expires *time.Time
	if days := strings.TrimSpace(r.PostForm.Get("expires_days")); days != "" {
		n, err := strconv.Atoi(days)
		if err != nil || n < 1 || n > 3650 {
			u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: "Expiry must be a number of days between 1 and 3650."})
			return
		}
		t := time.Now().Add(time.Duration(n) * 24 * time.Hour)
		expires = &t
	}
	_, secret, err := u.svc.CreateMyToken(r.Context(), r.PostForm.Get("name"), expires)
	if err != nil {
		if errs := formErrors(err); errs != nil {
			u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: "Token " + errs[0].Message})
			return
		}
		u.fail(w, r, err)
		return
	}
	u.renderAccount(w, r, http.StatusOK, accountData{NewToken: secret})
}

func (u *UI) deleteToken(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	if err := u.svc.DeleteMyToken(r.Context(), r.PathValue("token")); err != nil {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, accountURL, http.StatusSeeOther)
}

func (u *UI) changePassword(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := r.PostForm
	if f.Get("new_password") != f.Get("confirm_password") {
		u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: "The new passwords don't match."})
		return
	}
	user, err := u.svc.ChangePassword(r.Context(), f.Get("current_password"), f.Get("new_password"))
	if err != nil {
		if e := service.AsError(err); e.Kind == service.KindRateLimited {
			u.renderAccount(w, r, http.StatusTooManyRequests, accountData{Error: e.Message})
			return
		}
		e := formErrors(err)
		if e == nil {
			u.fail(w, r, err)
			return
		}
		msg := e[0].Message
		if e[0].Field != "" {
			msg = strings.ReplaceAll(e[0].Field, "_", " ") + ": " + msg
		}
		u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: msg})
		return
	}
	// Changing the password signs out everywhere else; keep this browser.
	http.SetCookie(w, u.authn.RenewedSessionCookie(r, user))
	http.Redirect(w, r, accountURL+"?changed=1", http.StatusSeeOther)
}

func (u *UI) signOutEverywhere(w http.ResponseWriter, r *http.Request) {
	p := requireUser(w, r)
	if p == nil || !parseForm(w, r) {
		return
	}
	if _, err := u.svc.RevokeUserSessions(r.Context(), p.User.ID); err != nil {
		u.fail(w, r, err)
		return
	}
	http.SetCookie(w, u.authn.ClearSessionCookie())
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (u *UI) saveTimezone(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	tz := strings.TrimSpace(r.PostForm.Get("timezone"))
	if _, err := u.svc.SetMyTimezone(r.Context(), tz); err != nil {
		if errs := formErrors(err); errs != nil {
			u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: fmt.Sprintf("%q isn't an IANA time zone, such as UTC or Europe/Berlin.", tz)})
			return
		}
		u.fail(w, r, err)
		return
	}
	u.flash(w, "Time zone set to %s.", tz)
	http.Redirect(w, r, accountURL+"#timezone", http.StatusSeeOther)
}

// themeChoices are the Account page's color schemes.
var themeChoices = []struct{ Value, Label string }{
	{store.ThemeSystem, "System"}, {store.ThemeLight, "Light"}, {store.ThemeDark, "Dark"},
}

func (u *UI) saveTheme(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	theme := r.PostForm.Get("theme")
	if _, err := u.svc.SetMyTheme(r.Context(), theme); err != nil {
		if errs := formErrors(err); errs != nil {
			u.renderAccount(w, r, http.StatusBadRequest, accountData{Error: "Choose System, Light or Dark."})
			return
		}
		u.fail(w, r, err)
		return
	}
	for _, c := range themeChoices {
		if c.Value == theme {
			u.flash(w, "Appearance set to %s.", c.Label)
		}
	}
	http.Redirect(w, r, accountURL+"#appearance", http.StatusSeeOther)
}
