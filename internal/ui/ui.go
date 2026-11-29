// Package ui serves the server-rendered web UI: html/template plus htmx,
// with every asset embedded in the binary (D-006). Handlers call
// internal/service, the same layer the REST API uses.
package ui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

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
	pages        map[string]*template.Template
	assetVersion string
}

// New parses the templates. publicURL (http.public_url) is used in hints
// shown to users; if empty, it is derived from the request.
func New(svc *service.Service, authn *auth.Authenticator, logger *slog.Logger, publicURL string) (*UI, error) {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	pages := map[string]*template.Template{}
	for _, name := range []string{
		"login", "home", "error", "project", "inventory", "inventory_form", "node_form",
		"credential_types", "credential_form", "confirm",
	} {
		t, err := template.New(name).Funcs(funcs).ParseFS(templateFiles,
			"templates/layout.html", "templates/partials.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	version, err := hashFS(staticFiles)
	if err != nil {
		return nil, err
	}
	return &UI{
		svc: svc, authn: authn, logger: logger, publicURL: strings.TrimRight(publicURL, "/"),
		pages: pages, assetVersion: version,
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
	mux.HandleFunc("GET /login", u.loginPage)
	mux.HandleFunc("POST /login", u.login)
	mux.HandleFunc("POST /logout", u.logout)
	mux.HandleFunc("GET /{$}", u.home)

	const proj = "/projects/{project}"
	const inv = proj + "/inventories/{inventory}"
	const node = inv + "/nodes/{node}"
	const cred = proj + "/credentials/{credential}"
	delInv, delNode, delCred := u.deletions()
	mux.HandleFunc("GET "+proj, u.projectPage)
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
	mux.HandleFunc("GET "+node+"/edit", u.editNode)
	mux.HandleFunc("POST "+node+"/edit", u.updateNode)
	mux.HandleFunc("GET "+node+"/delete", u.deletePage(delNode))
	mux.HandleFunc("POST "+node+"/delete", u.deleteAction(delNode))
	mux.HandleFunc("GET "+proj+"/credentials/new", u.newCredential)
	mux.HandleFunc("POST "+proj+"/credentials/new", u.createCredential)
	mux.HandleFunc("GET "+cred, u.showCredential)
	mux.HandleFunc("POST "+cred, u.updateCredential)
	mux.HandleFunc("GET "+cred+"/delete", u.deletePage(delCred))
	mux.HandleFunc("POST "+cred+"/delete", u.deleteAction(delCred))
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
	Data         any
	AssetVersion string
}

type errorPage struct{ Title, Message string }

func (u *UI) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	var user *store.User
	if p, _ := auth.FromContext(r.Context()); p != nil {
		user = &p.User
	}
	var buf bytes.Buffer
	if err := u.pages[name].ExecuteTemplate(&buf, "layout", page{User: user, Data: data, AssetVersion: u.assetVersion}); err != nil {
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
	if err := u.pages[page].ExecuteTemplate(&buf, name, data); err != nil {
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
	"has":   slices.Contains[[]string],
	"lower": strings.ToLower,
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
}

func (u *UI) loginPage(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.URL.Query().Get("next"))
	if p, _ := auth.FromContext(r.Context()); p != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	u.render(w, r, http.StatusOK, "login", loginData{Next: next})
}

func (u *UI) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		u.render(w, r, http.StatusBadRequest, "login", loginData{Error: "Invalid form submission."})
		return
	}
	username, next := r.PostForm.Get("username"), safeNext(r.PostForm.Get("next"))
	user, err := u.authn.Login(r.Context(), username, r.PostForm.Get("password"), auth.ClientIP(r))
	switch {
	case errors.Is(err, auth.ErrBadCredentials):
		u.render(w, r, http.StatusUnauthorized, "login", loginData{Username: username, Next: next, Error: "Incorrect username or password."})
		return
	case errors.Is(err, auth.ErrRateLimited):
		u.render(w, r, http.StatusTooManyRequests, "login", loginData{Username: username, Next: next, Error: "Too many failed attempts. Try again in a few minutes."})
		return
	case err != nil:
		u.internalError(w, r, err)
		return
	}
	u.logger.Info("user signed in", "user", user.Username, "ip", auth.ClientIP(r))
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
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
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
