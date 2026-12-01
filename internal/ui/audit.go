package ui

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

const auditURL = "/admin/audit"

type auditData struct {
	Crumbs []crumb
	Events []store.AuditEvent
	Filter service.AuditFilter
	// OlderURL pages back ("" on the last page).
	OlderURL string
}

func (u *UI) auditPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	q := r.URL.Query()
	f := service.AuditFilter{Actor: strings.TrimSpace(q.Get("actor")), Action: strings.TrimSpace(q.Get("action")),
		Project: strings.TrimSpace(q.Get("project")), Resource: strings.TrimSpace(q.Get("resource")), Before: q.Get("before"), Limit: 100}
	events, next, err := u.svc.ListAuditEvents(r.Context(), f)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := auditData{Crumbs: []crumb{{Label: "Audit log"}}, Events: events, Filter: f}
	if next != "" {
		v := url.Values{"before": {next}}
		for k, val := range map[string]string{"actor": f.Actor, "action": f.Action, "project": f.Project, "resource": f.Resource} {
			if val != "" {
				v.Set(k, val)
			}
		}
		d.OlderURL = auditURL + "?" + v.Encode()
	}
	u.render(w, r, http.StatusOK, "audit", d)
}

// auditDetails renders an event's details compactly: key=value, sorted.
func auditDetails(d map[string]any) string {
	parts := make([]string, 0, len(d))
	for _, k := range slices.Sorted(maps.Keys(d)) {
		var v string
		switch x := d[k].(type) {
		case string:
			v = x
		case nil:
			v = "-"
		case float64, bool:
			v = fmt.Sprint(x)
		default:
			b, _ := json.Marshal(x)
			v = string(b)
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "  ")
}

func (u *UI) saveAuditSettings(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	days, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("retention_days")))
	if err != nil {
		days = -1
	}
	if err := u.svc.SetAuditRetention(r.Context(), days); err != nil {
		errs := formErrors(err)
		if errs == nil {
			u.fail(w, r, err)
			return
		}
		d := settingsData{Errors: errs}
		d.SSO, _ = u.svc.GetSSO(r.Context())
		d.AuditDays = r.PostForm.Get("retention_days")
		u.renderSettings(w, r, http.StatusBadRequest, d)
		return
	}
	http.Redirect(w, r, settingsURL+"?saved=1#audit", http.StatusSeeOther)
}
