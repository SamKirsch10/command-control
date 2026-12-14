package ui

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/api"
	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func executionURL(p, id string) string { return projectURL(p) + "/executions/" + id }

// gridCell is one step on one node.
type gridCell struct {
	Status   string
	ExitCode *int
	Attempts int
	Error    string
	Outputs  map[string]string
}

type gridRow struct {
	Node  store.ExecutionNode
	Cells []gridCell
}

type executionData struct {
	Crumbs      []crumb
	Project     string
	Exec        service.ExecutionView
	Finished    bool
	CanRun      bool
	CanAdhoc    bool
	FailedNodes int
	// SelfLabeled lists the indexes of steps whose output names its own
	// hosts (Ansible's "ok: [web-01]"), so the log shows no node prefix.
	SelfLabeled string
	Rows        []gridRow
	Outputs     []outputRow
	BaseURL     string
	NodeList    []string
	Chain       service.ChainLinks
	Loc         *time.Location
}

type outputRow struct {
	Step, Node string
	Key, Value string
}

func (u *UI) executionData(r *http.Request) (executionData, error) {
	pname, id := r.PathValue("project"), r.PathValue("execution")
	_, access, err := u.svc.ProjectAccess(r.Context(), pname)
	if err != nil {
		return executionData{}, err
	}
	v, err := u.svc.GetExecution(r.Context(), pname, id)
	if err != nil {
		return executionData{}, err
	}
	label := v.JobName
	if v.Kind == store.KindAdhoc {
		label = "ad-hoc command"
	}
	d := executionData{
		Crumbs:  []crumb{{Label: pname, URL: projectURL(pname)}, {Label: "Executions", URL: projectURL(pname) + "/executions"}, {Label: label + " · " + shortID(id)}},
		Project: pname, Exec: v, Finished: store.ExecutionFinished(v.Status), CanRun: access.Can(auth.PermExecutionRun),
		CanAdhoc: access.Can(auth.PermAdhocRun), BaseURL: executionURL(pname, id), Loc: locationFor(r),
	}
	for _, n := range v.Nodes {
		if n.Status == store.ResultFailed {
			d.FailedNodes++
		}
	}
	if d.Chain, err = u.svc.ExecutionChain(r.Context(), pname, id); err != nil {
		return executionData{}, err
	}
	var selfLabeled []string
	for i, st := range v.Spec.Steps {
		if st.Ansible != nil {
			selfLabeled = append(selfLabeled, strconv.Itoa(i))
		}
	}
	d.SelfLabeled = strings.Join(selfLabeled, " ")
	results := map[string]store.StepResult{}
	for _, res := range v.Results {
		results[fmt.Sprintf("%d/%s", res.StepIndex, res.NodeName)] = res
	}
	for _, n := range v.Nodes {
		row := gridRow{Node: n}
		d.NodeList = append(d.NodeList, n.Name)
		for i, st := range v.Spec.Steps {
			res, ok := results[fmt.Sprintf("%d/%s", i, n.Name)]
			cell := gridCell{Status: store.ResultPending}
			if ok {
				cell = gridCell{Status: res.Status, ExitCode: res.ExitCode, Attempts: res.Attempts, Error: res.Error, Outputs: res.Outputs}
				for k, val := range res.Outputs {
					d.Outputs = append(d.Outputs, outputRow{Step: st.Label(), Node: n.Name, Key: k, Value: val})
				}
			}
			row.Cells = append(row.Cells, cell)
		}
		d.Rows = append(d.Rows, row)
	}
	return d, nil
}

func (u *UI) executionPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	d, err := u.executionData(r)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.render(w, r, http.StatusOK, "execution", d)
}

// executionSummary is the status header and grid, re-fetched by htmx while
// the execution runs.
func (u *UI) executionSummary(w http.ResponseWriter, r *http.Request) {
	if p, _ := auth.FromContext(r.Context()); p == nil {
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Redirect", "/login")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		requireUser(w, r)
		return
	}
	d, err := u.executionData(r)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderPartial(w, r, "execution", "exec-summary", d)
}

func (u *UI) executionStream(w http.ResponseWriter, r *http.Request) {
	if p, _ := auth.FromContext(r.Context()); p == nil {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	after, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	s, err := api.NewOutputStream(r.Context(), u.svc, r.PathValue("project"), r.PathValue("execution"), after)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	if err := s.Serve(w); err != nil {
		u.logger.Debug("output stream ended", "error", err)
	}
}

// executionText serves the whole output as plain text (STO-L5).
func (u *UI) executionText(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname, id := r.PathValue("project"), r.PathValue("execution")
	if _, err := u.svc.GetExecution(r.Context(), pname, id); err != nil {
		u.fail(w, r, err)
		return
	}
	// ?timestamps=0 leaves out the times, for output as the commands printed it.
	timestamps := !isOff(r.URL.Query().Get("timestamps"))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s.log"`, id))
	w.Header().Set("Cache-Control", "no-store")
	var after int64
	for {
		chunks, more, err := u.svc.ReadOutput(r.Context(), pname, id, after, 1000)
		if err != nil {
			return
		}
		for _, c := range chunks {
			if _, err := io.WriteString(w, rawLine(timestamps, c.Time, c.Stream == logstore.System, c.Data)); err != nil {
				return
			}
			after = c.Seq
		}
		if !more {
			return
		}
	}
}

func isOff(v string) bool {
	switch strings.ToLower(v) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// rawLine formats one line of output.txt: "<time> <text>", without node
// names, and with no trailing space on blank lines. Messages from
// command-control itself are marked [command-control].
func rawLine(timestamps bool, ts time.Time, system bool, data string) string {
	var parts []string
	if timestamps {
		parts = append(parts, ts.Format(time.RFC3339))
	}
	if system {
		parts = append(parts, "[command-control]")
	}
	if text := strings.TrimRight(data, "\r\n"); text != "" {
		parts = append(parts, text)
	}
	return strings.Join(parts, " ") + "\n"
}

func (u *UI) cancelExecution(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname, id := r.PathValue("project"), r.PathValue("execution")
	err := u.svc.CancelExecution(r.Context(), pname, id)
	if err != nil && service.AsError(err).Kind != service.KindConflict {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, executionURL(pname, id), http.StatusSeeOther)
}

// retryExecution re-queues a finished ad-hoc command, optionally only on
// the nodes that failed.
func (u *UI) retryExecution(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	ex, err := u.svc.RetryAdhoc(r.Context(), pname, r.PathValue("execution"), r.PostForm.Get("failed_only") != "")
	if err != nil {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, executionURL(pname, ex.ID), http.StatusSeeOther)
}

// --- executions list

type executionsData struct {
	Crumbs     []crumb
	Project    string
	Executions []store.Execution
	Status     string
	Job        string
	Next       string
	Statuses   []string
}

func (u *UI) executionsPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname := r.PathValue("project")
	q := r.URL.Query()
	f := service.ExecutionFilter{Job: q.Get("job"), Status: q.Get("status"), Before: q.Get("before"), Limit: 50}
	list, next, err := u.svc.ListExecutions(r.Context(), pname, f)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.render(w, r, http.StatusOK, "executions", executionsData{
		Crumbs:  []crumb{{Label: pname, URL: projectURL(pname)}, {Label: "Executions"}},
		Project: pname, Executions: list, Status: f.Status, Job: f.Job, Next: next,
		Statuses: []string{store.ExecQueued, store.ExecRunning, store.ExecSucceeded, store.ExecFailed, store.ExecCanceled, store.ExecTimedOut, store.ExecLost},
	})
}

// --- ad-hoc commands

type adhocForm struct {
	Inventory, Filter, Command, Parallelism, Timeout string
	Become                                           bool
}

type adhocData struct {
	Crumbs      []crumb
	Form        adhocForm
	Inventories []string
	Errors      []service.FieldError
	Project     string
}

func (u *UI) adhocPage(w http.ResponseWriter, r *http.Request, status int, f adhocForm, errs []service.FieldError) {
	pname := r.PathValue("project")
	invs, err := u.svc.ListInventories(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := adhocData{Crumbs: []crumb{{Label: pname, URL: projectURL(pname)}, {Label: "Run command"}}, Form: f, Errors: errs, Project: pname}
	for _, inv := range invs {
		d.Inventories = append(d.Inventories, inv.Name)
	}
	u.render(w, r, status, "adhoc", d)
}

func (u *UI) newAdhoc(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermAdhocRun); err != nil {
		u.fail(w, r, err)
		return
	}
	f := adhocForm{Parallelism: "5", Inventory: r.URL.Query().Get("inventory")}
	// "Run again" prefills the form from a previous ad-hoc execution.
	if from := r.URL.Query().Get("from"); from != "" {
		if ex, err := u.svc.GetExecution(r.Context(), r.PathValue("project"), from); err == nil && ex.Kind == store.KindAdhoc && len(ex.Spec.Steps) > 0 {
			f = adhocForm{
				Inventory: ex.Spec.Targets.Inventory, Filter: ex.Spec.Targets.Filter, Command: ex.Spec.Steps[0].Command,
				Parallelism: strconv.Itoa(ex.Spec.Strategy.Parallelism), Timeout: ex.Spec.Timeout.String(), Become: ex.Spec.Become,
			}
		}
	}
	u.adhocPage(w, r, http.StatusOK, f, nil)
}

func (u *UI) runAdhoc(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	f := adhocForm{
		Inventory: r.PostForm.Get("inventory"), Filter: r.PostForm.Get("filter"), Command: r.PostForm.Get("command"),
		Parallelism: r.PostForm.Get("parallelism"), Timeout: r.PostForm.Get("timeout"), Become: r.PostForm.Get("become") != "",
	}
	in := service.AdhocInput{Inventory: f.Inventory, Filter: f.Filter, Command: strings.TrimSpace(f.Command), Become: f.Become}
	var errs []service.FieldError
	if p, err := parsePort(f.Parallelism); err != nil {
		errs = append(errs, service.FieldError{Field: "parallelism", Message: err.Error()})
	} else if p != nil {
		in.Parallelism = *p
	}
	if t := strings.TrimSpace(f.Timeout); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil {
			errs = append(errs, service.FieldError{Field: "timeout", Message: "must be a duration such as 30s or 5m"})
		}
		in.Timeout = d
	}
	if errs == nil {
		ex, err := u.svc.RunAdhoc(r.Context(), pname, in)
		if err == nil {
			http.Redirect(w, r, executionURL(pname, ex.ID), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.adhocPage(w, r, http.StatusBadRequest, f, errs)
}

// adhocPreview shows which nodes a filter matches, for the ad-hoc form.
func (u *UI) adhocPreview(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname, inv := r.PathValue("project"), r.URL.Query().Get("inventory")
	res := nodeResults{Filter: r.URL.Query().Get("filter"), BaseURL: inventoryURL(pname, inv)}
	if inv != "" {
		all, err := u.svc.ListNodes(r.Context(), pname, inv, "")
		if err != nil {
			u.fail(w, r, err)
			return
		}
		res.Total = len(all)
		res.Nodes, err = u.svc.ListNodes(r.Context(), pname, inv, res.Filter)
		if e := service.AsError(err); err != nil && e.Kind == service.KindValidation && len(e.Details) > 0 {
			res.Error = "Invalid filter: " + e.Details[0].Message
		} else if err != nil {
			u.fail(w, r, err)
			return
		}
	}
	u.renderPartial(w, r, "inventory", "node-results", res)
}

// --- host keys

func (u *UI) forgetHostKey(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	pname := r.PathValue("project")
	if err := u.svc.ForgetHostKey(r.Context(), pname, r.PathValue("hostKey")); err != nil {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, projectURL(pname)+"/host-keys", http.StatusSeeOther)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}
