package ui

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
	"github.com/samkirsch10/command-control/internal/triggers"
)

func scheduleURL(p, s string) string  { return projectURL(p) + "/schedules/" + url.PathEscape(s) }
func webhookURL(p, w string) string   { return projectURL(p) + "/webhooks/" + url.PathEscape(w) }
func chainRuleURL(p, c string) string { return projectURL(p) + "/chain-rules/" + url.PathEscape(c) }

// optionField is a job option in a trigger form.
type optionField struct {
	jobs.Option
	Value string
}

// optionFields lists a job's options with the values a trigger sets.
// Schedules can't set secret options (their values are stored as is).
func optionFields(sp jobs.Spec, values map[string]string, secrets bool) []optionField {
	var out []optionField
	for _, o := range sp.Options {
		if o.Type == jobs.OptionSecret && !secrets {
			continue
		}
		out = append(out, optionField{Option: o, Value: values[o.Name]})
	}
	return out
}

// readOptions reads opt.<name> fields for a job's options.
func readOptions(r *http.Request, sp jobs.Spec) map[string]string {
	out := map[string]string{}
	for _, o := range sp.Options {
		if v := strings.TrimSpace(r.PostForm.Get("opt." + o.Name)); v != "" {
			out[o.Name] = v
		}
	}
	return out
}

// jobSpecOrEmpty returns a job's spec, or an empty one if it can't be read
// (the form then shows the validation error).
func (u *UI) jobSpecOrEmpty(r *http.Request, project, job string) jobs.Spec {
	if job == "" {
		return jobs.Spec{}
	}
	j, err := u.svc.GetJob(r.Context(), project, job)
	if err != nil {
		return jobs.Spec{}
	}
	return j.Spec
}

func (u *UI) setEnabled(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil || !parseForm(w, r) {
			return
		}
		p, enabled := r.PathValue("project"), r.PostForm.Get("enabled") == "1"
		var err error
		var to string
		switch kind {
		case "schedule":
			_, err = u.svc.SetScheduleEnabled(r.Context(), p, r.PathValue("schedule"), enabled)
			to = scheduleURL(p, r.PathValue("schedule"))
		case "webhook":
			_, err = u.svc.SetWebhookEnabled(r.Context(), p, r.PathValue("webhook"), enabled)
			to = webhookURL(p, r.PathValue("webhook"))
		default:
			var v service.ChainRuleView
			v, err = u.svc.SetChainRuleEnabled(r.Context(), p, r.PathValue("rule"), enabled)
			to = jobURL(p, v.Spec.From)
		}
		if err != nil {
			u.fail(w, r, err)
			return
		}
		if back := safeNext(r.PostForm.Get("back")); back != "/" {
			to = back
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

func (u *UI) detachTrigger(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil || !parseForm(w, r) {
			return
		}
		p := r.PathValue("project")
		var err error
		var to string
		switch kind {
		case "schedule":
			err, to = u.svc.DetachSchedule(r.Context(), p, r.PathValue("schedule")), scheduleURL(p, r.PathValue("schedule"))
		case "webhook":
			err, to = u.svc.DetachWebhook(r.Context(), p, r.PathValue("webhook")), webhookURL(p, r.PathValue("webhook"))
		default:
			err, to = u.svc.DetachChainRule(r.Context(), p, r.PathValue("rule")), chainRuleURL(p, r.PathValue("rule"))+"/edit"
		}
		if err != nil {
			u.fail(w, r, err)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

// --- schedules

type scheduleData struct {
	Crumbs   []crumb
	Project  string
	Schedule service.ScheduleView
	Events   []store.ScheduleEvent
	CanEdit  bool
}

func (u *UI) schedulePage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	ctx, pname, name := r.Context(), r.PathValue("project"), r.PathValue("schedule")
	_, access, err := u.svc.ProjectAccess(ctx, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := scheduleData{Project: pname, CanEdit: access.Can(auth.PermJobEdit)}
	if d.Schedule, err = u.svc.GetSchedule(ctx, pname, name); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Events, err = u.svc.ScheduleEvents(ctx, pname, name, 50); err != nil {
		u.fail(w, r, err)
		return
	}
	d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Schedule.Spec.Job, URL: jobURL(pname, d.Schedule.Spec.Job)}, {Label: "Schedule " + name}}
	u.render(w, r, http.StatusOK, "schedule", d)
}

type scheduleFormData struct {
	Crumbs      []crumb
	Project     string
	Editing     bool
	Name        string
	Description string
	Spec        triggers.ScheduleSpec
	Options     []optionField
	Upcoming    []time.Time
	Errors      []service.FieldError
	CancelURL   string
}

func (u *UI) scheduleForm(w http.ResponseWriter, r *http.Request, status int, d scheduleFormData) {
	pname := r.PathValue("project")
	d.Project = pname
	if d.Spec.Cron != "" {
		d.Upcoming = d.Spec.Next(time.Now(), 5)
	}
	if d.Editing {
		d.CancelURL = scheduleURL(pname, d.Name)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Spec.Job, URL: jobURL(pname, d.Spec.Job)}, {Label: d.Name, URL: d.CancelURL}, {Label: "Edit"}}
	} else {
		d.CancelURL = jobURL(pname, d.Spec.Job)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Spec.Job, URL: d.CancelURL}, {Label: "New schedule"}}
	}
	u.render(w, r, status, "schedule_form", d)
}

func (u *UI) newSchedule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	job := r.URL.Query().Get("job")
	j, err := u.svc.GetJob(r.Context(), r.PathValue("project"), job)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	spec := triggers.ScheduleSpec{Job: j.Name}
	spec.Normalize()
	spec.Cron = ""
	u.scheduleForm(w, r, http.StatusOK, scheduleFormData{Spec: spec, Options: optionFields(j.Spec, nil, false)})
}

func readScheduleForm(r *http.Request, job string, sp jobs.Spec) scheduleFormData {
	f := r.PostForm
	enabled := f.Get("enabled") == "1"
	spec := triggers.ScheduleSpec{
		Job: job, Cron: strings.TrimSpace(f.Get("cron")), Timezone: strings.TrimSpace(f.Get("timezone")),
		Options: readOptions(r, sp), Enabled: &enabled, Misfire: f.Get("misfire"),
	}
	var errs []service.FieldError
	if g := strings.TrimSpace(f.Get("misfire_grace")); g != "" {
		d, err := time.ParseDuration(g)
		if err != nil {
			errs = append(errs, service.FieldError{Field: "spec.misfire_grace", Message: "a duration such as 30m or 2h"})
		}
		spec.MisfireGrace = jobs.Duration(d)
	}
	return scheduleFormData{Name: strings.TrimSpace(f.Get("name")), Description: f.Get("description"), Spec: spec,
		Options: optionFields(sp, spec.Options, false), Errors: errs}
}

func (u *UI) createSchedule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, job := r.PathValue("project"), r.PostForm.Get("job")
	d := readScheduleForm(r, job, u.jobSpecOrEmpty(r, pname, job))
	if d.Errors == nil {
		_, err := u.svc.CreateSchedule(r.Context(), pname, service.ScheduleInput{Name: d.Name, Description: d.Description, Spec: d.Spec})
		if err == nil {
			http.Redirect(w, r, scheduleURL(pname, d.Name), http.StatusSeeOther)
			return
		}
		if d.Errors = formErrors(err); d.Errors == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.scheduleForm(w, r, http.StatusBadRequest, d)
}

func (u *UI) editSchedule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	pname := r.PathValue("project")
	v, err := u.svc.GetSchedule(r.Context(), pname, r.PathValue("schedule"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.scheduleForm(w, r, http.StatusOK, scheduleFormData{Editing: true, Name: v.Name, Description: v.Description, Spec: v.Spec,
		Options: optionFields(u.jobSpecOrEmpty(r, pname, v.Spec.Job), v.Spec.Options, false)})
}

func (u *UI) updateSchedule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, name := r.PathValue("project"), r.PathValue("schedule")
	cur, err := u.svc.GetSchedule(r.Context(), pname, name)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := readScheduleForm(r, cur.Spec.Job, u.jobSpecOrEmpty(r, pname, cur.Spec.Job))
	d.Name, d.Editing = name, true
	if d.Errors == nil {
		_, err := u.svc.UpdateSchedule(r.Context(), pname, name, service.ScheduleInput{Description: d.Description, Spec: d.Spec})
		if err == nil {
			http.Redirect(w, r, scheduleURL(pname, name), http.StatusSeeOther)
			return
		}
		if d.Errors = formErrors(err); d.Errors == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.scheduleForm(w, r, http.StatusBadRequest, d)
}

// schedulePreview renders the next fire times while the form is edited.
func (u *UI) schedulePreview(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	q := r.URL.Query()
	spec := triggers.ScheduleSpec{Cron: q.Get("cron"), Timezone: q.Get("timezone")}
	spec.Normalize()
	d := scheduleFormData{Spec: spec}
	for _, p := range spec.Validate("spec") {
		if p.Path == "spec.cron" || p.Path == "spec.timezone" {
			d.Errors = append(d.Errors, service.FieldError{Field: p.Path, Message: p.Message})
		}
	}
	if d.Errors == nil {
		d.Upcoming = spec.Next(time.Now(), 5)
	}
	u.renderPartial(w, r, "schedule_form", "schedule-preview", d)
}

// --- webhooks

type webhookData struct {
	Crumbs     []crumb
	Project    string
	Webhook    service.WebhookView
	Deliveries []store.WebhookDelivery
	URL        string
	// Secret is shown once, after creating or rotating it.
	Secret  string
	CanEdit bool
}

func (u *UI) webhookPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderWebhook(w, r, r.PathValue("webhook"), "")
}

func (u *UI) renderWebhook(w http.ResponseWriter, r *http.Request, name, secret string) {
	ctx, pname := r.Context(), r.PathValue("project")
	_, access, err := u.svc.ProjectAccess(ctx, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := webhookData{Project: pname, CanEdit: access.Can(auth.PermJobEdit), Secret: secret}
	if d.Webhook, err = u.svc.GetWebhook(ctx, pname, name); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Deliveries, err = u.svc.WebhookDeliveries(ctx, pname, name, 50); err != nil {
		u.fail(w, r, err)
		return
	}
	d.URL = u.baseURL(r) + d.Webhook.Path
	d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Webhook.Spec.Job, URL: jobURL(pname, d.Webhook.Spec.Job)}, {Label: "Webhook " + name}}
	u.render(w, r, http.StatusOK, "webhook", d)
}

func (u *UI) rotateHookSecret(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	secret, err := u.svc.RotateHookSecret(r.Context(), r.PathValue("project"), r.PathValue("webhook"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderWebhook(w, r, r.PathValue("webhook"), secret)
}

// filterRow is one webhook filter in the form.
type filterRow struct {
	Value, Op, Arg string
}

// Filter operators in the form; "absent" is exists: false.
var filterOps = []string{"equals", "not_equals", "matches", "exists", "absent"}

type webhookFormData struct {
	Crumbs      []crumb
	Project     string
	Editing     bool
	Name        string
	Description string
	Spec        triggers.WebhookSpec
	// UseCredential reads the secret from a credential, rather than a
	// generated one.
	UseCredential bool
	Credentials   []string // generic credentials
	Filters       []filterRow
	Ops           []string
	Options       []optionField
	Errors        []service.FieldError
	CancelURL     string
}

func filterRows(fs []store.WebhookFilter) []filterRow {
	var out []filterRow
	for _, f := range fs {
		row := filterRow{Value: f.Value}
		switch {
		case f.Equals != nil:
			row.Op, row.Arg = "equals", *f.Equals
		case f.NotEquals != nil:
			row.Op, row.Arg = "not_equals", *f.NotEquals
		case f.Matches != nil:
			row.Op, row.Arg = "matches", *f.Matches
		case f.Exists != nil && *f.Exists:
			row.Op = "exists"
		default:
			row.Op = "absent"
		}
		out = append(out, row)
	}
	return out
}

func (u *UI) webhookForm(w http.ResponseWriter, r *http.Request, status int, d webhookFormData) {
	pname := r.PathValue("project")
	d.Project, d.Ops = pname, filterOps
	creds, err := u.svc.ListCredentials(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, c := range creds {
		if c.Type == store.CredentialGeneric {
			d.Credentials = append(d.Credentials, c.Name)
		}
	}
	// Room for two more filters.
	d.Filters = append(d.Filters, filterRow{Op: "equals"}, filterRow{Op: "equals"})
	if d.Editing {
		d.CancelURL = webhookURL(pname, d.Name)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Spec.Job, URL: jobURL(pname, d.Spec.Job)}, {Label: d.Name, URL: d.CancelURL}, {Label: "Edit"}}
	} else {
		d.CancelURL = jobURL(pname, d.Spec.Job)
		d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Spec.Job, URL: d.CancelURL}, {Label: "New webhook"}}
	}
	u.render(w, r, status, "webhook_form", d)
}

func (u *UI) newWebhook(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	j, err := u.svc.GetJob(r.Context(), r.PathValue("project"), r.URL.Query().Get("job"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	spec := triggers.WebhookSpec{Job: j.Name}
	spec.Normalize()
	u.webhookForm(w, r, http.StatusOK, webhookFormData{Spec: spec, Options: optionFields(j.Spec, nil, true)})
}

func readWebhookForm(r *http.Request, job string, sp jobs.Spec) webhookFormData {
	f := r.PostForm
	enabled := f.Get("enabled") == "1"
	d := webhookFormData{Name: strings.TrimSpace(f.Get("name")), Description: f.Get("description"), UseCredential: f.Get("secret_source") == "credential"}
	d.Spec = triggers.WebhookSpec{Job: job, Options: readOptions(r, sp), Enabled: &enabled,
		Auth: triggers.WebhookAuth{Type: f.Get("auth_type"), Header: strings.TrimSpace(f.Get("auth_header"))}}
	if d.UseCredential {
		d.Spec.Auth.Credential, d.Spec.Auth.Key = f.Get("credential"), strings.TrimSpace(f.Get("key"))
	}
	values, ops, args := f["filter_value"], f["filter_op"], f["filter_arg"]
	for i, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || i >= len(ops) || i >= len(args) {
			continue
		}
		row := filterRow{Value: v, Op: ops[i], Arg: args[i]}
		d.Filters = append(d.Filters, row)
		fl := store.WebhookFilter{Value: v}
		arg := args[i]
		switch row.Op {
		case "not_equals":
			fl.NotEquals = &arg
		case "matches":
			fl.Matches = &arg
		case "exists", "absent":
			b := row.Op == "exists"
			fl.Exists = &b
		default:
			fl.Equals = &arg
		}
		d.Spec.Filters = append(d.Spec.Filters, fl)
	}
	d.Options = optionFields(sp, d.Spec.Options, true)
	return d
}

func (u *UI) createWebhook(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, job := r.PathValue("project"), r.PostForm.Get("job")
	d := readWebhookForm(r, job, u.jobSpecOrEmpty(r, pname, job))
	v, secret, err := u.svc.CreateWebhook(r.Context(), pname, service.WebhookInput{Name: d.Name, Description: d.Description, Spec: d.Spec})
	if err == nil {
		if secret != "" {
			u.renderWebhook(w, r, v.Name, secret)
			return
		}
		http.Redirect(w, r, webhookURL(pname, v.Name), http.StatusSeeOther)
		return
	}
	if d.Errors = formErrors(err); d.Errors == nil {
		u.fail(w, r, err)
		return
	}
	u.webhookForm(w, r, http.StatusBadRequest, d)
}

func (u *UI) editWebhook(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	pname := r.PathValue("project")
	v, err := u.svc.GetWebhook(r.Context(), pname, r.PathValue("webhook"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.webhookForm(w, r, http.StatusOK, webhookFormData{Editing: true, Name: v.Name, Description: v.Description, Spec: v.Spec,
		UseCredential: v.Spec.Auth.Credential != "", Filters: filterRows(v.Spec.Filters),
		Options: optionFields(u.jobSpecOrEmpty(r, pname, v.Spec.Job), v.Spec.Options, true)})
}

func (u *UI) updateWebhook(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, name := r.PathValue("project"), r.PathValue("webhook")
	cur, err := u.svc.GetWebhook(r.Context(), pname, name)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := readWebhookForm(r, cur.Spec.Job, u.jobSpecOrEmpty(r, pname, cur.Spec.Job))
	d.Name, d.Editing = name, true
	_, secret, err := u.svc.UpdateWebhook(r.Context(), pname, name, service.WebhookInput{Description: d.Description, Spec: d.Spec})
	if err == nil {
		if secret != "" {
			u.renderWebhook(w, r, name, secret)
			return
		}
		http.Redirect(w, r, webhookURL(pname, name), http.StatusSeeOther)
		return
	}
	if d.Errors = formErrors(err); d.Errors == nil {
		u.fail(w, r, err)
		return
	}
	u.webhookForm(w, r, http.StatusBadRequest, d)
}

// --- chain rules

type chainFormData struct {
	Crumbs  []crumb
	Project string
	Editing bool
	Name    string
	Spec    triggers.ChainRuleSpec
	Origin  service.ChainRuleView
	Jobs    []string // possible targets
	Options []optionField
	// Parent lists what ${parent.…} can use.
	ParentOptions []string
	ParentOutputs []string
	Errors        []service.FieldError
	CancelURL     string
	CanEdit       bool
}

func (u *UI) chainForm(w http.ResponseWriter, r *http.Request, status int, d chainFormData) {
	pname := r.PathValue("project")
	d.Project = pname
	list, err := u.svc.ListJobs(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, j := range list {
		if j.Name != d.Spec.From {
			d.Jobs = append(d.Jobs, j.Name)
		}
	}
	from := u.jobSpecOrEmpty(r, pname, d.Spec.From)
	for _, o := range from.Options {
		if o.Type != jobs.OptionSecret {
			d.ParentOptions = append(d.ParentOptions, o.Name)
		}
	}
	for k := range from.Outputs {
		d.ParentOutputs = append(d.ParentOutputs, k)
	}
	d.CancelURL = jobURL(pname, d.Spec.From)
	label := "New chain rule"
	if d.Editing {
		label = "Chain rule " + d.Name
	}
	d.Crumbs = []crumb{{Label: pname, URL: projectURL(pname)}, {Label: d.Spec.From, URL: d.CancelURL}, {Label: label}}
	u.render(w, r, status, "chain_form", d)
}

func (u *UI) newChainRule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermJobEdit); err != nil {
		u.fail(w, r, err)
		return
	}
	pname, from := r.PathValue("project"), r.URL.Query().Get("from")
	if _, err := u.svc.GetJob(r.Context(), pname, from); err != nil {
		u.fail(w, r, err)
		return
	}
	spec := triggers.ChainRuleSpec{From: from, To: r.URL.Query().Get("to")}
	spec.Normalize()
	u.chainForm(w, r, http.StatusOK, chainFormData{Spec: spec, CanEdit: true, Options: optionFields(u.jobSpecOrEmpty(r, pname, spec.To), nil, true)})
}

// chainOptions renders the target job's option fields when it changes.
func (u *UI) chainOptions(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname := r.PathValue("project")
	d := chainFormData{Project: pname, CanEdit: true, Options: optionFields(u.jobSpecOrEmpty(r, pname, r.URL.Query().Get("to")), nil, true)}
	u.renderPartial(w, r, "chain_form", "chain-options", d)
}

func readChainForm(r *http.Request, from string, sp jobs.Spec) chainFormData {
	f := r.PostForm
	enabled := f.Get("enabled") == "1"
	spec := triggers.ChainRuleSpec{From: from, To: f.Get("to"), On: f.Get("on"), Options: readOptions(r, sp), Enabled: &enabled}
	return chainFormData{Name: strings.TrimSpace(f.Get("name")), Spec: spec, Options: optionFields(sp, spec.Options, true), CanEdit: true}
}

func (u *UI) createChainRule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	d := readChainForm(r, r.PostForm.Get("from"), u.jobSpecOrEmpty(r, pname, r.PostForm.Get("to")))
	_, err := u.svc.CreateChainRule(r.Context(), pname, service.ChainRuleInput{Name: d.Name, Spec: d.Spec})
	if err == nil {
		http.Redirect(w, r, jobURL(pname, d.Spec.From), http.StatusSeeOther)
		return
	}
	if d.Errors = formErrors(err); d.Errors == nil {
		u.fail(w, r, err)
		return
	}
	u.chainForm(w, r, http.StatusBadRequest, d)
}

func (u *UI) editChainRule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname := r.PathValue("project")
	_, access, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	v, err := u.svc.GetChainRule(r.Context(), pname, r.PathValue("rule"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.chainForm(w, r, http.StatusOK, chainFormData{Editing: true, Name: v.Name, Spec: v.Spec, Origin: v,
		CanEdit: access.Can(auth.PermJobEdit), Options: optionFields(u.jobSpecOrEmpty(r, pname, v.Spec.To), v.Spec.Options, true)})
}

func (u *UI) updateChainRule(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, name := r.PathValue("project"), r.PathValue("rule")
	cur, err := u.svc.GetChainRule(r.Context(), pname, name)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := readChainForm(r, cur.Spec.From, u.jobSpecOrEmpty(r, pname, r.PostForm.Get("to")))
	d.Name, d.Editing, d.Origin = name, true, cur
	_, err = u.svc.UpdateChainRule(r.Context(), pname, name, service.ChainRuleInput{Spec: d.Spec})
	if err == nil {
		http.Redirect(w, r, jobURL(pname, d.Spec.From), http.StatusSeeOther)
		return
	}
	if d.Errors = formErrors(err); d.Errors == nil {
		u.fail(w, r, err)
		return
	}
	u.chainForm(w, r, http.StatusBadRequest, d)
}

// --- deletes

func (u *UI) triggerDeletions() (schedule, webhook, chain deletion) {
	schedule = deletion{
		perm: auth.PermJobEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, s := r.PathValue("project"), r.PathValue("schedule")
			_, err := u.svc.GetSchedule(r.Context(), p, s)
			return confirmData{
				Crumbs: []crumb{{Label: p, URL: projectURL(p)}, {Label: s, URL: scheduleURL(p, s)}, {Label: "Delete"}},
				Title:  "Delete schedule " + s + "?", Button: "Delete schedule", CancelURL: scheduleURL(p, s),
				Message: "The job stops running on this schedule. Executions it started are kept.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteSchedule(r.Context(), r.PathValue("project"), r.PathValue("schedule"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) },
	}
	webhook = deletion{
		perm: auth.PermJobEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, h := r.PathValue("project"), r.PathValue("webhook")
			_, err := u.svc.GetWebhook(r.Context(), p, h)
			return confirmData{
				Crumbs: []crumb{{Label: p, URL: projectURL(p)}, {Label: h, URL: webhookURL(p, h)}, {Label: "Delete"}},
				Title:  "Delete webhook " + h + "?", Button: "Delete webhook", CancelURL: webhookURL(p, h),
				Message: "Requests to its URL will get 404. Executions it started are kept.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteWebhook(r.Context(), r.PathValue("project"), r.PathValue("webhook"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) },
	}
	chain = deletion{
		perm: auth.PermJobEdit,
		confirm: func(r *http.Request) (confirmData, error) {
			p, c := r.PathValue("project"), r.PathValue("rule")
			v, err := u.svc.GetChainRule(r.Context(), p, c)
			return confirmData{
				Crumbs: []crumb{{Label: p, URL: projectURL(p)}, {Label: v.Spec.From, URL: jobURL(p, v.Spec.From)}, {Label: "Delete chain rule"}},
				Title:  "Delete chain rule " + c + "?", Button: "Delete chain rule", CancelURL: chainRuleURL(p, c) + "/edit",
				Message: "Job " + v.Spec.To + " stops running after " + v.Spec.From + ".",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteChainRule(r.Context(), r.PathValue("project"), r.PathValue("rule"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) },
	}
	return schedule, webhook, chain
}
