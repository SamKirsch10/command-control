package ui

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

const workersURL = "/admin/workers"

type workersData struct {
	Crumbs  []crumb
	Workers []service.WorkerView
	Tokens  []store.JoinToken
	// NewToken is shown once, right after it was created.
	NewToken    string
	Fingerprint string
	Form        tokenForm
	Errors      []service.FieldError
	Now         time.Time
}

type tokenForm struct {
	Description, Uses, TTL, Labels string
}

func (u *UI) workersPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderWorkers(w, r, http.StatusOK, workersData{Form: tokenForm{Uses: "1", TTL: "1h"}})
}

func (u *UI) renderWorkers(w http.ResponseWriter, r *http.Request, status int, d workersData) {
	var err error
	if d.Workers, err = u.svc.ListWorkers(r.Context()); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Tokens, err = u.svc.ListJoinTokens(r.Context()); err != nil {
		u.fail(w, r, err)
		return
	}
	d.Crumbs = []crumb{{"Home", "/"}, {"Workers", ""}}
	d.Fingerprint, d.Now = u.svc.CAFingerprint(), time.Now()
	u.render(w, r, status, "workers", d)
}

func (u *UI) createJoinToken(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := tokenForm{
		Description: strings.TrimSpace(r.PostForm.Get("description")), Uses: strings.TrimSpace(r.PostForm.Get("uses")),
		TTL: strings.TrimSpace(r.PostForm.Get("ttl")), Labels: r.PostForm.Get("labels"),
	}
	in := service.JoinTokenInput{Description: f.Description}
	var errs []service.FieldError
	if n, err := strconv.Atoi(f.Uses); err != nil || n < 0 {
		errs = append(errs, service.FieldError{Field: "uses", Message: "must be a whole number (0 for unlimited)"})
	} else {
		in.MaxUses = n
	}
	if d, err := time.ParseDuration(f.TTL); err != nil {
		errs = append(errs, service.FieldError{Field: "ttl", Message: "must be a duration such as 1h or 30m"})
	} else {
		in.TTL = d
	}
	labels, labelErrs := parseKeyValues(f.Labels, "labels")
	errs = append(errs, labelErrs...)
	in.Labels = labels
	if len(errs) > 0 {
		u.renderWorkers(w, r, http.StatusBadRequest, workersData{Form: f, Errors: errs})
		return
	}
	token, _, err := u.svc.CreateJoinToken(r.Context(), in)
	if fe := formErrors(err); fe != nil {
		u.renderWorkers(w, r, http.StatusBadRequest, workersData{Form: f, Errors: fe})
		return
	}
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderWorkers(w, r, http.StatusOK, workersData{NewToken: token, Form: tokenForm{Uses: "1", TTL: "1h"}})
}

func (u *UI) revokeJoinToken(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	if err := u.svc.RevokeJoinToken(r.Context(), r.PathValue("token")); err != nil {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, workersURL, http.StatusSeeOther)
}

// workerAction confirms and runs revoke or delete on a worker.
func (u *UI) workerAction(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil {
			return
		}
		name := r.PathValue("worker")
		d := confirmData{
			Crumbs: []crumb{{"Home", "/"}, {"Workers", workersURL}, {name, ""}}, CancelURL: workersURL,
			Title: "Delete worker " + name, Button: "Delete worker",
			Message: "The worker is revoked and removed. It can enroll again under this name with a new join token. Executions it is running are marked lost.",
		}
		if revoke {
			d.Title, d.Button = "Revoke worker "+name, "Revoke worker"
			d.Message = "Its certificate is refused from now on and its connection closes. Executions it is running are marked lost. To use the machine again, delete the worker and enroll it with a new join token."
		}
		if r.Method == http.MethodGet {
			if _, err := u.svc.ListWorkers(r.Context()); err != nil { // admin check
				u.fail(w, r, err)
				return
			}
			u.render(w, r, http.StatusOK, "confirm", d)
			return
		}
		if !parseForm(w, r) {
			return
		}
		var err error
		if revoke {
			err = u.svc.RevokeWorker(r.Context(), name)
		} else {
			err = u.svc.DeleteWorker(r.Context(), name)
		}
		if err != nil {
			if e := service.AsError(err); e.Kind == service.KindConflict {
				d.Error = e.Message
				u.render(w, r, http.StatusConflict, "confirm", d)
				return
			}
			u.fail(w, r, err)
			return
		}
		http.Redirect(w, r, workersURL, http.StatusSeeOther)
	}
}
