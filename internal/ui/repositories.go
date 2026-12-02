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
)

func repositoryURL(p, r string) string { return projectURL(p) + "/repositories/" + url.PathEscape(r) }

type repositoryData struct {
	Crumbs     []crumb
	Project    string
	Repo       service.RepositoryView
	Syncs      []store.RepositorySync
	WebhookURL string
	// Secret is shown once, after creating or rotating it.
	Secret     string
	CanManage  bool
	CanSync    bool
	SyncResult *store.RepositorySync
}

func (u *UI) repositoryPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderRepository(w, r, http.StatusOK, repositoryData{})
}

func (u *UI) renderRepository(w http.ResponseWriter, r *http.Request, status int, d repositoryData) {
	ctx, pname, rname := r.Context(), r.PathValue("project"), r.PathValue("repository")
	_, access, err := u.svc.ProjectAccess(ctx, pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Repo, err = u.svc.GetRepository(ctx, pname, rname); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Syncs, err = u.svc.ListRepositorySyncs(ctx, pname, rname, 20); err != nil {
		u.fail(w, r, err)
		return
	}
	d.Project = pname
	d.CanManage, d.CanSync = access.Can(auth.PermRepositoryManage), access.Can(auth.PermJobEdit)
	d.WebhookURL = u.baseURL(r) + "/api/v1/repositories/" + d.Repo.ID + "/sync-hook"
	d.Crumbs = append(sectionCrumbs(pname, "repositories"), crumb{Label: rname})
	u.render(w, r, status, "repository", d)
}

func (u *UI) syncRepository(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	sync := u.svc.SyncRepository
	if r.PostForm.Get("adopt") == "1" {
		sync = u.svc.AdoptRepository
	}
	res, err := sync(r.Context(), r.PathValue("project"), r.PathValue("repository"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderRepository(w, r, http.StatusOK, repositoryData{SyncResult: &res})
}

func (u *UI) rotateWebhookSecret(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	secret, err := u.svc.RotateWebhookSecret(r.Context(), r.PathValue("project"), r.PathValue("repository"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	u.renderRepository(w, r, http.StatusOK, repositoryData{Secret: secret})
}

// --- create and edit

type repositoryForm struct {
	Name, Description, URL, Ref, Credential, ResourceDir, SyncInterval string
}

type repositoryFormData struct {
	Crumbs      []crumb
	Form        repositoryForm
	Errors      []service.FieldError
	Credentials []string // git credentials
	Editing     bool
	CancelURL   string
}

func (u *UI) repositoryFormPage(w http.ResponseWriter, r *http.Request, status int, d repositoryFormData) {
	pname := r.PathValue("project")
	creds, err := u.svc.ListCredentials(r.Context(), pname)
	if err != nil {
		u.fail(w, r, err)
		return
	}
	for _, c := range creds {
		if c.Type == store.CredentialGit {
			d.Credentials = append(d.Credentials, c.Name)
		}
	}
	if d.Editing {
		d.CancelURL = repositoryURL(pname, d.Form.Name)
		d.Crumbs = append(sectionCrumbs(pname, "repositories"), crumb{Label: d.Form.Name, URL: d.CancelURL}, crumb{Label: "Settings"})
	} else {
		d.CancelURL = projectURL(pname) + "/repositories"
		d.Crumbs = append(sectionCrumbs(pname, "repositories"), crumb{Label: "New repository"})
	}
	u.render(w, r, status, "repository_form", d)
}

func (u *UI) newRepository(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermRepositoryManage); err != nil {
		u.fail(w, r, err)
		return
	}
	u.repositoryFormPage(w, r, http.StatusOK, repositoryFormData{Form: repositoryForm{Ref: "main", ResourceDir: service.DefaultResourceDir, SyncInterval: "5m"}})
}

func readRepositoryForm(r *http.Request) (repositoryForm, time.Duration, []service.FieldError) {
	f := repositoryForm{}
	for k, p := range map[string]*string{"name": &f.Name, "description": &f.Description, "url": &f.URL, "ref": &f.Ref,
		"credential": &f.Credential, "resource_dir": &f.ResourceDir, "sync_interval": &f.SyncInterval} {
		*p = strings.TrimSpace(r.PostForm.Get(k))
	}
	switch f.SyncInterval {
	case "", "0", "0s", "off":
		return f, -1, nil
	}
	d, err := time.ParseDuration(f.SyncInterval)
	if err != nil {
		return f, 0, []service.FieldError{{Field: "sync_interval", Message: "must be a duration such as 5m or 1h, or 0 for none"}}
	}
	return f, d, nil
}

func (u *UI) createRepository(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname := r.PathValue("project")
	f, interval, errs := readRepositoryForm(r)
	if errs == nil {
		repo, secret, err := u.svc.CreateRepository(r.Context(), pname, service.RepositoryInput{
			Name: f.Name, Description: f.Description, URL: f.URL, Ref: f.Ref, Credential: f.Credential,
			ResourceDir: f.ResourceDir, SyncInterval: interval,
		})
		if err == nil {
			// Show the webhook secret once, then sync right away.
			r.SetPathValue("repository", repo.Name)
			d := repositoryData{Secret: secret}
			if res, err := u.svc.SyncRepository(r.Context(), pname, repo.Name); err == nil {
				d.SyncResult = &res
			}
			u.renderRepository(w, r, http.StatusCreated, d)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.repositoryFormPage(w, r, http.StatusBadRequest, repositoryFormData{Form: f, Errors: errs})
}

func (u *UI) editRepository(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	if _, err := u.requirePerm(r, auth.PermRepositoryManage); err != nil {
		u.fail(w, r, err)
		return
	}
	repo, err := u.svc.GetRepository(r.Context(), r.PathValue("project"), r.PathValue("repository"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	interval := "0"
	if repo.SyncInterval > 0 {
		interval = jobs.FormatDuration(repo.SyncInterval)
	}
	u.repositoryFormPage(w, r, http.StatusOK, repositoryFormData{Editing: true, Form: repositoryForm{
		Name: repo.Name, Description: repo.Description, URL: repo.URL, Ref: repo.Ref, Credential: repo.Credential,
		ResourceDir: repo.ResourceDir, SyncInterval: interval,
	}})
}

func (u *UI) updateRepository(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	pname, rname := r.PathValue("project"), r.PathValue("repository")
	f, interval, errs := readRepositoryForm(r)
	f.Name = rname
	if errs == nil {
		_, err := u.svc.UpdateRepository(r.Context(), pname, rname, service.RepositoryUpdate{
			Description: &f.Description, URL: &f.URL, Ref: &f.Ref, Credential: &f.Credential, ResourceDir: &f.ResourceDir, SyncInterval: &interval,
		})
		if err == nil {
			http.Redirect(w, r, repositoryURL(pname, rname), http.StatusSeeOther)
			return
		}
		if errs = formErrors(err); errs == nil {
			u.fail(w, r, err)
			return
		}
	}
	u.repositoryFormPage(w, r, http.StatusBadRequest, repositoryFormData{Editing: true, Form: f, Errors: errs})
}

func (u *UI) repositoryDeletion() deletion {
	return deletion{
		perm: auth.PermRepositoryManage,
		confirm: func(r *http.Request) (confirmData, error) {
			p, name := r.PathValue("project"), r.PathValue("repository")
			_, err := u.svc.GetRepository(r.Context(), p, name)
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "repositories"), crumb{Label: name, URL: repositoryURL(p, name)}, crumb{Label: "Delete"}),
				Title:  "Delete repository " + name + "?", Button: "Delete repository", CancelURL: repositoryURL(p, name),
				Message: "This removes the repository and every job and inventory it defines. Their past executions are kept.",
			}, err
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteRepository(r.Context(), r.PathValue("project"), r.PathValue("repository"))
		},
		done: func(r *http.Request) string { return projectURL(r.PathValue("project")) + "/repositories" },
	}
}

// detach makes a job or inventory from a repository local (GIT-11).
func (u *UI) detach(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireUser(w, r) == nil || !parseForm(w, r) {
			return
		}
		p := r.PathValue("project")
		var err error
		var to string
		if kind == "job" {
			_, err = u.svc.DetachJob(r.Context(), p, r.PathValue("job"))
			to = jobURL(p, r.PathValue("job"))
		} else {
			_, err = u.svc.DetachInventory(r.Context(), p, r.PathValue("inventory"))
			to = inventoryURL(p, r.PathValue("inventory"))
		}
		if err != nil {
			u.fail(w, r, err)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

func (u *UI) refreshInventory(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	p := r.PathValue("project")
	ex, err := u.svc.RefreshInventory(r.Context(), p, r.PathValue("inventory"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	http.Redirect(w, r, executionURL(p, ex.ID), http.StatusSeeOther)
}
