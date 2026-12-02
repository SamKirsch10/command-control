package ui

import (
	"net/http"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

func membersURL(p string) string { return projectURL(p) + "/members" }

// memberSuggestions lists user and group names for the Members forms. Only
// global admins can list them; others type names.
func (u *UI) memberSuggestions(r *http.Request, d *projectData) {
	if !d.CanManageMembers {
		return
	}
	if p, _ := auth.FromContext(r.Context()); p == nil || !p.Admin {
		return
	}
	if users, _, err := u.svc.ListUsers(r.Context(), store.Page{Limit: 500}); err == nil {
		for _, us := range users {
			d.UserNames = append(d.UserNames, us.Username)
		}
	}
	if groups, err := u.svc.ListGroups(r.Context()); err == nil {
		for _, g := range groups {
			if g.Source == store.GroupOIDC {
				d.SSOGroups = append(d.SSOGroups, g.Name)
			} else {
				d.LocalGroups = append(d.LocalGroups, g.Name)
			}
		}
	}
}

// memberSaved confirms a change and redirects to the Members page, or home
// if the change took away the signed-in user's own access to the project.
func (u *UI) memberSaved(w http.ResponseWriter, r *http.Request, format string, args ...any) {
	u.flash(w, format, args...)
	pname := r.PathValue("project")
	if _, _, err := u.svc.ProjectAccess(r.Context(), pname); err != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, membersURL(pname), http.StatusSeeOther)
}

// memberFailed shows the Members page with a form's errors, or the error
// page for anything else.
func (u *UI) memberFailed(w http.ResponseWriter, r *http.Request, err error, form, field string, keep func(*projectData)) {
	errs := formErrors(err)
	if errs == nil && service.AsError(err).Kind == service.KindNotFound {
		errs = []service.FieldError{{Field: field, Message: service.AsError(err).Message}}
	}
	if errs == nil {
		u.fail(w, r, err)
		return
	}
	u.showProject(w, r, "members", http.StatusBadRequest, func(d *projectData) {
		d.MemberErrors, d.MemberForm = errs, form
		keep(d)
	})
}

// setUserRole adds a person to the project or changes their role.
func (u *UI) setUserRole(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := r.PostForm
	username, role := strings.TrimSpace(f.Get("username")), f.Get("role")
	if username == "" {
		username = r.PathValue("username")
	}
	b, err := u.svc.SetRoleBinding(r.Context(), r.PathValue("project"), username, role)
	if err != nil {
		u.memberFailed(w, r, err, "user", "username", func(d *projectData) {
			d.AddUser.Username, d.AddUser.Role = username, role
		})
		return
	}
	u.memberSaved(w, r, "%s is now %s %s in %s.", b.Username, article(b.Role), b.Role, b.ProjectName)
}

// setGroupRole gives a group a role: a new one by source and name, an
// existing one by ID.
func (u *UI) setGroupRole(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	ctx, pname, f := r.Context(), r.PathValue("project"), r.PostForm
	role, ref := f.Get("role"), r.PathValue("group")
	keep := func(d *projectData) {
		d.AddGroup.Source, d.AddGroup.Name, d.AddGroup.Role = f.Get("source"), f.Get("group"), role
	}
	if ref == "" {
		g, err := u.svc.GroupForProject(ctx, pname, f.Get("source"), f.Get("group"))
		if err != nil {
			u.memberFailed(w, r, err, "group", "group", keep)
			return
		}
		ref = g.ID
	}
	b, err := u.svc.SetGroupRoleBinding(ctx, pname, ref, role)
	if err != nil {
		u.memberFailed(w, r, err, "group", "group", keep)
		return
	}
	u.memberSaved(w, r, "Members of group %s are now %s %s in %s.", b.GroupName, article(b.Role), b.Role, pname)
}

// memberRemovals confirm and remove a person's or a group's role.
func (u *UI) memberRemovals() (user, group deletion) {
	user = deletion{
		perm: auth.PermRoleBindingsManage,
		confirm: func(r *http.Request) (confirmData, error) {
			p, name := r.PathValue("project"), r.PathValue("username")
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "members"), crumb{Label: name}, crumb{Label: "Remove"}),
				Title:  "Remove " + name + " from " + p + "?", Button: "Remove", CancelURL: membersURL(p),
				Message: "They lose the role given to them here. Roles they have through groups stay.",
			}, nil
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteRoleBinding(r.Context(), r.PathValue("project"), r.PathValue("username"))
		},
		done: func(r *http.Request) string { return membersURL(r.PathValue("project")) },
	}
	group = deletion{
		perm: auth.PermRoleBindingsManage,
		confirm: func(r *http.Request) (confirmData, error) {
			p := r.PathValue("project")
			name := r.PathValue("group")
			bindings, err := u.svc.ListGroupRoleBindings(r.Context(), p)
			if err != nil {
				return confirmData{}, err
			}
			found := false
			for _, b := range bindings {
				if b.GroupID == name {
					name, found = b.GroupName, true
				}
			}
			if !found {
				return confirmData{}, &service.Error{Kind: service.KindNotFound, Code: "not_found", Message: "group role not found"}
			}
			return confirmData{
				Crumbs: append(sectionCrumbs(p, "members"), crumb{Label: name}, crumb{Label: "Remove"}),
				Title:  "Remove group " + name + " from " + p + "?", Button: "Remove", CancelURL: membersURL(p),
				Message: "Its members lose the role it gave them here, unless they have one of their own.",
			}, nil
		},
		do: func(r *http.Request) error {
			return u.svc.DeleteGroupRoleBinding(r.Context(), r.PathValue("project"), r.PathValue("group"))
		},
		done: func(r *http.Request) string { return membersURL(r.PathValue("project")) },
	}
	return user, group
}

// removedMember sends the user home instead if they removed their own
// access.
func (u *UI) removedMember(d deletion) deletion {
	done := d.done
	d.done = func(r *http.Request) string {
		if _, _, err := u.svc.ProjectAccess(r.Context(), r.PathValue("project")); err != nil {
			return "/"
		}
		return done(r)
	}
	return d
}

// article is "a" or "an" for a role name.
func article(role string) string {
	if strings.IndexAny(role, "aeiou") == 0 {
		return "an"
	}
	return "a"
}
