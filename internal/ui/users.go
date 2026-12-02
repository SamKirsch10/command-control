package ui

import (
	"net/http"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/service"
	"github.com/samkirsch10/command-control/internal/store"
)

// Admin → Users & groups (D-110): global admins, accounts and groups.
const (
	usersURL  = "/admin/users"
	groupsURL = "/admin/groups"
)

func userURL(id string) string  { return usersURL + "/" + id }
func groupURL(id string) string { return groupsURL + "/" + id }

type usersData struct {
	Crumbs []crumb
	Users  []store.User
	// AdminVia maps a user ID to the admin groups that make them an admin.
	AdminVia map[string][]string
	Groups   []store.Group
	Next     string // cursor of the next page of users
	Me       string // the signed-in user's ID
	NewUser  struct{ Username, DisplayName string }
	NewGroup struct{ Name, Description string }
	// Form and Errors belong to a failed create ("user" or "group").
	Form   string
	Errors []service.FieldError
}

func (u *UI) usersPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderUsers(w, r, http.StatusOK, usersData{})
}

func (u *UI) renderUsers(w http.ResponseWriter, r *http.Request, status int, d usersData) {
	ctx := r.Context()
	p := requireUser(w, r)
	if p == nil {
		return
	}
	var err error
	if d.Users, d.Next, err = u.svc.ListUsers(ctx, store.Page{After: r.URL.Query().Get("after"), Limit: 200}); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.AdminVia, err = u.svc.AdminGroupMembers(ctx); err != nil {
		u.fail(w, r, err)
		return
	}
	if d.Groups, err = u.svc.ListGroups(ctx); err != nil {
		u.fail(w, r, err)
		return
	}
	d.Crumbs, d.Me = []crumb{{"Users & groups", ""}}, p.User.ID
	u.render(w, r, status, "users", d)
}

func (u *UI) createUser(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := r.PostForm
	in := service.CreateUserInput{Username: strings.TrimSpace(f.Get("username")), DisplayName: strings.TrimSpace(f.Get("display_name")),
		Password: f.Get("password"), IsAdmin: f.Get("is_admin") == "1"}
	user, err := u.svc.CreateUser(r.Context(), in)
	if err != nil {
		errs := formErrors(err)
		if errs == nil {
			u.fail(w, r, err)
			return
		}
		d := usersData{Form: "user", Errors: errs}
		d.NewUser.Username, d.NewUser.DisplayName = in.Username, in.DisplayName
		u.renderUsers(w, r, http.StatusBadRequest, d)
		return
	}
	u.flash(w, "Created user %s.", user.Username)
	http.Redirect(w, r, userURL(user.ID), http.StatusSeeOther)
}

func (u *UI) createGroup(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	f := r.PostForm
	in := service.GroupInput{Name: strings.TrimSpace(f.Get("name")), Description: strings.TrimSpace(f.Get("description")),
		IsAdmin: f.Get("is_admin") == "1"}
	g, err := u.svc.CreateGroup(r.Context(), in)
	if err != nil {
		errs := formErrors(err)
		if errs == nil {
			u.fail(w, r, err)
			return
		}
		d := usersData{Form: "group", Errors: errs}
		d.NewGroup.Name, d.NewGroup.Description = in.Name, in.Description
		u.renderUsers(w, r, http.StatusBadRequest, d)
		return
	}
	u.flash(w, "Created group %s. Add its members below, and give it roles on each project's Members page.", g.Name)
	http.Redirect(w, r, groupURL(g.ID), http.StatusSeeOther)
}

// --- a user

type userData struct {
	Crumbs []crumb
	User   service.UserView
	Self   bool
	SSO    bool
	Errors []service.FieldError
}

func (u *UI) userPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderUser(w, r, http.StatusOK, nil)
}

func (u *UI) renderUser(w http.ResponseWriter, r *http.Request, status int, errs []service.FieldError) {
	p := requireUser(w, r)
	if p == nil {
		return
	}
	v, err := u.svc.GetUserView(r.Context(), r.PathValue("user"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d := userData{User: v, Self: v.ID == p.User.ID, SSO: v.OIDCSubject != "", Errors: errs}
	d.Crumbs = []crumb{{"Users & groups", usersURL}, {v.Username, ""}}
	u.render(w, r, status, "user", d)
}

// userAction runs one of a user's actions and confirms it, or shows the
// user's page with its error.
func (u *UI) userAction(w http.ResponseWriter, r *http.Request, act func(id string, f map[string][]string) (string, error)) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	id := r.PathValue("user")
	msg, err := act(id, r.PostForm)
	if err != nil {
		e := service.AsError(err)
		switch {
		case formErrors(err) != nil:
			u.renderUser(w, r, http.StatusBadRequest, formErrors(err))
		case e.Kind == service.KindConflict:
			u.renderUser(w, r, http.StatusConflict, []service.FieldError{{Message: e.Message}})
		default:
			u.fail(w, r, err)
		}
		return
	}
	u.flash(w, "%s", msg)
	// A change to your own account can take away the admin role.
	if p, _ := auth.FromContext(r.Context()); p != nil && p.User.ID == id {
		if v, err := u.svc.GetUserView(r.Context(), id); err != nil || !(v.IsAdmin || len(v.AdminVia) > 0) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	back := userURL(id)
	if r.PostForm.Get("back") == "list" {
		back = usersURL
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func (u *UI) setUserAdmin(w http.ResponseWriter, r *http.Request) {
	u.userAction(w, r, func(id string, f map[string][]string) (string, error) {
		on := first(f["admin"]) == "1"
		user, err := u.svc.UpdateUser(r.Context(), id, service.UpdateUserInput{IsAdmin: &on})
		if on {
			return user.Username + " is now a global admin.", err
		}
		return user.Username + " is no longer a global admin.", err
	})
}

func (u *UI) setUserDisabled(w http.ResponseWriter, r *http.Request) {
	u.userAction(w, r, func(id string, f map[string][]string) (string, error) {
		off := first(f["disabled"]) == "1"
		user, err := u.svc.UpdateUser(r.Context(), id, service.UpdateUserInput{Disabled: &off})
		if off {
			return user.Username + " is disabled and signed out everywhere.", err
		}
		return user.Username + " can sign in again.", err
	})
}

func (u *UI) setUserName(w http.ResponseWriter, r *http.Request) {
	u.userAction(w, r, func(id string, f map[string][]string) (string, error) {
		name := strings.TrimSpace(first(f["display_name"]))
		user, err := u.svc.UpdateUser(r.Context(), id, service.UpdateUserInput{DisplayName: &name})
		return "Saved " + user.Username + "'s name.", err
	})
}

func (u *UI) setUserPasswordAction(w http.ResponseWriter, r *http.Request) {
	u.userAction(w, r, func(id string, f map[string][]string) (string, error) {
		user, err := u.svc.SetUserPassword(r.Context(), id, first(f["password"]))
		return "Set a new password for " + user.Username + " and signed them out everywhere.", err
	})
}

func (u *UI) revokeUserSessions(w http.ResponseWriter, r *http.Request) {
	u.userAction(w, r, func(id string, _ map[string][]string) (string, error) {
		user, err := u.svc.RevokeUserSessions(r.Context(), id)
		return "Signed " + user.Username + " out everywhere.", err
	})
}

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// --- a group

type groupData struct {
	Crumbs []crumb
	Group  service.GroupView
	Local  bool
	Member string // the add-member form's username after a failure
	Errors []service.FieldError
	// UserNames suggests usernames for adding members.
	UserNames []string
}

func (u *UI) groupPage(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil {
		return
	}
	u.renderGroup(w, r, http.StatusOK, groupData{})
}

func (u *UI) renderGroup(w http.ResponseWriter, r *http.Request, status int, d groupData) {
	g, err := u.svc.GetGroup(r.Context(), r.PathValue("group"))
	if err != nil {
		u.fail(w, r, err)
		return
	}
	d.Group, d.Local = g, g.Source == store.GroupLocal
	d.Crumbs = []crumb{{"Users & groups", usersURL + "#groups"}, {g.Name, ""}}
	if d.Local {
		if users, _, err := u.svc.ListUsers(r.Context(), store.Page{Limit: 500}); err == nil {
			for _, us := range users {
				d.UserNames = append(d.UserNames, us.Username)
			}
		}
	}
	u.render(w, r, status, "group", d)
}

func (u *UI) setGroupAdmin(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	on := r.PostForm.Get("admin") == "1"
	g, err := u.svc.UpdateGroup(r.Context(), r.PathValue("group"), service.GroupUpdate{IsAdmin: &on})
	if err != nil {
		if e := service.AsError(err); e.Kind == service.KindConflict {
			u.renderGroup(w, r, http.StatusConflict, groupData{Errors: []service.FieldError{{Message: e.Message}}})
			return
		}
		u.fail(w, r, err)
		return
	}
	if on {
		u.flash(w, "Members of %s are now global admins.", g.Name)
	} else {
		u.flash(w, "Members of %s are no longer global admins through it.", g.Name)
	}
	u.groupSaved(w, r, g.ID)
}

func (u *UI) addGroupMember(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	id, username := r.PathValue("group"), strings.TrimSpace(r.PostForm.Get("username"))
	if err := u.svc.AddGroupMember(r.Context(), id, username); err != nil {
		e := service.AsError(err)
		if formErrors(err) == nil && e.Kind != service.KindNotFound {
			u.fail(w, r, err)
			return
		}
		u.renderGroup(w, r, http.StatusBadRequest, groupData{Member: username, Errors: []service.FieldError{{Field: "username", Message: e.Message}}})
		return
	}
	u.flash(w, "Added %s to the group.", auth.NormalizeUsername(username))
	u.groupSaved(w, r, id)
}

func (u *UI) removeGroupMember(w http.ResponseWriter, r *http.Request) {
	if requireUser(w, r) == nil || !parseForm(w, r) {
		return
	}
	id, username := r.PathValue("group"), r.PathValue("username")
	if err := u.svc.RemoveGroupMember(r.Context(), id, username); err != nil {
		u.fail(w, r, err)
		return
	}
	u.flash(w, "Removed %s from the group.", username)
	u.groupSaved(w, r, id)
}

// groupSaved returns to the group's page, or home if the change took away
// the signed-in user's admin role.
func (u *UI) groupSaved(w http.ResponseWriter, r *http.Request, id string) {
	if p, _ := auth.FromContext(r.Context()); p != nil {
		if v, err := u.svc.GetUserView(r.Context(), p.User.ID); err != nil || !(v.IsAdmin || len(v.AdminVia) > 0) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, groupURL(id), http.StatusSeeOther)
}

// userAndGroupDeletions confirm and delete users and groups.
func (u *UI) userAndGroupDeletions() (user, group deletion) {
	user = deletion{
		perm: "",
		confirm: func(r *http.Request) (confirmData, error) {
			v, err := u.svc.GetUserView(r.Context(), r.PathValue("user"))
			if err != nil {
				return confirmData{}, err
			}
			return confirmData{
				Crumbs: []crumb{{"Users & groups", usersURL}, {v.Username, userURL(v.ID)}, {"Delete", ""}},
				Title:  "Delete user " + v.Username + "?", Button: "Delete user", CancelURL: userURL(v.ID),
				Message: "Their API tokens, project roles and group memberships go too. The audit log keeps their name. " +
					"Someone who signs in with single sign-on gets a new account at their next sign-in; disable them instead to keep them out.",
			}, nil
		},
		do:   func(r *http.Request) error { return u.svc.DeleteUser(r.Context(), r.PathValue("user")) },
		done: func(*http.Request) string { return usersURL },
	}
	group = deletion{
		perm: "",
		confirm: func(r *http.Request) (confirmData, error) {
			g, err := u.svc.GetGroup(r.Context(), r.PathValue("group"))
			if err != nil {
				return confirmData{}, err
			}
			msg := "Its members lose the project roles and admin role it gave them."
			if g.Source == store.GroupOIDC {
				msg += " Single sign-on creates it again when one of its members signs in."
			}
			return confirmData{
				Crumbs: []crumb{{"Users & groups", usersURL + "#groups"}, {g.Name, groupURL(g.ID)}, {"Delete", ""}},
				Title:  "Delete group " + g.Name + "?", Button: "Delete group", CancelURL: groupURL(g.ID), Message: msg,
			}, nil
		},
		do:   func(r *http.Request) error { return u.svc.DeleteGroup(r.Context(), r.PathValue("group")) },
		done: func(*http.Request) string { return usersURL + "#groups" },
	}
	return user, group
}
