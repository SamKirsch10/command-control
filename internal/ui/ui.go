// Package ui serves the server-rendered web UI: html/template plus htmx,
// with every asset embedded in the binary (D-006). Handlers call
// internal/service, the same layer the REST API uses.
package ui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed static
var staticFiles embed.FS

// UI is the web UI.
type UI struct {
	svc          *service.Service
	authn        *auth.Authenticator
	logger       *slog.Logger
	publicURL    string
	assetVersion string

	// zones holds a set of parsed pages for each time zone users have
	// chosen, since ts formats in the zone (D-116). html/template can't
	// change a function once a template has run.
	zonesMu sync.Mutex
	zones   map[string]pageSet
}

// pageSet is every page, parsed with ts formatting in loc.
type pageSet map[string]*template.Template

var pageNames = []string{
	"login", "home", "error", "workers", "repository", "repository_form", "project", "inventory", "inventory_form", "node", "node_form",
	"credential_types", "credential_form", "confirm",
	"job", "job_editor", "job_run", "execution", "executions", "adhoc",
	"schedule", "schedule_form", "webhook", "webhook_form", "chain_form", "account", "settings", "audit",
	"users", "user", "group",
}

func parsePages(loc *time.Location) (pageSet, error) {
	zoned := template.FuncMap{"ts": func(v any) string { return formatTS(v, loc) }}
	pages := pageSet{}
	for _, name := range pageNames {
		t, err := template.New(name).Funcs(funcs).Funcs(zoned).ParseFS(templateFiles,
			"templates/layout.html", "templates/partials.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	return pages, nil
}

// pagesFor returns the pages for the signed-in user's time zone, parsing
// them on first use; UTC when no one is signed in or the zone won't load.
func (u *UI) pagesFor(r *http.Request) pageSet {
	zone := "UTC"
	if p, _ := auth.FromContext(r.Context()); p != nil && p.User.Timezone != "" {
		zone = p.User.Timezone
	}
	u.zonesMu.Lock()
	defer u.zonesMu.Unlock()
	if pages, ok := u.zones[zone]; ok {
		return pages
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		u.logger.Warn("loading a user's time zone", "timezone", zone, "error", err)
		return u.zones["UTC"]
	}
	pages, err := parsePages(loc)
	if err != nil { // the same templates parsed for UTC in New
		u.logger.Error("parsing pages", "timezone", zone, "error", err)
		return u.zones["UTC"]
	}
	u.zones[zone] = pages
	return pages
}

// New parses the templates. publicURL (http.public_url) is used in hints
// shown to users; if empty, it is derived from the request.
func New(svc *service.Service, authn *auth.Authenticator, logger *slog.Logger, publicURL string) (*UI, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	pages, err := parsePages(time.UTC)
	if err != nil {
		return nil, err
	}
	version, err := hashFS(staticFiles)
	if err != nil {
		return nil, err
	}
	return &UI{
		svc: svc, authn: authn, logger: logger, publicURL: strings.TrimRight(publicURL, "/"),
		assetVersion: version, zones: map[string]pageSet{"UTC": pages},
	}, nil
}

// Handler routes the UI. It expects auth.Authenticator's middleware to have run.
func (u *UI) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFiles, "static")
	files := http.StripPrefix("/static/", http.FileServerFS(static))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Asset URLs carry ?v=<content hash>, so versioned requests can be cached forever.
		if r.URL.Query().Get("v") == u.assetVersion {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /api/docs", u.apiDocs)
	mux.HandleFunc("GET /login", u.loginPage)
	mux.HandleFunc("POST /login", u.login)
	mux.HandleFunc("POST /logout", u.logout)
	mux.HandleFunc("GET "+accountURL, u.accountPage)
	mux.HandleFunc("POST "+accountURL+"/tokens", u.createToken)
	mux.HandleFunc("POST "+accountURL+"/tokens/{token}/delete", u.deleteToken)
	mux.HandleFunc("POST "+accountURL+"/password", u.changePassword)
	mux.HandleFunc("POST "+accountURL+"/theme", u.saveTheme)
	mux.HandleFunc("POST "+accountURL+"/timezone", u.saveTimezone)
	mux.HandleFunc("POST "+accountURL+"/sign-out-everywhere", u.signOutEverywhere)
	mux.HandleFunc("GET /auth/oidc/login", u.oidcLogin)
	mux.HandleFunc("GET "+auth.OIDCCallbackPath, u.oidcCallback)
	mux.HandleFunc("GET /{$}", u.home)
	mux.HandleFunc("GET "+settingsURL, u.settingsPage)
	mux.HandleFunc("POST "+settingsURL+"/sso", u.saveSSO)
	mux.HandleFunc("POST "+settingsURL+"/audit", u.saveAuditSettings)
	mux.HandleFunc("POST "+settingsURL+"/retention", u.saveRetention)
	mux.HandleFunc("GET "+auditURL, u.auditPage)
	delUser, delGroup := u.userAndGroupDeletions()
	mux.HandleFunc("GET "+usersURL, u.usersPage)
	mux.HandleFunc("POST "+usersURL, u.createUser)
	mux.HandleFunc("GET "+usersURL+"/{user}", u.userPage)
	mux.HandleFunc("POST "+usersURL+"/{user}/admin", u.setUserAdmin)
	mux.HandleFunc("POST "+usersURL+"/{user}/disabled", u.setUserDisabled)
	mux.HandleFunc("POST "+usersURL+"/{user}/name", u.setUserName)
	mux.HandleFunc("POST "+usersURL+"/{user}/password", u.setUserPasswordAction)
	mux.HandleFunc("POST "+usersURL+"/{user}/sign-out", u.revokeUserSessions)
	mux.HandleFunc("GET "+usersURL+"/{user}/delete", u.deletePage(delUser))
	mux.HandleFunc("POST "+usersURL+"/{user}/delete", u.deleteAction(delUser))
	mux.HandleFunc("POST "+groupsURL, u.createGroup)
	mux.HandleFunc("GET "+groupsURL+"/{group}", u.groupPage)
	mux.HandleFunc("POST "+groupsURL+"/{group}/admin", u.setGroupAdmin)
	mux.HandleFunc("POST "+groupsURL+"/{group}/members", u.addGroupMember)
	mux.HandleFunc("POST "+groupsURL+"/{group}/members/{username}/remove", u.removeGroupMember)
	mux.HandleFunc("GET "+groupsURL+"/{group}/delete", u.deletePage(delGroup))
	mux.HandleFunc("POST "+groupsURL+"/{group}/delete", u.deleteAction(delGroup))
	mux.HandleFunc("GET "+workersURL, u.workersPage)
	mux.HandleFunc("POST /admin/worker-tokens", u.createJoinToken)
	mux.HandleFunc("POST /admin/worker-tokens/{token}/revoke", u.revokeJoinToken)
	mux.HandleFunc("GET "+workersURL+"/{worker}/revoke", u.workerAction(true))
	mux.HandleFunc("POST "+workersURL+"/{worker}/revoke", u.workerAction(true))
	mux.HandleFunc("GET "+workersURL+"/{worker}/delete", u.workerAction(false))
	mux.HandleFunc("POST "+workersURL+"/{worker}/delete", u.workerAction(false))

	const proj = "/projects/{project}"
	const inv = proj + "/inventories/{inventory}"
	const node = inv + "/nodes/{node}"
	const cred = proj + "/credentials/{credential}"
	delInv, delNode, delCred := u.deletions()
	mux.HandleFunc("GET "+proj, u.projectPage("jobs"))
	mux.HandleFunc("GET "+proj+"/export.yaml", u.exportYAML)
	for _, sec := range []string{"inventories", "repositories", "credentials", "host-keys", "members"} {
		mux.HandleFunc("GET "+proj+"/"+sec, u.projectPage(sec))
	}
	delMember, delGroupMember := u.memberRemovals()
	mux.HandleFunc("POST "+proj+"/members/users", u.setUserRole)
	mux.HandleFunc("POST "+proj+"/members/users/{username}", u.setUserRole)
	mux.HandleFunc("GET "+proj+"/members/users/{username}/remove", u.deletePage(delMember))
	mux.HandleFunc("POST "+proj+"/members/users/{username}/remove", u.deleteAction(u.removedMember(delMember)))
	mux.HandleFunc("POST "+proj+"/members/groups", u.setGroupRole)
	mux.HandleFunc("POST "+proj+"/members/groups/{group}", u.setGroupRole)
	mux.HandleFunc("GET "+proj+"/members/groups/{group}/remove", u.deletePage(delGroupMember))
	mux.HandleFunc("POST "+proj+"/members/groups/{group}/remove", u.deleteAction(u.removedMember(delGroupMember)))
	mux.HandleFunc("GET "+proj+"/inventories/new", u.newInventory)
	mux.HandleFunc("POST "+proj+"/inventories/new", u.createInventory)
	mux.HandleFunc("GET "+inv, u.inventoryPage)
	mux.HandleFunc("GET "+inv+"/nodes", u.nodesPartial)
	mux.HandleFunc("GET "+inv+"/edit", u.editInventory)
	mux.HandleFunc("POST "+inv+"/edit", u.updateInventory)
	mux.HandleFunc("GET "+inv+"/delete", u.deletePage(delInv))
	mux.HandleFunc("POST "+inv+"/delete", u.deleteAction(delInv))
	mux.HandleFunc("GET "+inv+"/nodes/new", u.newNode)
	mux.HandleFunc("POST "+inv+"/nodes/new", u.createNode)
	mux.HandleFunc("GET "+node, u.nodePage)
	mux.HandleFunc("GET "+node+"/edit", u.editNode)
	mux.HandleFunc("POST "+node+"/edit", u.updateNode)
	mux.HandleFunc("GET "+node+"/delete", u.deletePage(delNode))
	mux.HandleFunc("POST "+node+"/delete", u.deleteAction(delNode))
	const repo = proj + "/repositories/{repository}"
	delRepo := u.repositoryDeletion()
	mux.HandleFunc("GET "+proj+"/repositories/new", u.newRepository)
	mux.HandleFunc("POST "+proj+"/repositories/new", u.createRepository)
	mux.HandleFunc("GET "+repo, u.repositoryPage)
	mux.HandleFunc("POST "+repo+"/sync", u.syncRepository)
	mux.HandleFunc("POST "+repo+"/webhook-secret", u.rotateWebhookSecret)
	mux.HandleFunc("GET "+repo+"/edit", u.editRepository)
	mux.HandleFunc("POST "+repo+"/edit", u.updateRepository)
	mux.HandleFunc("GET "+repo+"/delete", u.deletePage(delRepo))
	mux.HandleFunc("POST "+repo+"/delete", u.deleteAction(delRepo))
	mux.HandleFunc("POST "+inv+"/detach", u.detach("inventory"))
	mux.HandleFunc("POST "+inv+"/refresh", u.refreshInventory)
	mux.HandleFunc("GET "+proj+"/credentials/new", u.newCredential)
	mux.HandleFunc("POST "+proj+"/credentials/new", u.createCredential)
	mux.HandleFunc("GET "+cred, u.showCredential)
	mux.HandleFunc("POST "+cred, u.updateCredential)
	mux.HandleFunc("GET "+cred+"/delete", u.deletePage(delCred))
	mux.HandleFunc("POST "+cred+"/delete", u.deleteAction(delCred))

	const job = proj + "/jobs/{job}"
	const exec = proj + "/executions/{execution}"
	delJob := u.jobDeletion()
	mux.HandleFunc("GET "+proj+"/jobs/new", u.newJob)
	mux.HandleFunc("POST "+proj+"/jobs/new", u.saveJob)
	mux.HandleFunc("GET "+job, u.jobPage)
	mux.HandleFunc("POST "+job+"/detach", u.detach("job"))
	mux.HandleFunc("GET "+job+"/edit", u.editJob)
	mux.HandleFunc("POST "+job+"/edit", u.saveJob)
	mux.HandleFunc("GET "+job+"/run", u.runJobPage)
	mux.HandleFunc("POST "+job+"/run", u.runJob)
	mux.HandleFunc("GET "+job+"/run/preview", u.runPreview)
	mux.HandleFunc("GET "+job+"/delete", u.deletePage(delJob))
	mux.HandleFunc("POST "+job+"/delete", u.deleteAction(delJob))
	delSchedule, delWebhook, delChain := u.triggerDeletions()
	sched, hook, rule := proj+"/schedules/{schedule}", proj+"/webhooks/{webhook}", proj+"/chain-rules/{rule}"
	mux.HandleFunc("GET "+proj+"/schedules/new", u.newSchedule)
	mux.HandleFunc("POST "+proj+"/schedules/new", u.createSchedule)
	mux.HandleFunc("GET "+proj+"/schedules/preview", u.schedulePreview)
	mux.HandleFunc("GET "+sched, u.schedulePage)
	mux.HandleFunc("GET "+sched+"/edit", u.editSchedule)
	mux.HandleFunc("POST "+sched+"/edit", u.updateSchedule)
	mux.HandleFunc("POST "+sched+"/enabled", u.setEnabled("schedule"))
	mux.HandleFunc("POST "+sched+"/detach", u.detachTrigger("schedule"))
	mux.HandleFunc("GET "+sched+"/delete", u.deletePage(delSchedule))
	mux.HandleFunc("POST "+sched+"/delete", u.deleteAction(delSchedule))
	mux.HandleFunc("GET "+proj+"/webhooks/new", u.newWebhook)
	mux.HandleFunc("POST "+proj+"/webhooks/new", u.createWebhook)
	mux.HandleFunc("GET "+hook, u.webhookPage)
	mux.HandleFunc("GET "+hook+"/edit", u.editWebhook)
	mux.HandleFunc("POST "+hook+"/edit", u.updateWebhook)
	mux.HandleFunc("POST "+hook+"/enabled", u.setEnabled("webhook"))
	mux.HandleFunc("POST "+hook+"/secret", u.rotateHookSecret)
	mux.HandleFunc("POST "+hook+"/detach", u.detachTrigger("webhook"))
	mux.HandleFunc("GET "+hook+"/delete", u.deletePage(delWebhook))
	mux.HandleFunc("POST "+hook+"/delete", u.deleteAction(delWebhook))
	mux.HandleFunc("GET "+proj+"/chain-rules/new", u.newChainRule)
	mux.HandleFunc("POST "+proj+"/chain-rules/new", u.createChainRule)
	mux.HandleFunc("GET "+proj+"/chain-rules/options", u.chainOptions)
	mux.HandleFunc("GET "+rule+"/edit", u.editChainRule)
	mux.HandleFunc("POST "+rule+"/edit", u.updateChainRule)
	mux.HandleFunc("POST "+rule+"/enabled", u.setEnabled("chain-rule"))
	mux.HandleFunc("POST "+rule+"/detach", u.detachTrigger("chain-rule"))
	mux.HandleFunc("GET "+rule+"/delete", u.deletePage(delChain))
	mux.HandleFunc("POST "+rule+"/delete", u.deleteAction(delChain))
	mux.HandleFunc("GET "+proj+"/executions", u.executionsPage)
	mux.HandleFunc("GET "+exec, u.executionPage)
	mux.HandleFunc("GET "+exec+"/summary", u.executionSummary)
	mux.HandleFunc("GET "+exec+"/stream", u.executionStream)
	mux.HandleFunc("GET "+exec+"/output.txt", u.executionText)
	mux.HandleFunc("POST "+exec+"/cancel", u.cancelExecution)
	mux.HandleFunc("POST "+exec+"/retry", u.retryExecution)
	mux.HandleFunc("GET "+proj+"/run-command", u.newAdhoc)
	mux.HandleFunc("POST "+proj+"/run-command", u.runAdhoc)
	mux.HandleFunc("GET "+proj+"/run-command/preview", u.adhocPreview)
	mux.HandleFunc("POST "+proj+"/host-keys/{hostKey}/forget", u.forgetHostKey)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		u.render(w, r, http.StatusNotFound, "error", errorPage{Title: "Not found", Message: "There is nothing at this address."})
	})
	return securityHeaders(mux)
}

// securityHeaders sets a strict CSP and related headers on UI responses.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type page struct {
	User         *store.User
	Admin        bool // effective global admin
	Data         any
	AssetVersion string
	// Nav is the project sidebar on pages inside a project.
	Nav *projectNav
	// Theme forces "light" or "dark"; empty follows the browser (D-107).
	Theme string
	// Flash confirms what the previous request did (D-109).
	Flash string
}

// themeOf is the color scheme a user chose, or "" to follow the browser.
func themeOf(u *store.User) string {
	if u != nil && (u.Theme == store.ThemeLight || u.Theme == store.ThemeDark) {
		return u.Theme
	}
	return ""
}

type errorPage struct{ Title, Message string }

func (u *UI) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var user *store.User
	admin := false
	if p, _ := auth.FromContext(r.Context()); p != nil {
		user, admin = &p.User, p.Admin
	}
	pg := page{User: user, Admin: admin, Data: data, AssetVersion: u.assetVersion, Theme: themeOf(user)}
	if u.authn != nil {
		pg.Flash = u.authn.TakeFlash(w, r)
	}
	if status < 400 && name != "error" {
		pg.Nav = navFor(r) // error pages may be for a project the user can't see
	}
	var buf bytes.Buffer
	if err := u.pagesFor(r)[name].ExecuteTemplate(&buf, "layout", pg); err != nil {
		u.logger.Error("rendering page", "page", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// renderPartial executes one named template from a page set, without the
// layout, for htmx swaps.
func (u *UI) renderPartial(w http.ResponseWriter, r *http.Request, page, name string, data any) {
	var buf bytes.Buffer
	if err := u.pagesFor(r)[page].ExecuteTemplate(&buf, name, data); err != nil {
		u.logger.Error("rendering partial", "page", page, "partial", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

var funcs = template.FuncMap{
	// fieldError returns the first error for field or one of its subfields.
	"fieldError": func(errs []service.FieldError, field string) string {
		for _, e := range errs {
			if e.Field == field || strings.HasPrefix(e.Field, field+".") {
				return e.Message
			}
		}
		return ""
	},
	// fieldErrorExact matches only the field itself, not its subfields.
	"fieldErrorExact": func(errs []service.FieldError, field string) string {
		for _, e := range errs {
			if e.Field == field {
				return e.Message
			}
		}
		return ""
	},
	"has":         slices.Contains[[]string],
	"lower":       strings.ToLower,
	"join":        strings.Join,
	"kvLines":     formatKeyValues,
	"contains":    strings.Contains,
	"usesSSH":     inventory.UsesSSH,
	"prettyValue": prettyValue,
	"base":        path.Base,
	// withBlank appends an empty entry, for "add another" pickers.
	"duration":  jobs.FormatDuration,
	"withBlank": func(s []string) []string { return append(slices.Clone(s), "") },
	"add":       func(a, b int) int { return a + b },
	"list":      func(v ...string) []string { return v },
	"short":     shortID,
	// sha shortens a commit hash to its first 10 characters.
	"sha": func(c string) string {
		if len(c) > 10 {
			return c[:10]
		}
		return c
	},
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	"deref": func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	},
	"becomeMode": func(b *bool) string {
		switch {
		case b == nil:
			return ""
		case *b:
			return "yes"
		default:
			return "no"
		}
	},
	"statusLabel": func(s string) string { return strings.ReplaceAll(s, "_", " ") },
	"derefTime": func(t *time.Time) time.Time {
		if t == nil {
			return time.Time{}
		}
		return *t
	},
	// eventClass styles schedule events and webhook deliveries like
	// execution statuses.
	"eventClass": func(s string) string {
		switch s {
		case store.ScheduleStarted, store.DeliveryAccepted:
			return "succeeded"
		case store.ScheduleSkipped, store.DeliveryFiltered: // and DeliverySkipped
			return "canceled"
		}
		return "failed"
	},
	"opLabel": func(op string) string {
		return map[string]string{"equals": "equals", "not_equals": "doesn't equal", "matches": "matches (regex)", "exists": "is present", "absent": "is absent"}[op]
	},
	"filterLabel": func(f store.WebhookFilter) string {
		switch {
		case f.Equals != nil:
			return "equals " + strconv.Quote(*f.Equals)
		case f.NotEquals != nil:
			return "doesn't equal " + strconv.Quote(*f.NotEquals)
		case f.Matches != nil:
			return "matches " + strconv.Quote(*f.Matches)
		case f.Exists != nil && *f.Exists:
			return "is present"
		}
		return "is absent"
	},
	"auditDetails": auditDetails,
	"chainVerb": func(on string) string {
		return map[string]string{"succeeded": "succeeds", "failed": "fails", "any": "finishes"}[on]
	},
	// enabled reads a trigger's enabled flag, which defaults to true.
	"enabled": func(b *bool) bool { return b == nil || *b },
	// zoned formats a time in an IANA time zone.
	"zoned": func(t time.Time, zone string) string {
		if loc, err := time.LoadLocation(zone); err == nil {
			t = t.In(loc)
		}
		return t.Format("Mon Jan 2 2006 15:04 MST")
	},
	// ts formats a time compactly in the user's time zone; parsePages
	// replaces this UTC one.
	"ts": func(v any) string { return formatTS(v, time.UTC) },
	// dur is the time between start and end (or now, while running).
	"dur": func(start, end *time.Time) string {
		if start == nil {
			return "-"
		}
		e := time.Now()
		if end != nil {
			e = *end
		}
		d := e.Sub(*start)
		switch {
		case d < time.Second:
			return fmt.Sprintf("%dms", d.Milliseconds())
		case d < time.Minute:
			return fmt.Sprintf("%.1fs", d.Seconds())
		default:
			return d.Truncate(time.Second).String()
		}
	},
}

func (u *UI) internalError(w http.ResponseWriter, r *http.Request, err error) {
	u.logger.Error("UI request failed", "path", r.URL.Path, "error", err)
	u.render(w, r, http.StatusInternalServerError, "error", errorPage{Title: "Something went wrong", Message: "The error has been logged."})
}

// --- login / logout

type loginData struct {
	Username string
	Next     string
	Error    string
	// SSO labels the single sign-on button ("" when OIDC is off).
	SSO        string
	AdminsOnly bool // password sign-in is for admins only
}

func (u *UI) loginForm(d loginData) loginData {
	if ok, label := u.authn.OIDCEnabled(); ok {
		d.SSO = label
	}
	d.AdminsOnly = u.authn.PasswordsForAdminsOnly()
	return d
}

func (u *UI) loginPage(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if p, _ := auth.FromContext(r.Context()); p != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	u.render(w, r, http.StatusOK, "login", u.loginForm(loginData{Next: next}))
}

func (u *UI) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		u.render(w, r, http.StatusBadRequest, "login", u.loginForm(loginData{Error: "Invalid form submission."}))
		return
	}
	username, next := r.PostForm.Get("username"), safeNext(r.PostForm.Get("next"))
	user, err := u.authn.Login(r.Context(), username, r.PostForm.Get("password"), auth.ClientIP(r))
	switch {
	case errors.Is(err, auth.ErrBadCredentials):
		u.render(w, r, http.StatusUnauthorized, "login", u.loginForm(loginData{Username: username, Next: next, Error: "Incorrect username or password."}))
		return
	case errors.Is(err, auth.ErrRateLimited):
		u.render(w, r, http.StatusTooManyRequests, "login", u.loginForm(loginData{Username: username, Next: next, Error: "Too many failed attempts. Try again in a few minutes."}))
		return
	case errors.Is(err, auth.ErrPasswordLoginOff):
		u.render(w, r, http.StatusForbidden, "login", u.loginForm(loginData{Username: username, Next: next, Error: "Password sign-in is for administrators only. Use single sign-on."}))
		return
	case err != nil:
		u.internalError(w, r, err)
		return
	}
	u.logger.Info("user signed in", "user", user.Username, "ip", auth.ClientIP(r))
	u.svc.AuditLogin(r.Context(), user, "password")
	http.SetCookie(w, u.authn.SessionCookie(user))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (u *UI) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, u.authn.ClearSessionCookie())
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// safeNext only allows local absolute paths as post-login redirects, so the
// login form can't be used as an open redirect.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		return "/"
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil ||
		!strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	return next
}

// requireUser redirects anonymous visitors to the login page.
func requireUser(w http.ResponseWriter, r *http.Request) *auth.Principal {
	p, _ := auth.FromContext(r.Context())
	if p == nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
	}
	return p
}

// --- home

type projectRow struct {
	Name, Description, Role string
}

type homeData struct {
	Projects []projectRow
	BaseURL  string
}

func (u *UI) home(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	ctx := r.Context()
	_, bindings, err := u.svc.Me(ctx)
	if err != nil {
		u.internalError(w, r, err)
		return
	}
	roles := make(map[string]string, len(bindings))
	for _, b := range bindings {
		roles[b.ProjectID] = b.Role
	}
	projects, _, err := u.svc.ListProjects(ctx, store.Page{Limit: store.MaxPageSize})
	if err != nil {
		u.internalError(w, r, err)
		return
	}
	data := homeData{BaseURL: u.baseURL(r)}
	for _, p := range projects {
		data.Projects = append(data.Projects, projectRow{Name: p.Name, Description: p.Description, Role: roles[p.ID]})
	}
	u.render(w, r, http.StatusOK, "home", data)
}

func (u *UI) baseURL(r *http.Request) string {
	if u.publicURL != "" {
		return u.publicURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func hashFS(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write(b)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12], err
}

// oidcLogin sends the browser to the identity provider (SEC-A3).
func (u *UI) oidcLogin(w http.ResponseWriter, r *http.Request) {
	to, err := u.authn.BeginOIDC(r.Context(), w, safeNext(r.URL.Query().Get("next")))
	if err != nil {
		u.logger.Warn("starting single sign-on", "error", err)
		u.render(w, r, http.StatusBadGateway, "error", errorPage{Title: "Single sign-on is unavailable", Message: err.Error()})
		return
	}
	http.Redirect(w, r, to, http.StatusFound)
}

// oidcCallback finishes single sign-on and starts a session.
func (u *UI) oidcCallback(w http.ResponseWriter, r *http.Request) {
	id, next, err := u.authn.FinishOIDC(r.Context(), w, r)
	if err != nil {
		u.logger.Warn("single sign-on failed", "error", err, "ip", auth.ClientIP(r))
		u.render(w, r, http.StatusBadRequest, "error", errorPage{Title: "Single sign-on failed", Message: err.Error()})
		return
	}
	user, err := u.svc.SignInOIDC(r.Context(), id)
	if err != nil {
		e := service.AsError(err)
		if e.Kind == service.KindInternal {
			u.internalError(w, r, err)
			return
		}
		u.render(w, r, http.StatusForbidden, "error", errorPage{Title: "Single sign-on failed", Message: e.Message})
		return
	}
	u.logger.Info("user signed in", "user", user.Username, "method", "oidc", "ip", auth.ClientIP(r))
	u.svc.AuditLogin(r.Context(), user, "oidc")
	http.SetCookie(w, u.authn.SessionCookie(user))
	http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
}

// flash confirms an action on the page the browser is redirected to.
func (u *UI) flash(w http.ResponseWriter, format string, args ...any) {
	u.authn.SetFlash(w, fmt.Sprintf(format, args...))
}

// prettyValue indents an attribute value holding a JSON object or array
// (Ansible inventories store non-string variables as JSON).
func prettyValue(v string) string {
	t := strings.TrimSpace(v)
	if !strings.HasPrefix(t, "{") && !strings.HasPrefix(t, "[") {
		return v
	}
	var out bytes.Buffer
	if json.Indent(&out, []byte(t), "", "  ") != nil {
		return v
	}
	return out.String()
}

// formatTS formats a time (or *time.Time) compactly in loc, with the zone's
// abbreviation.
func formatTS(v any, loc *time.Location) string {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return "-"
		}
		t = *x
	}
	return t.In(loc).Format("Jan 2 15:04:05 MST")
}
