package ui

import (
	"fmt"
	"github.com/samkirsch10/command-control/internal/inventory"
	"github.com/samkirsch10/command-control/internal/jobs"
	"gopkg.in/yaml.v3"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

type crumb struct{ Label, URL string }

func projectURL(p string) string { return "/projects/" + p }

// sectionCrumbs are the crumbs of a project section's page ("inventories",
// "credentials", …), to which a page adds its own.
func sectionCrumbs(p, section string) []crumb {
	for _, sec := range projectSections {
		if sec.Key == section {
			return []crumb{{Label: p, URL: projectURL(p)}, {Label: sec.Label, URL: projectURL(p) + sec.Path}}
		}
	}
	return []crumb{{Label: p, URL: projectURL(p)}}
}
func inventoryURL(p, inv string) string { return projectURL(p) + "/inventories/" + url.PathEscape(inv) }
func credentialURL(p, c string) string  { return projectURL(p) + "/credentials/" + url.PathEscape(c) }

// fail renders the right page for a service error on a GET request.
func (u *UI) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch e := service.AsError(err); e.Kind {
	case service.KindUnauthenticated:
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
	case service.KindNotFound:
		u.render(w, r, http.StatusNotFound, "error", errorPage{Title: "Not found", Message: e.Message + "."})
	case service.KindForbidden:
		u.render(w, r, http.StatusForbidden, "error", errorPage{Title: "Not allowed", Message: "Your role in this project doesn't allow this."})
	case service.KindConflict, service.KindValidation:
		u.render(w, r, http.StatusConflict, "error", errorPage{Title: "Can't do that", Message: e.Message + "."})
	case service.KindRateLimited:
		u.render(w, r, http.StatusTooManyRequests, "error", errorPage{Title: "Too many attempts", Message: e.Message + "."})
	default:
		u.internalError(w, r, err)
	}
}

// formErrors returns the field errors of a validation or conflict error, or
// nil if err is some other failure the caller should fail() on.
func formErrors(err error) []service.FieldError {
	switch e := service.AsError(err); e.Kind {
	case service.KindValidation:
		return e.Details
	case service.KindConflict:
		return []service.FieldError{{Message: e.Message}}
	}
	return nil
}

// --- project page

type projectData struct {
	Project store.Project
	Access  service.Access
	Section string // which of projectSections this page is
	// The Members page's forms (project-admins).
	CanManageMembers bool
	Roles            []string
	AddUser          struct{ Username, Role string }
	AddGroup         struct{ Source, Name, Role string }
	MemberErrors     []service.FieldError
	MemberForm       string // "user" or "group": which form MemberErrors belong to
	// UserNames and GroupNames suggest names to global admins, who can
	// list them.
	UserNames, LocalGroups, SSOGroups []string
	Crumbs                            []crumb
	Jobs                              []service.JobView
	Executions                        []store.Execution
	Inventories                       []service.InventoryView
	Credentials                       []store.Credential
	HostKeys                          []store.HostKey
	Members                           []store.RoleBinding
	GroupMembers                      []store.GroupRoleBinding
	Repositories                      []service.RepositoryView
	CanManageRepos                    bool
	CanEditInventory                  bool
	CanManageCredentials              bool
	CanEditJobs                       bool
	CanRun                            bool
	CanAdhoc                          bool
	CanForgetKeys                     bool
}

// projectSection is an entry of the project sidebar.
type projectSection struct {
	Key, Label string
	// Path follows the project's URL ("" for the landing page).
	Path string
}

// projectSections are the project's pages, in sidebar order.
var projectSections = []projectSection{
	{"jobs", "Jobs", ""},
	{"executions", "Executions", "/executions"},
	{"inventories", "Inventories", "/inventories"},
	{"repositories", "Repositories", "/repositories"},
	{"credentials", "Credentials", "/credentials"},
	{"host-keys", "Host keys", "/host-keys"},
	{"members", "Members", "/members"},
}

// projectNav is the sidebar of pages inside a project.
type projectNav struct {
	Project  string
	Section  string // the current section's Key
	Sections []projectSection
}

// navFor returns the project sidebar for a request under /projects/{project}.
func navFor(r *http.Request) *projectNav {
	name := r.PathValue("project")
	if name == "" {
		return nil
	}
	rest := strings.TrimPrefix(r.URL.Path, projectURL(name))
	first, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	section := "jobs" // jobs, run-command, schedules, webhooks, chain-rules
	for _, sec := range projectSections {
		if sec.Path != "" && "/"+first == sec.Path {
			section = sec.Key
		}
	}
	return &projectNav{Project: name, Section: section, Sections: projectSections}
}

// projectPage shows one of a project's pages.
func (u *UI) projectPage(section string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil {
			return
		}
		u.showProject(w, r, section, http.StatusOK, nil)
	}
}

// showProject loads the project and what one of its pages shows; form, if
// set, adds a submitted form's state.
func (u *UI) showProject(w http.ResponseWriter, r *http.Request, section string, status int, form func(*projectData)) {
	{
		ctx, name := r.Context(), r.PathValue("project")
		p, access, err := u.svc.ProjectAccess(ctx, name)
		if err != nil {
			u.fail(w, r, err)
			return
		}
		d := projectData{
			Project: p, Access: access, Section: section,
			CanEditInventory: access.Can(auth.PermInventoryEdit), CanManageCredentials: access.Can(auth.PermCredentialManage),
			CanEditJobs: access.Can(auth.PermJobEdit), CanRun: access.Can(auth.PermExecutionRun),
			CanAdhoc: access.Can(auth.PermAdhocRun), CanForgetKeys: access.Can(auth.PermHostKeyAccept),
			CanManageRepos: access.Can(auth.PermRepositoryManage),
		}
		d.Crumbs = sectionCrumbs(p.Name, section)
		if section == "jobs" {
			d.Crumbs = []crumb{{Label: p.Name}}
		}
		var steps []func() error
		switch section {
		case "jobs":
			steps = []func() error{
				func() (err error) { d.Jobs, err = u.svc.ListJobs(ctx, name); return },
				func() (err error) {
					d.Executions, _, err = u.svc.ListExecutions(ctx, name, service.ExecutionFilter{Limit: 10})
					return
				},
			}
		case "inventories":
			steps = []func() error{func() (err error) { d.Inventories, err = u.svc.ListInventories(ctx, name); return }}
		case "repositories":
			steps = []func() error{func() (err error) { d.Repositories, err = u.svc.ListRepositories(ctx, name); return }}
		case "credentials":
			steps = []func() error{func() (err error) { d.Credentials, err = u.svc.ListCredentials(ctx, name); return }}
		case "host-keys":
			steps = []func() error{func() (err error) { d.HostKeys, err = u.svc.ListHostKeys(ctx, name); return }}
		case "members":
			d.CanManageMembers, d.Roles = access.Can(auth.PermRoleBindingsManage), auth.Roles
			d.AddUser.Role, d.AddGroup.Role, d.AddGroup.Source = store.RoleViewer, store.RoleViewer, store.GroupLocal
			steps = []func() error{
				func() (err error) { d.Members, err = u.svc.ListRoleBindings(ctx, name); return },
				func() (err error) { d.GroupMembers, err = u.svc.ListGroupRoleBindings(ctx, name); return },
				func() error { u.memberSuggestions(r, &d); return nil },
			}
		}
		for _, step := range steps {
			if err = step(); err != nil {
				u.fail(w, r, err)
				return
			}
		}
		if form != nil {
			form(&d)
		}
		u.render(w, r, status, "project", d)
	}
}

// --- inventory page and node filter

type nodeResults struct {
	Filter  string
	Nodes   []service.NodeView
	Total   int
	Error   string
	CanEdit bool
	BaseURL string
}

type inventoryData struct {
	Project   store.Project
	Inventory service.InventoryView
	Crumbs    []crumb
	BaseURL   string
	CanEdit   bool // settings (not for inventories from a repository)
	CanDetach bool
	// CanRefresh runs an Ansible inventory's sync.
	CanRefresh bool
	Results    nodeResults
}

func (u *UI) nodeResults(r *http.Request, project, inventory string, canEdit bool) (nodeResults, error) {
	res := nodeResults{Filter: r.URL.Query().Get("filter"), CanEdit: canEdit, BaseURL: inventoryURL(project, inventory)}
	all, err := u.svc.ListNodes(r.Context(), project, inventory, "")
	if err != nil {
		return res, err
	}
	res.Total = len(all)
	res.Nodes, err = u.svc.ListNodes(r.Context(), project, inventory, res.Filter)
	if e := service.AsError(err); err != nil && e.Kind == service.KindValidation && len(e.Details) > 0 {
		res.Error = "Invalid filter: " + e.Details[0].Message
		return res, nil
	}
	return res, err
}

func (u *UI) inventoryPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	ctx, pname, iname := r.Context(), r.PathValue("project"), r.PathValue("inventory")
	p, access, err := u.svc.ProjectAccess(ctx, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	inv, err := u.svc.GetInventory(ctx, pname, iname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	canEdit := access.Can(auth.PermInventoryEdit)
	canManage := canEdit && (inv.Kind != store.InventoryAnsiblePlugin || access.Can(auth.PermPluginInventoryEdit))
	fromGit := inv.Origin.FromGit()
	// Nodes are edited only in static inventories defined here.
	res, err := u.nodeResults(r, pname, iname, canEdit && !fromGit && inv.Kind == store.InventoryStatic)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	canRefresh := canManage && inv.Kind != store.InventoryStatic
	u.render(w, r, http.StatusOK, "inventory", inventoryData{
		Project: p, Inventory: inv, BaseURL: inventoryURL(pname, iname), CanEdit: canManage && !fromGit, CanDetach: canManage && fromGit,
		CanRefresh: canRefresh, Results: res,
		Crumbs: append(sectionCrumbs(pname, "inventories"), crumb{Label: iname}),
	})
}

// nodesPartial serves the node table for htmx filter updates. Plain browser
// requests are sent to the full inventory page with the same filter.
func (u *UI) nodesPartial(w http.ResponseWriter, r *http.Request) {
	pname, iname := r.PathValue("project"), r.PathValue("inventory")
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, inventoryURL(pname, iname)+"?"+r.URL.RawQuery, http.StatusSeeOther)
		return
	}
	if p, _ := auth.FromContext(r.Context()); p == nil {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, access, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	inv, err := u.svc.GetInventory(r.Context(), pname, iname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	res, err := u.nodeResults(r, pname, iname, access.Can(auth.PermInventoryEdit) && !inv.Origin.FromGit() && inv.Kind == store.InventoryStatic)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderPartial(w, r, "inventory", "node-results", res)
}

// --- inventory forms

type inventoryForm struct {
	Name, Description, HostKeyPolicy, DefaultUsername, DefaultPort, DefaultCredential string
	// Ansible inventories (kind ansible-file or ansible-plugin).
	Kind, Repository, Path, Plugin, Config, RefreshInterval, Runtime, Image, WorkerSelector string
	Credentials, VaultCredentials                                                           []string
}

// formList reads the non-empty, distinct values of a repeated form field.
func formList(r *http.Request, name string) []string { return nonEmpty(r.PostForm[name]) }

// source reads the Ansible source fields.
func (f inventoryForm) source() (inventory.Source, []service.FieldError) {
	var errs []service.FieldError
	src := inventory.Source{
		Repository: f.Repository, Path: f.Path, Plugin: f.Plugin, Runtime: f.Runtime, Image: f.Image,
		Credentials: f.Credentials, VaultCredentials: f.VaultCredentials,
	}
	if strings.TrimSpace(f.Config) != "" {
		if err := yaml.Unmarshal([]byte(f.Config), &src.Config); err != nil {
			errs = append(errs, service.FieldError{Field: "source.config", Message: "must be YAML settings for the plugin: " + err.Error()})
		}
		delete(src.Config, "plugin") // the plugin field names it
	}
	if f.RefreshInterval != "" {
		d, err := time.ParseDuration(f.RefreshInterval)
		if err != nil {
			errs = append(errs, service.FieldError{Field: "source.refresh_interval", Message: "must be a duration such as 15m"})
		}
		src.RefreshInterval = jobs.Duration(d)
	}
	sel, selErrs := parseKeyValues(f.WorkerSelector, "source.worker_selector")
	errs = append(errs, selErrs...)
	if len(sel) > 0 {
		src.WorkerSelector = sel
	}
	return src, errs
}

// sourceForm fills the Ansible source fields of a form.
func sourceForm(f *inventoryForm, s inventory.Source) {
	f.Repository, f.Path, f.Plugin, f.Runtime, f.Image = s.Repository, s.Path, s.Plugin, s.Runtime, s.Image
	f.Credentials, f.VaultCredentials = s.Credentials, s.VaultCredentials
	f.WorkerSelector = formatKeyValues(s.WorkerSelector)
	if s.RefreshInterval != 0 {
		f.RefreshInterval = s.RefreshInterval.String()
	}
	if len(s.Config) > 0 {
		if b, err := yaml.Marshal(s.Config); err == nil {
			f.Config = string(b)
		}
	}
}

type inventoryFormData struct {
	Crumbs      []crumb
	Form        inventoryForm
	Errors      []service.FieldError
	Credentials []string
	// Credentials by type, for the Ansible source's pickers.
	VaultCredentials   []string
	GenericCredentials []string
	Repositories       []string
	Editing            bool
	CancelURL          string
}

func (u *UI) credentialNames(r *http.Request, project string) ([]string, error) {
	creds, err := u.svc.ListCredentials(r.Context(), project)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(creds))
	for i, c := range creds {
		names[i] = c.Name
	}
	return names, nil
}

func (u *UI) inventoryFormPage(w http.ResponseWriter, r *http.Request, status int, d inventoryFormData) {
	pname := r.PathValue("project")
	all, err := u.svc.ListCredentials(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.Credentials = make([]string, len(all))
	for i, c := range all {
		d.Credentials[i] = c.Name
		switch c.Type {
		case store.CredentialAnsibleVault:
			d.VaultCredentials = append(d.VaultCredentials, c.Name)
		case store.CredentialGeneric:
			d.GenericCredentials = append(d.GenericCredentials, c.Name)
		}
	}
	repos, err := u.svc.ListRepositories(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, repo := range repos {
		d.Repositories = append(d.Repositories, repo.Name)
	}
	if d.Form.Kind == "" {
		d.Form.Kind = store.InventoryStatic
	}
	if d.Editing {
		d.CancelURL = inventoryURL(pname, d.Form.Name)
		d.Crumbs = append(sectionCrumbs(pname, "inventories"), crumb{Label: d.Form.Name, URL: d.CancelURL}, crumb{Label: "Settings"})
	} else {
		d.CancelURL = projectURL(pname) + "/inventories"
		d.Crumbs = append(sectionCrumbs(pname, "inventories"), crumb{Label: "New inventory"})
	}
	u.render(w, r, status, "inventory_form", d)
}

func (u *UI) newInventory(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermInventoryEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	u.inventoryFormPage(w, r, http.StatusOK, inventoryFormData{Form: inventoryForm{HostKeyPolicy: store.HostKeyTOFU, DefaultPort: "22"}})
}

func readInventoryForm(r *http.Request) (inventoryForm, *int, []service.FieldError) {
	get := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	f := inventoryForm{
		Name: r.PostForm.Get("name"), Description: r.PostForm.Get("description"), HostKeyPolicy: r.PostForm.Get("host_key_policy"),
		DefaultUsername: r.PostForm.Get("default_username"), DefaultPort: r.PostForm.Get("default_port"),
		DefaultCredential: r.PostForm.Get("default_credential"),
		Kind:              get("kind"), Repository: get("repository"), Path: get("path"), Plugin: get("plugin"), Config: r.PostForm.Get("config"),
		RefreshInterval: get("refresh_interval"), Credentials: formList(r, "credentials"), VaultCredentials: formList(r, "vault_credentials"),
		Runtime: get("runtime"), Image: get("image"), WorkerSelector: r.PostForm.Get("worker_selector"),
	}
	port, err := parsePort(f.DefaultPort)
	if err != nil {
		return f, nil, []service.FieldError{{Field: "default_port", Message: err.Error()}}
	}
	return f, port, nil
}

func (u *UI) createInventory(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	f, port, errs := readInventoryForm(r)
	if errs == nil {
		in := service.InventoryInput{
			Name: f.Name, Description: f.Description, HostKeyPolicy: f.HostKeyPolicy,
			DefaultUsername: f.DefaultUsername, DefaultCredential: f.DefaultCredential, Kind: f.Kind,
		}
		if f.Kind != "" && f.Kind != store.InventoryStatic {
			var srcErrs []service.FieldError
			if in.Source, srcErrs = f.source(); srcErrs != nil {
				u.inventoryFormPage(w, r, http.StatusBadRequest, inventoryFormData{Form: f, Errors: srcErrs})
				return
			}
		}
		if port != nil {
			in.DefaultPort = *port
		}
		inv, err := u.svc.CreateInventory(r.Context(), pname, in)
		if err == nil {
			http.Redirect(w, r, inventoryURL(pname, inv.Name), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.inventoryFormPage(w, r, http.StatusBadRequest, inventoryFormData{Form: f, Errors: errs})
}

func (u *UI) editInventory(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermInventoryEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	inv, err := u.svc.GetInventory(r.Context(), r.PathValue("project"), r.PathValue("inventory"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	form := inventoryForm{
		Name: inv.Name, Description: inv.Description, HostKeyPolicy: inv.HostKeyPolicy, DefaultUsername: inv.DefaultUsername,
		DefaultPort: strconv.Itoa(inv.DefaultPort), DefaultCredential: inv.DefaultCredential, Kind: inv.Kind,
	}
	sourceForm(&form, inv.Source)
	u.inventoryFormPage(w, r, http.StatusOK, inventoryFormData{Editing: true, Form: form})
}

func (u *UI) updateInventory(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, iname := r.PathValue("project"), r.PathValue("inventory")
	f, port, errs := readInventoryForm(r)
	f.Name = iname
	cur, err := u.svc.GetInventory(r.Context(), pname, iname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	f.Kind = cur.Kind
	var src *inventory.Source
	if errs == nil && cur.Kind != store.InventoryStatic {
		s, srcErrs := f.source()
		errs, src = srcErrs, &s
	}
	if errs == nil {
		if port == nil {
			p := 22
			port = &p
		}
		_, err := u.svc.UpdateInventory(r.Context(), pname, iname, service.InventoryUpdate{
			Description: &f.Description, HostKeyPolicy: &f.HostKeyPolicy, DefaultUsername: &f.DefaultUsername,
			DefaultPort: port, DefaultCredential: &f.DefaultCredential, Source: src,
		})
		if err == nil {
			http.Redirect(w, r, inventoryURL(pname, iname), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.inventoryFormPage(w, r, http.StatusBadRequest, inventoryFormData{Editing: true, Form: f, Errors: errs})
}

// --- node forms

type nodeForm struct {
	Name, Hostname, Port, Username, Tags, Attributes, Credential, HostKey string
}

type nodeFormData struct {
	Crumbs      []crumb
	Form        nodeForm
	Errors      []service.FieldError
	Credentials []string
	Inventory   service.InventoryView
	Editing     bool
	CancelURL   string
	DeleteURL   string
}

func (u *UI) nodeFormPage(w http.ResponseWriter, r *http.Request, status int, d nodeFormData) {
	pname, iname := r.PathValue("project"), r.PathValue("inventory")
	inv, err := u.svc.GetInventory(r.Context(), pname, iname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	creds, err := u.credentialNames(r, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.Inventory, d.Credentials, d.CancelURL = inv, creds, inventoryURL(pname, iname)
	label := "Add node"
	if d.Editing {
		label = d.Form.Name
		d.DeleteURL = inventoryURL(pname, iname) + "/nodes/" + d.Form.Name + "/delete"
	}
	d.Crumbs = append(sectionCrumbs(pname, "inventories"), crumb{Label: iname, URL: d.CancelURL}, crumb{Label: label})
	u.render(w, r, status, "node_form", d)
}

func (u *UI) newNode(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermInventoryEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	u.nodeFormPage(w, r, http.StatusOK, nodeFormData{})
}

func readNodeForm(r *http.Request) (nodeForm, *int, []string, map[string]string, []service.FieldError) {
	f := nodeForm{
		Name: r.PostForm.Get("name"), Hostname: r.PostForm.Get("hostname"), Port: r.PostForm.Get("port"),
		Username: r.PostForm.Get("username"), Tags: r.PostForm.Get("tags"), Attributes: r.PostForm.Get("attributes"),
		Credential: r.PostForm.Get("credential"), HostKey: r.PostForm.Get("host_key"),
	}
	var errs []service.FieldError
	port, err := parsePort(f.Port)
	if err != nil {
		errs = append(errs, service.FieldError{Field: "port", Message: err.Error()})
	}
	attrs, attrErrs := parseKeyValues(f.Attributes, "attributes")
	errs = append(errs, attrErrs...)
	return f, port, parseTags(f.Tags), attrs, errs
}

func (u *UI) createNode(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, iname := r.PathValue("project"), r.PathValue("inventory")
	f, port, tags, attrs, errs := readNodeForm(r)
	if errs == nil {
		_, err := u.svc.CreateNode(r.Context(), pname, iname, service.NodeInput{
			Name: f.Name, Hostname: f.Hostname, Port: port, Username: f.Username, Tags: tags,
			Attributes: attrs, Credential: f.Credential, HostKey: f.HostKey,
		})
		if err == nil {
			http.Redirect(w, r, inventoryURL(pname, iname), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.nodeFormPage(w, r, http.StatusBadRequest, nodeFormData{Form: f, Errors: errs})
}

type nodeData struct {
	Project   string
	Inventory service.InventoryView
	Node      service.NodeView
	BaseURL   string // the inventory's
	Crumbs    []crumb
	CanEdit   bool
	// HostKeys are the keys trusted for the node's host and SSH port.
	HostKeys []store.HostKey
}

// nodePage shows one node: its connection settings, tags and attributes.
func (u *UI) nodePage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	ctx, pname, iname := r.Context(), r.PathValue("project"), r.PathValue("inventory")
	_, access, err := u.svc.ProjectAccess(ctx, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	inv, err := u.svc.GetInventory(ctx, pname, iname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	n, err := u.svc.GetNode(ctx, pname, iname, r.PathValue("node"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := nodeData{
		Project: pname, Inventory: inv, Node: n, BaseURL: inventoryURL(pname, iname),
		CanEdit: access.Can(auth.PermInventoryEdit) && !inv.Origin.FromGit() && inv.Kind == store.InventoryStatic,
		Crumbs:  append(sectionCrumbs(pname, "inventories"), crumb{Label: iname, URL: inventoryURL(pname, iname)}, crumb{Label: n.Name}),
	}
	if keys, err := u.svc.ListHostKeys(ctx, pname); err == nil {
		for _, k := range keys {
			if strings.EqualFold(k.Host, n.Hostname) && k.Port == n.EffectivePort {
				d.HostKeys = append(d.HostKeys, k)
			}
		}
	}
	u.render(w, r, http.StatusOK, "node", d)
}

func (u *UI) editNode(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermInventoryEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	n, err := u.svc.GetNode(r.Context(), r.PathValue("project"), r.PathValue("inventory"), r.PathValue("node"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	f := nodeForm{
		Name: n.Name, Hostname: n.Hostname, Username: n.Username, Tags: strings.Join(n.Tags, " "),
		Attributes: formatKeyValues(n.Attributes), Credential: n.Credential, HostKey: n.HostKey,
	}
	if n.Port != nil {
		f.Port = strconv.Itoa(*n.Port)
	}
	u.nodeFormPage(w, r, http.StatusOK, nodeFormData{Editing: true, Form: f})
}

func (u *UI) updateNode(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, iname, nname := r.PathValue("project"), r.PathValue("inventory"), r.PathValue("node")
	f, port, tags, attrs, errs := readNodeForm(r)
	f.Name = nname
	if errs == nil {
		zero := 0
		if port == nil {
			port = &zero // reset to the inventory default
		}
		_, err := u.svc.UpdateNode(r.Context(), pname, iname, nname, service.NodeUpdate{
			Hostname: &f.Hostname, Port: port, Username: &f.Username, Tags: &tags, Attributes: &attrs,
			Credential: &f.Credential, HostKey: &f.HostKey,
		})
		if err == nil {
			http.Redirect(w, r, inventoryURL(pname, iname), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.nodeFormPage(w, r, http.StatusBadRequest, nodeFormData{Editing: true, Form: f, Errors: errs})
}

// --- credentials

type credentialTypesData struct {
	Crumbs []crumb
	Types  []service.CredentialType
}

type credentialFormData struct {
	Crumbs      []crumb
	Type        service.CredentialType
	Name        string
	Description string
	Fields      map[string]string
	SecretKeys  []string
	Errors      []service.FieldError
	Editing     bool
	CanManage   bool
	CancelURL   string
	DeleteURL   string
}

func (u *UI) newCredential(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermCredentialManage); err != nil {
		u.fail(w, r, err)
		return
	}
	pname := r.PathValue("project")
	crumbs := append(sectionCrumbs(pname, "credentials"), crumb{Label: "New credential"})
	t, ok := service.LookupCredentialType(r.URL.Query().Get("type"))
	if !ok {
		u.render(w, r, http.StatusOK, "credential_types", credentialTypesData{Crumbs: crumbs, Types: service.CredentialTypes()})
		return
	}
	u.render(w, r, http.StatusOK, "credential_form", credentialFormData{
		Crumbs: crumbs, Type: t, Fields: map[string]string{}, CanManage: true, CancelURL: projectURL(pname) + "/credentials",
	})
}

// readCredentialForm collects field.*, secret.*, remove_secret and the
// generic NAME=value textarea. For updates, empty non-secret fields remove
// the value and blank secret inputs keep the stored secret.
func readCredentialForm(r *http.Request, t service.CredentialType) (fields, secretValues map[string]string, errs []service.FieldError) {
	fields, secretValues = map[string]string{}, map[string]string{}
	for _, f := range t.Fields {
		if f.Secret {
			if v := r.PostForm.Get("secret." + f.Name); v != "" {
				secretValues[f.Name] = v
			}
		} else {
			fields[f.Name] = strings.TrimSpace(r.PostForm.Get("field." + f.Name))
		}
	}
	for _, name := range r.PostForm["remove_secret"] {
		if _, set := secretValues[name]; !set {
			secretValues[name] = ""
		}
	}
	if t.FreeformSecrets {
		kv, kvErrs := parseKeyValues(r.PostForm.Get("freeform"), "secrets")
		maps.Copy(secretValues, kv)
		errs = kvErrs
	}
	return fields, secretValues, errs
}

func (u *UI) createCredential(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	t, ok := service.LookupCredentialType(r.PostForm.Get("type"))
	if !ok {
		http.Redirect(w, r, projectURL(pname)+"/credentials/new", http.StatusSeeOther)
		return
	}
	fields, secretValues, errs := readCredentialForm(r, t)
	name, desc := r.PostForm.Get("name"), r.PostForm.Get("description")
	if errs == nil {
		c, err := u.svc.CreateCredential(r.Context(), pname, service.CredentialInput{
			Name: name, Type: t.Name, Description: desc, Fields: fields, Secrets: secretValues,
		})
		if err == nil {
			http.Redirect(w, r, credentialURL(pname, c.Name), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	// Secrets are never echoed back into the form.
	u.render(w, r, http.StatusBadRequest, "credential_form", credentialFormData{
		Crumbs: append(sectionCrumbs(pname, "credentials"), crumb{Label: "New credential"}),
		Type:   t, Name: name, Description: desc, Fields: fields, Errors: errs, CanManage: true, CancelURL: projectURL(pname) + "/credentials",
	})
}

func (u *UI) credentialPage(w http.ResponseWriter, r *http.Request, status int, errs []service.FieldError) {
	pname, cname := r.PathValue("project"), r.PathValue("credential")
	_, access, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	c, err := u.svc.GetCredential(r.Context(), pname, cname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	t, _ := service.LookupCredentialType(c.Type)
	u.render(w, r, status, "credential_form", credentialFormData{
		Crumbs: append(sectionCrumbs(pname, "credentials"), crumb{Label: c.Name}),
		Type:   t, Name: c.Name, Description: c.Description, Fields: c.Fields, SecretKeys: c.SecretKeys, Errors: errs,
		Editing: true, CanManage: access.Can(auth.PermCredentialManage),
		CancelURL: projectURL(pname) + "/credentials", DeleteURL: credentialURL(pname, c.Name) + "/delete",
	})
}

func (u *UI) showCredential(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.credentialPage(w, r, http.StatusOK, nil)
}

func (u *UI) updateCredential(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, cname := r.PathValue("project"), r.PathValue("credential")
	c, err := u.svc.GetCredential(r.Context(), pname, cname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	t, _ := service.LookupCredentialType(c.Type)
	fields, secretValues, errs := readCredentialForm(r, t)
	if errs == nil {
		desc := r.PostForm.Get("description")
		_, err := u.svc.UpdateCredential(r.Context(), pname, cname, service.CredentialUpdate{
			Description: &desc, Fields: fields, Secrets: secretValues,
		})
		if err == nil {
			http.Redirect(w, r, projectURL(pname)+"/credentials", http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.credentialPage(w, r, http.StatusBadRequest, errs)
}

// --- deletes

type confirmData struct {
	Crumbs                                   []crumb
	Title, Message, Button, CancelURL, Error string
}

type deletion struct {
	perm    auth.Permission
	confirm func(r *http.Request) (confirmData, error)
	do      func(r *http.Request) error
	done    func(r *http.Request) string
}

func (u *UI) deletePage(d deletion) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil {
			return
		}
		// Admin pages have no project; their confirm checks access.
		if d.perm != "" {
			if _, err := u.requirePerm(r, d.perm); err != nil {
				u.fail(w, r, err)
				return
			}
		}
		data, err := d.confirm(r)
		if err != nil {
			u.fail(w, r, err)
			return
		}
		u.render(w, r, http.StatusOK, "confirm", data)
	}
}

func (u *UI) deleteAction(d deletion) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil {
			return
		}
		// The confirm page's title names what goes, before it's gone.
		var done string
		if c, err := d.confirm(r); err == nil {
			done = doneMessage(c.Title)
		}
		err := d.do(r)
		if err == nil {
			if done != "" {
				u.flash(w, "%s", done)
			}
			http.Redirect(w, r, d.done(r), http.StatusSeeOther)
			return
		}
		if e := service.AsError(err); e.Kind == service.KindConflict {
			data, cerr := d.confirm(r)
			if cerr != nil {
				u.fail(w, r, cerr)
				return
			}
			data.Error = e.Message
			u.render(w, r, http.StatusConflict, "confirm", data)
			return
		}
		u.fail(w, r, err)
	}
}

func (u *UI) jobDeletion() deletion {
	return deletion{
		perm: auth.PermJobEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, j := r.PathValue("project"), r.PathValue("job")
			_, err := u.svc.GetJob(r.Context(), p, j)
			return confirmData{
				Crumbs: []crumb{{Label: p, URL: projectURL(p)}, {Label: j, URL: jobURL(p, j)}, {Label: "Delete"}},
				Title:  "Delete job " + j + "?", Button: "Delete job", CancelURL: jobURL(p, j),
				Message: "The job definition is removed. Its execution history is kept.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteJob(r.Context(), r.PathValue("project"), r.PathValue("job"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) },
	}
}

func (u *UI) deletions() (inventory, node, credential deletion) {
	inventory = deletion{
		perm: auth.PermInventoryEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, i := r.PathValue("project"), r.PathValue("inventory")
			inv, err := u.svc.GetInventory(r.Context(), p, i)
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "inventories"), crumb{Label: i, URL: inventoryURL(p, i)}, crumb{Label: "Delete"}),
				Title:  "Delete inventory " + i + "?", Button: "Delete inventory", CancelURL: inventoryURL(p, i),
				Message: fmt.Sprintf("This removes the inventory and its %d nodes. It cannot be undone.", inv.NodeCount),
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteInventory(r.Context(), r.PathValue("project"), r.PathValue("inventory"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) + "/inventories" },
	}
	node = deletion{
		perm: auth.PermInventoryEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, i, n := r.PathValue("project"), r.PathValue("inventory"), r.PathValue("node")
			_, err := u.svc.GetNode(r.Context(), p, i, n)
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "inventories"), crumb{Label: i, URL: inventoryURL(p, i)}, crumb{Label: n}),
				Title:  "Remove node " + n + "?", Button: "Remove node", CancelURL: inventoryURL(p, i),
				Message: "The node is removed from the inventory.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteNode(r.Context(), r.PathValue("project"), r.PathValue("inventory"), r.PathValue("node"))
		},
		done: func(r *http.Request) string { return inventoryURL(r.PathValue("project"), r.PathValue("inventory")) },
	}
	credential = deletion{
		perm: auth.PermCredentialManage,
		confirm: func(r *http.Request) (confirmData, error) {
			p, c := r.PathValue("project"), r.PathValue("credential")
			_, err := u.svc.GetCredential(r.Context(), p, c)
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "credentials"), crumb{Label: c, URL: credentialURL(p, c)}, crumb{Label: "Delete"}),
				Title:  "Delete credential " + c + "?", Button: "Delete credential", CancelURL: credentialURL(p, c),
				Message: "Its secrets are destroyed. It cannot be undone.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteCredential(r.Context(), r.PathValue("project"), r.PathValue("credential"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) + "/credentials" },
	}
	return
}

// --- helpers

// requirePerm checks the caller's permission in the request's project, so
// forms the caller can't submit aren't shown at all.
func (u *UI) requirePerm(r *http.Request, perm auth.Permission) (service.Access, error) {
	_, access, err := u.svc.ProjectAccess(r.Context(), r.PathValue("project"))
	if err == nil && !access.Can(perm) {
		err = &service.Error{Kind: service.KindForbidden, Code: "forbidden", Message: "forbidden"}
	}
	return access, err
}

func parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form submission", http.StatusBadRequest)
		return false
	}
	return true
}

func parsePort(s string) (*int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return nil, fmt.Errorf("must be a number")
	}
	return &n, nil
}

func parseTags(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' })
}

// parseKeyValues parses one key=value per line; blank lines are ignored.
func parseKeyValues(s, field string) (map[string]string, []service.FieldError) {
	out := map[string]string{}
	var errs []service.FieldError
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) == "" {
			errs = append(errs, service.FieldError{Field: field, Message: fmt.Sprintf("line %d: expected key=value", i+1)})
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, errs
}

func formatKeyValues(m map[string]string) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		fmt.Fprintf(&b, "%s=%s\n", k, m[k])
	}
	return b.String()
}

// doneMessage turns a confirm page's question into a confirmation:
// "Delete job deploy?" becomes "Deleted job deploy." (D-109).
func doneMessage(title string) string {
	q := strings.TrimSuffix(title, "?")
	for _, verb := range []string{"Delete", "Remove", "Revoke", "Forget"} {
		if rest, ok := strings.CutPrefix(q, verb+" "); ok {
			past := verb + "d"
			if !strings.HasSuffix(verb, "e") {
				past = verb + "ed"
			}
			if verb == "Forget" {
				past = "Forgot"
			}
			return past + " " + rest + "."
		}
	}
	return ""
}

// exportYAML downloads resources as YAML documents (D-112): everything, or
// the ?resource=kind/name ones.
func (u *UI) exportYAML(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname := r.PathValue("project")
	out, err := u.svc.Export(r.Context(), pname, r.URL.Query()["resource"])
	if err != nil {
		u.fail(w, r, err)
		return
	}
	file := pname
	if refs := r.URL.Query()["resource"]; len(refs) == 1 {
		if _, name, ok := strings.Cut(refs[0], "/"); ok {
			file = nonSlug.ReplaceAllString(strings.ToLower(name), "-")
		}
	}
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.Trim(file, "-")+`.yaml"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, out)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)
