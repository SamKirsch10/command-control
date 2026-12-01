package ui

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/samkirsch10/command-control/internal/service"
)

// settingsURL is the server-wide settings page (admins): settings kept in
// the database rather than the config file (CFG-6, D-099).
const settingsURL = "/admin/settings"

type settingsData struct {
	Crumbs []crumb
	SSO    service.SSOView
	// Scopes is the SSO scopes as typed.
	Scopes string
	Errors []service.FieldError
	Notice string
	// AuditDays is the audit retention as shown in the form.
	AuditDays string
	// ExecDays and ExecPerJob are the execution retention in the form.
	ExecDays, ExecPerJob string
}

func (u *UI) settingsPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	v, err := u.svc.GetSSO(r.Context())
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := settingsData{SSO: v}
	if r.URL.Query().Get("saved") == "1" {
		d.Notice = "Saved. Other servers pick up the change within 10 seconds."
	}
	u.renderSettings(w, r, http.StatusOK, d)
}

func (u *UI) renderSettings(w http.ResponseWriter, r *http.Request, status int, d settingsData) {
	if d.Scopes == "" {
		d.Scopes = strings.Join(d.SSO.Scopes, " ")
	}
	if d.AuditDays == "" {
		days, err := u.svc.GetAuditRetention(r.Context())
		if err != nil {
			u.fail(w, r, err)
			return
		}
		d.AuditDays = strconv.Itoa(days)
	}
	if d.ExecDays == "" {
		ret, err := u.svc.GetRetention(r.Context())
		if err != nil {
			u.fail(w, r, err)
			return
		}
		d.ExecDays, d.ExecPerJob = strconv.Itoa(ret.ExecutionDays), strconv.Itoa(ret.ExecutionsPerJob)
	}
	d.Crumbs = []crumb{{Label: "Settings"}}
	u.render(w, r, status, "settings", d)
}

// readSSOForm reads the single sign-on form. Once a secret is stored, the
// form says what to do with it (secret_action): keep it (the default),
// replace it with the box's value, or remove it. The box alone never
// replaces a stored secret: browsers fill saved passwords into it.
func readSSOForm(r *http.Request) (service.SSOInput, string) {
	f := r.PostForm
	scopes := strings.TrimSpace(f.Get("scopes"))
	in := service.SSOInput{SSOSettings: service.SSOSettings{
		Enabled: f.Get("enabled") == "1", Issuer: f.Get("issuer"), ClientID: f.Get("client_id"), DisplayName: f.Get("display_name"),
		Scopes: strings.Fields(strings.ReplaceAll(scopes, ",", " ")), UsernameClaim: f.Get("username_claim"),
		GroupsClaim: f.Get("groups_claim"), LocalLogin: f.Get("passwords") != "admins",
	}}
	secret := strings.TrimSpace(f.Get("client_secret"))
	switch f.Get("secret_action") {
	case "keep":
	case "replace":
		in.ClientSecret = &secret
		in.ReplaceSecret = true
	case "remove":
		empty := ""
		in.ClientSecret = &empty
	default: // no secret stored yet
		if secret != "" {
			in.ClientSecret = &secret
		}
	}
	return in, scopes
}

func (u *UI) saveSSO(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	in, scopes := readSSOForm(r)
	if r.PostForm.Get("op") == "test" {
		d := settingsData{Scopes: scopes}
		d.SSO, _ = u.svc.GetSSO(r.Context())
		d.SSO.SSOSettings, d.SSO.ClientSecret = in.SSOSettings, ""
		if err := u.svc.TestSSO(r.Context(), in); err != nil {
			if d.Errors = formErrors(err); d.Errors == nil {
				u.fail(w, r, err)
				return
			}
			u.renderSettings(w, r, http.StatusBadRequest, d)
			return
		}
		d.Notice = "The issuer answered: its discovery document looks usable. The settings aren't saved yet."
		u.renderSettings(w, r, http.StatusOK, d)
		return
	}
	if _, err := u.svc.UpdateSSO(r.Context(), in); err != nil {
		errs := formErrors(err)
		if errs == nil {
			u.fail(w, r, err)
			return
		}
		d := settingsData{Errors: errs, Scopes: scopes}
		d.SSO, _ = u.svc.GetSSO(r.Context())
		d.SSO.SSOSettings, d.SSO.ClientSecret = in.SSOSettings, ""
		u.renderSettings(w, r, http.StatusBadRequest, d)
		return
	}
	http.Redirect(w, r, settingsURL+"?saved=1#sso", http.StatusSeeOther)
}

func (u *UI) saveRetention(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := r.PostForm
	num := func(field string) int {
		v := strings.TrimSpace(f.Get(field))
		if v == "" {
			return 0
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return -1
		}
		return n
	}
	err := u.svc.SetRetention(r.Context(), service.RetentionSettings{ExecutionDays: num("execution_days"), ExecutionsPerJob: num("executions_per_job")})
	if err != nil {
		errs := formErrors(err)
		if errs == nil {
			u.fail(w, r, err)
			return
		}
		d := settingsData{Errors: errs, ExecDays: f.Get("execution_days"), ExecPerJob: f.Get("executions_per_job")}
		d.SSO, _ = u.svc.GetSSO(r.Context())
		u.renderSettings(w, r, http.StatusBadRequest, d)
		return
	}
	http.Redirect(w, r, settingsURL+"?saved=1#retention", http.StatusSeeOther)
}
