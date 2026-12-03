package ui

import (
	"fmt"
	"net/http"
	"net/url"
	pathpkg "path"
	"slices"
	"strconv"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/inventory/filter"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// The job editor (D-038) has a forms tab and a YAML tab over the same state.
// Structural buttons ("add step", "move up", tab switches) post the whole
// form; the server applies the change and re-renders without saving, so the
// editor works without JavaScript.

type editorData struct {
	Crumbs       []crumb
	New          bool
	Tab          string // "form" or "yaml"
	Name         string
	Description  string
	Spec         jobs.Spec
	YAML         string
	Errors       []service.FieldError
	Notice       string
	Inventories  []string
	Repositories []string
	// JobNames are the project's jobs, for job steps.
	JobNames []string
	// Git is set for a job defined in a repository: the editor downloads
	// the changed file instead of saving (D-113).
	Git *editorGit
	// Project is the project's name.
	Project     string
	OptionTypes []string
	// Credentials by type, for Ansible step pickers.
	VaultCredentials    []string
	RegistryCredentials []string
	CancelURL           string
}

func jobURL(p, j string) string { return projectURL(p) + "/jobs/" + url.PathEscape(j) }

// editorGit is where a job defined in a repository comes from.
type editorGit struct {
	Repo, Path string
}

// gitOrigin returns where an existing job comes from, or nil for a local job.
func (u *UI) gitOrigin(r *http.Request, project, name string) *editorGit {
	if name == "" {
		return nil
	}
	j, err := u.svc.GetJob(r.Context(), project, name)
	if err != nil || !j.Origin.FromGit() {
		return nil
	}
	return &editorGit{Repo: j.OriginRepository, Path: j.Origin.Path}
}

func (u *UI) editorPage(w http.ResponseWriter, r *http.Request, status int, d editorData) {
	pname := r.PathValue("project")
	d.Project = pname
	if !d.New && d.Git == nil {
		d.Git = u.gitOrigin(r, pname, d.Name)
	}
	invs, err := u.svc.ListInventories(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, inv := range invs {
		d.Inventories = append(d.Inventories, inv.Name)
	}
	repos, err := u.svc.ListRepositories(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, repo := range repos {
		d.Repositories = append(d.Repositories, repo.Name)
	}
	if js, err := u.svc.ListJobs(r.Context(), pname); err == nil {
		for _, j := range js {
			if j.Name != d.Name {
				d.JobNames = append(d.JobNames, j.Name)
			}
		}
	}
	creds, err := u.svc.ListCredentials(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, c := range creds {
		switch c.Type {
		case store.CredentialAnsibleVault:
			d.VaultCredentials = append(d.VaultCredentials, c.Name)
		case store.CredentialRegistry:
			d.RegistryCredentials = append(d.RegistryCredentials, c.Name)
		}
	}
	d.OptionTypes = jobs.OptionTypes
	if d.Tab == "" {
		d.Tab = "form"
	}
	if d.New {
		d.CancelURL = projectURL(pname)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: "New job"}}
	} else {
		d.CancelURL = jobURL(pname, d.Name)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Name, URL: d.CancelURL}, {Label: "Edit"}}
	}
	if d.Tab == "yaml" && d.YAML == "" {
		d.YAML = u.toYAML(pname, d)
	}
	u.render(w, r, status, "job_editor", d)
}

func (u *UI) toYAML(project string, d editorData) string {
	b, err := jobs.MarshalYAML(jobs.Document{
		Metadata: jobs.Metadata{Name: d.Name, Project: project, Description: d.Description}, Spec: d.Spec,
	})
	if err != nil {
		return "# could not render YAML: " + err.Error()
	}
	return string(b)
}

func (u *UI) newJob(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	sp := jobs.Spec{Steps: []jobs.Step{{Name: "", Command: ""}}}
	if invs, err := u.svc.ListInventories(r.Context(), r.PathValue("project")); err == nil && len(invs) == 1 {
		sp.Targets.Inventory = invs[0].Name
	}
	sp.Normalize()
	sp.Steps[0].ID = ""
	u.editorPage(w, r, http.StatusOK, editorData{New: true, Spec: sp, Tab: r.URL.Query().Get("tab")})
}

func (u *UI) editJob(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	j, err := u.svc.GetJob(r.Context(), r.PathValue("project"), r.PathValue("job"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.editorPage(w, r, http.StatusOK, editorData{Name: j.Name, Description: j.Description, Spec: j.Spec, Tab: r.URL.Query().Get("tab")})
}

// saveJob handles every editor submission: structural ops, tab switches,
// validation and saving.
func (u *UI) saveJob(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	isNew := r.PathValue("job") == ""
	d := editorData{New: isNew, Tab: r.PostForm.Get("tab")}
	op := r.PostForm.Get("op")

	// Read the current state from whichever tab was showing.
	if d.Tab == "yaml" {
		d.YAML = r.PostForm.Get("yaml")
		doc, err := jobs.ParseYAML([]byte(d.YAML))
		if err != nil {
			d.Errors = []service.FieldError{{Field: "yaml", Message: err.Error()}}
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
		d.Name, d.Description, d.Spec = doc.Metadata.Name, doc.Metadata.Description, doc.Spec
		if !isNew && d.Name != r.PathValue("job") {
			d.Errors = []service.FieldError{{Field: "yaml", Message: fmt.Sprintf("metadata.name can't be changed (it is %s)", r.PathValue("job"))}}
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
		if doc.Metadata.Project != "" && doc.Metadata.Project != pname {
			d.Errors = []service.FieldError{{Field: "yaml", Message: "metadata.project must be " + pname}}
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
	} else {
		var errs []service.FieldError
		d.Name, d.Description, d.Spec, errs = readEditorForm(r)
		if !isNew {
			d.Name = r.PathValue("job")
		}
		if len(errs) > 0 && (op == "save" || op == "validate" || op == "tab-yaml") {
			d.Errors = errs
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
	}

	switch {
	case op == "tab-yaml":
		d.Tab, d.YAML = "yaml", ""
	case op == "tab-form":
		d.Tab, d.YAML = "form", ""
	case op == "add-option":
		d.Spec.Options = append(d.Spec.Options, jobs.Option{Type: jobs.OptionString})
	case op == "add-step":
		d.Spec.Steps = append(d.Spec.Steps, jobs.Step{})
	case strings.HasPrefix(op, "remove-option-"):
		if i, ok := index(op, "remove-option-", len(d.Spec.Options)); ok {
			d.Spec.Options = slices.Delete(d.Spec.Options, i, i+1)
		}
	case strings.HasPrefix(op, "remove-step-"):
		if i, ok := index(op, "remove-step-", len(d.Spec.Steps)); ok {
			d.Spec.Steps = slices.Delete(d.Spec.Steps, i, i+1)
		}
	case strings.HasPrefix(op, "up-step-"):
		if i, ok := index(op, "up-step-", len(d.Spec.Steps)); ok && i > 0 {
			d.Spec.Steps[i-1], d.Spec.Steps[i] = d.Spec.Steps[i], d.Spec.Steps[i-1]
		}
	case strings.HasPrefix(op, "down-step-"):
		if i, ok := index(op, "down-step-", len(d.Spec.Steps)); ok && i < len(d.Spec.Steps)-1 {
			d.Spec.Steps[i+1], d.Spec.Steps[i] = d.Spec.Steps[i], d.Spec.Steps[i+1]
		}
	case op == "validate":
		p, _, err := u.svc.ProjectAccess(r.Context(), pname)
		if err != nil {
			u.fail(w, r, err)
			return
		}
		sp := d.Spec
		validate := u.svc.ValidateJobSpec
		if !isNew && u.gitOrigin(r, pname, d.Name) != nil {
			validate = u.svc.ValidateRepositoryJobSpec
		}
		if err := validate(r.Context(), p, &sp); err != nil {
			if d.Errors = formErrors(err); d.Errors == nil {
				u.fail(w, r, err)
				return
			}
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
		d.Notice = "The job is valid."
	case op == "download" && !isNew:
		path, data, err := u.svc.GitJobFile(r.Context(), pname, d.Name, d.Description, d.Spec)
		if err != nil {
			if d.Errors = formErrors(err); d.Errors == nil {
				u.fail(w, r, err)
				return
			}
			if d.Tab == "yaml" {
				d.YAML = r.PostForm.Get("yaml")
			}
			u.editorPage(w, r, http.StatusBadRequest, d)
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(pathpkg.Base(path), `"`, "")+`"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
		return
	case op == "save":
		var j service.JobView
		var err error
		if isNew {
			j, err = u.svc.CreateJob(r.Context(), pname, service.JobInput{Name: d.Name, Description: d.Description, Spec: d.Spec})
		} else {
			j, err = u.svc.UpdateJob(r.Context(), pname, d.Name, service.JobUpdate{Description: &d.Description, Spec: &d.Spec})
		}
		if err == nil {
			http.Redirect(w, r, jobURL(pname, j.Name), http.StatusSeeOther)
			return
		}
		if d.Errors = formErrors(err); d.Errors == nil {
			u.fail(w, r, err)
			return
		}
		if d.Tab == "yaml" {
			d.YAML = r.PostForm.Get("yaml") // keep the user's text, not a re-render
		}
		u.editorPage(w, r, http.StatusBadRequest, d)
		return
	}
	u.editorPage(w, r, http.StatusOK, d)
}

func index(op, prefix string, n int) (int, bool) {
	i, err := strconv.Atoi(strings.TrimPrefix(op, prefix))
	return i, err == nil && i >= 0 && i < n
}

// readEditorForm parses the forms tab. Field errors use spec paths, so they
// display next to the same inputs as service validation errors.
func readEditorForm(r *http.Request) (name, desc string, sp jobs.Spec, errs []service.FieldError) {
	f := r.PostForm
	get := func(k string) string { return strings.TrimSpace(f.Get(k)) }
	fail := func(path, msg string) { errs = append(errs, service.FieldError{Field: path, Message: msg}) }
	dur := func(path, v string) jobs.Duration {
		var d jobs.Duration
		if err := d.UnmarshalText([]byte(v)); err != nil {
			fail(path, err.Error())
		}
		return d
	}
	num := func(path, v string) int {
		if v == "" {
			return 0
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			fail(path, "must be a whole number")
		}
		return n
	}
	count := func(k string) int { n, _ := strconv.Atoi(f.Get(k)); return min(max(n, 0), 200) }

	name, desc = get("name"), get("description")
	for i := range count("options_count") {
		pre := fmt.Sprintf("opt.%d.", i)
		o := jobs.Option{
			Name: get(pre + "name"), Type: get(pre + "type"), Description: get(pre + "description"),
			Required: f.Get(pre+"required") != "", Default: f.Get(pre + "default"), Pattern: get(pre + "pattern"),
		}
		for _, c := range strings.Split(get(pre+"choices"), ",") {
			if c = strings.TrimSpace(c); c != "" {
				o.Choices = append(o.Choices, c)
			}
		}
		sp.Options = append(sp.Options, o)
	}
	sp.Targets = jobs.Targets{Inventory: get("inventory"), Filter: get("filter")}
	sp.Strategy = jobs.Strategy{
		Parallelism: num("spec.strategy.parallelism", get("parallelism")),
		Order:       get("order"), NodeFailure: get("node_failure"),
	}
	sp.Timeout = dur("spec.timeout", get("timeout"))
	sp.Concurrency = get("concurrency")
	sp.MaxConcurrent = num("spec.max_concurrent", get("max_concurrent"))
	sp.Become, sp.BecomeUser = f.Get("become") != "", get("become_user")
	selector, selErrs := parseKeyValues(f.Get("worker_selector"), "spec.worker_selector")
	errs = append(errs, selErrs...)
	if len(selector) > 0 {
		sp.WorkerSelector = selector
	}
	outputs, outErrs := parseKeyValues(f.Get("outputs"), "spec.outputs")
	errs = append(errs, outErrs...)
	if len(outputs) > 0 {
		sp.Outputs = outputs
	}
	sp.Idempotent = f.Get("idempotent") != ""
	if n := num("spec.retry_lost.attempts", get("retry_lost")); n > 0 {
		sp.RetryLost = &jobs.RetryLost{Attempts: n}
	}

	for i := range count("steps_count") {
		pre := fmt.Sprintf("step.%d.", i)
		path := fmt.Sprintf("spec.steps[%d]", i)
		st := jobs.Step{ID: get(pre + "id"), Name: get(pre + "name"), OnError: get(pre + "on_error"), BecomeUser: get(pre + "become_user")}
		switch get(pre + "kind") {
		case "script":
			st.Script = &jobs.Script{Inline: f.Get(pre + "script"), Interpreter: get(pre + "interpreter"),
				Path: get(pre + "script_path"), Repository: get(pre + "script_repository")}
			for _, a := range strings.Split(f.Get(pre+"args"), "\n") {
				if a = strings.TrimRight(a, "\r"); strings.TrimSpace(a) != "" {
					st.Script.Args = append(st.Script.Args, a)
				}
			}
		case "ansible":
			a := &jobs.Ansible{
				Playbook: get(pre + "playbook"), Repository: get(pre + "repository"), Runtime: get(pre + "runtime"), Image: get(pre + "image"), Pull: get(pre + "pull"),
				Tags: splitList(get(pre + "tags")), SkipTags: splitList(get(pre + "skip_tags")),
				Check: f.Get(pre+"check") != "", Diff: f.Get(pre+"diff") != "",
				Verbosity:        num(path+".ansible.verbosity", get(pre+"verbosity")),
				VaultCredentials: nonEmpty(f[pre+"vault_credentials"]), RegistryCredential: get(pre + "registry_credential"),
			}
			vars, varErrs := parseKeyValues(f.Get(pre+"extra_vars"), path+".ansible.extra_vars")
			errs = append(errs, varErrs...)
			if len(vars) > 0 {
				a.ExtraVars = vars
			}
			st.Ansible = a
		case "job":
			opts, optErrs := parseKeyValues(f.Get(pre+"job_options"), path+".job.options")
			errs = append(errs, optErrs...)
			st.Job = &jobs.JobAction{Name: get(pre + "job")}
			if len(opts) > 0 {
				st.Job.Options = opts
			}
		case "sync":
			st.Sync = &jobs.SyncAction{Repository: get(pre + "sync_repository")}
		case "refresh":
			st.Refresh = &jobs.RefreshAction{Inventory: get(pre + "refresh_inventory")}
		default:
			st.Command = strings.TrimRight(strings.ReplaceAll(f.Get(pre+"command"), "\r\n", "\n"), "\n ")
		}
		st.Timeout = dur(path+".timeout", get(pre+"timeout"))
		if st.OnError == jobs.OnErrorRetry {
			st.Retry = &jobs.Retry{Attempts: num(path+".retry.attempts", get(pre+"retry_attempts")), Delay: dur(path+".retry.delay", get(pre+"retry_delay"))}
		}
		switch get(pre + "become") {
		case "yes":
			st.Become = ptr(true)
		case "no":
			st.Become = ptr(false)
		}
		sp.Steps = append(sp.Steps, st)
	}
	return name, desc, sp, errs
}

func ptr[T any](v T) *T { return &v }

// nonEmpty keeps the non-empty, distinct values of a repeated form field.
func nonEmpty(vals []string) []string {
	var out []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// splitList splits a comma-separated list, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// --- job page and run form

type jobData struct {
	Project    string
	Crumbs     []crumb
	Job        service.JobView
	Access     service.Access
	CanRun     bool
	CanEdit    bool
	Executions []store.Execution
	YAML       string
	Triggers   service.JobTriggers
}

func (u *UI) jobPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname, jname := r.PathValue("project"), r.PathValue("job")
	_, access, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	j, err := u.svc.GetJob(r.Context(), pname, jname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	execs, _, err := u.svc.ListExecutions(r.Context(), pname, service.ExecutionFilter{Job: jname, Limit: 20})
	if err != nil {
		u.fail(w, r, err)
		return
	}
	trig, err := u.svc.ListJobTriggers(r.Context(), pname, jname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.render(w, r, http.StatusOK, "job", jobData{
		Triggers: trig,
		Project:  pname,
		Crumbs:   []crumb{{Label: pname, URL: projectURL(pname)}, {Label: jname}},
		Job:      j, Access: access, CanRun: access.Can(auth.PermExecutionRun), CanEdit: access.Can(auth.PermJobEdit),
		Executions: execs, YAML: u.toYAML(pname, editorData{Name: j.Name, Description: j.Description, Spec: j.Spec}),
	})
}

type runOption struct {
	jobs.Option
	Value  string
	Values []string // selected values for multi-valued options
	Nodes  []string // node-list choices
}

type runData struct {
	Project string
	Crumbs  []crumb
	Job     service.JobView
	Options []runOption
	Errors  []service.FieldError
	// NodeFilter: the job has node-filter options, so the form previews
	// the nodes a run would target.
	NodeFilter bool
}

func (u *UI) runForm(w http.ResponseWriter, r *http.Request, status int, values map[string][]string, errs []service.FieldError) {
	pname, jname := r.PathValue("project"), r.PathValue("job")
	p, _, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	j, err := u.svc.GetJob(r.Context(), pname, jname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := runData{Project: pname, Crumbs: []crumb{{Label: pname, URL: projectURL(pname)}, {Label: jname, URL: jobURL(pname, jname)}, {Label: "Run"}}, Job: j, Errors: errs}
	for _, o := range j.Spec.Options {
		ro := runOption{Option: o, Values: values[o.Name]}
		if o.Type == jobs.OptionSecret {
			ro.Values = nil // secret values are never put back into the form
		} else if v := values[o.Name]; len(v) > 0 {
			// A re-run's values are split at commas; single values may contain them.
			ro.Value = strings.Join(v, ",")
		} else {
			ro.Value = o.Default
			if o.Default != "" {
				ro.Values = strings.Split(o.Default, ",")
			}
		}
		if o.Type == jobs.OptionNodeList {
			nodes, err := u.svc.TargetNodes(r.Context(), p, j.Spec.Targets)
			if err != nil {
				u.fail(w, r, err)
				return
			}
			for _, n := range nodes {
				ro.Nodes = append(ro.Nodes, n.Name)
			}
		}
		d.Options = append(d.Options, ro)
		d.NodeFilter = d.NodeFilter || o.Type == jobs.OptionNodeFilter
	}
	u.render(w, r, status, "job_run", d)
}

// runPreview shows which nodes the run form's node-filter options leave
// of the job's targets.
func (u *UI) runPreview(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname, jname := r.PathValue("project"), r.PathValue("job")
	j, err := u.svc.GetJob(r.Context(), pname, jname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	sp, inv := j.Spec, j.Spec.Targets.Inventory
	var res nodeResults
	options := map[string]string{}
	for _, o := range sp.Options {
		if o.Type != jobs.OptionNodeFilter {
			continue
		}
		f := strings.TrimSpace(r.URL.Query().Get("opt." + o.Name))
		if f == "" {
			f = o.Default
		}
		if _, err := filter.Parse(f); err != nil && res.Error == "" {
			res.Error = fmt.Sprintf("Invalid filter for %s: %v", o.Name, err)
		}
		options[o.Name] = f
	}
	if res.Error == "" {
		targets, err := u.svc.ListNodes(r.Context(), pname, inv, sp.Targets.Filter)
		if err != nil {
			u.fail(w, r, err)
			return
		}
		res.Total = len(targets)
		res.Filter = sp.TargetFilter(options)
		if res.Nodes, err = u.svc.ListNodes(r.Context(), pname, inv, res.Filter); err != nil {
			u.fail(w, r, err)
			return
		}
	}
	u.renderPartial(w, r, "job_run", "run-nodes", res)
}

func (u *UI) runJobPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermExecutionRun); err != nil {
		u.fail(w, r, err)
		return
	}
	// Re-run: prefill from a previous execution (secret values are never prefilled).
	values := map[string][]string{}
	if from := r.URL.Query().Get("from"); from != "" {
		if ex, err := u.svc.GetExecution(r.Context(), r.PathValue("project"), from); err == nil {
			for k, v := range ex.Options {
				if v != "****" && v != "" {
					values[k] = strings.Split(v, ",")
				}
			}
		}
	}
	u.runForm(w, r, http.StatusOK, values, nil)
}

func (u *UI) runJob(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, jname := r.PathValue("project"), r.PathValue("job")
	values := map[string][]string{}
	for k, v := range r.PostForm {
		if name, ok := strings.CutPrefix(k, "opt."); ok {
			values[name] = v
		}
	}
	ex, err := u.svc.RunJob(r.Context(), pname, jname, service.RunInput{Options: values})
	if err == nil {
		http.Redirect(w, r, executionURL(pname, ex.ID), http.StatusSeeOther)
		return
	}
	errs := formErrors(err)
	if errs == nil {
		u.fail(w, r, err)
		return
	}
	u.runForm(w, r, http.StatusBadRequest, values, errs)
}
