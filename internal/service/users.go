package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// CreateUserInput is the input to CreateUser.
type CreateUserInput struct {
	Username    string
	DisplayName string
	Password    string
	IsAdmin     bool
}

// UpdateUserInput changes the non-nil fields of a user.
type UpdateUserInput struct {
	DisplayName *string
	IsAdmin     *bool
	Disabled    *bool
}

// ListUsers lists users (admin only).
func (s *Service) ListUsers(ctx context.Context, page store.Page) ([]store.User, string, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, "", err
	}
	users, err := s.store.ListUsers(ctx, page)
	if err != nil {
		return nil, "", err
	}
	var last string
	if len(users) > 0 {
		last = users[len(users)-1].ID
	}
	return users, nextCursor(last, len(users), page.Limit), nil
}

// CreateUser creates a local user (admin only).
func (s *Service) CreateUser(ctx context.Context, in CreateUserInput) (store.User, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.User{}, err
	}
	u, err := CreateUserUnchecked(ctx, s.store, in)
	if err == nil {
		s.audit(ctx, "user.create", "user", u.Username, nil, map[string]any{"admin": u.IsAdmin})
	}
	return u, err
}

// CreateUserUnchecked validates and creates a user without an authorization
// check. It backs CreateUser and the offline `admin user create` command,
// whose authority is direct database access.
func CreateUserUnchecked(ctx context.Context, q store.UserQueries, in CreateUserInput) (store.User, error) {
	username := auth.NormalizeUsername(in.Username)
	var v validator
	v.check(usernameRe.MatchString(username), "username",
		"must be 1-64 characters: lowercase letters, digits, '.', '_' or '-', starting with a letter or digit")
	validDisplayName(&v, "display_name", in.DisplayName)
	if err := auth.ValidatePassword(in.Password); err != nil {
		v.add("password", "%s", err)
	}
	if err := v.err(); err != nil {
		return store.User{}, err
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return store.User{}, err
	}
	u, err := q.CreateUser(ctx, store.NewUser{
		Username: username, DisplayName: strings.TrimSpace(in.DisplayName), PasswordHash: hash, IsAdmin: in.IsAdmin,
	})
	if errors.Is(err, store.ErrConflict) {
		return store.User{}, conflict("username_taken", "username "+username+" is already taken")
	}
	return u, err
}

// GetUser returns a user (admin, or the user themselves).
func (s *Service) GetUser(ctx context.Context, id string) (store.User, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, err
	}
	if !p.Admin && p.User.ID != id {
		return store.User{}, errForbidden
	}
	u, err := s.store.GetUser(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, notFound("user")
	}
	return u, err
}

// UpdateUser changes a user's display name, admin flag or disabled state
// (admin only). The last active admin can't be demoted or disabled.
func (s *Service) UpdateUser(ctx context.Context, id string, in UpdateUserInput) (store.User, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.User{}, err
	}
	var v validator
	if in.DisplayName != nil {
		validDisplayName(&v, "display_name", *in.DisplayName)
	}
	if err := v.err(); err != nil {
		return store.User{}, err
	}

	var out store.User
	runTx := func() error {
		return s.store.WithTx(ctx, func(q store.Queries) error {
			u, err := q.GetUser(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return notFound("user")
			}
			if err != nil {
				return err
			}
			wasActiveAdmin := u.IsAdmin && !u.Disabled
			wasDisabled := u.Disabled
			wasAdmin := u.IsAdmin
			if in.DisplayName != nil {
				u.DisplayName = strings.TrimSpace(*in.DisplayName)
			}
			if in.IsAdmin != nil {
				u.IsAdmin = *in.IsAdmin
			}
			if in.Disabled != nil {
				u.Disabled = *in.Disabled
			}
			if wasActiveAdmin && !(u.IsAdmin && !u.Disabled) {
				if err := ensureAnotherAdmin(ctx, q); err != nil {
					return err
				}
			}
			out, err = q.UpdateUser(ctx, u)
			if err == nil && ((!wasDisabled && out.Disabled) || (wasAdmin && !out.IsAdmin)) {
				out, err = q.BumpSessionEpoch(ctx, out.ID)
			}
			return err
		})
	}
	var err error
	if in.IsAdmin != nil || in.Disabled != nil {
		err = s.store.WithLock(ctx, "admins", runTx)
	} else {
		err = runTx()
	}
	if err == nil {
		s.audit(ctx, "user.update", "user", out.Username, nil, map[string]any{"admin": out.IsAdmin, "disabled": out.Disabled})
	}
	return out, err
}

// DeleteUser deletes a user and their tokens and role bindings (admin only).
func (s *Service) DeleteUser(ctx context.Context, id string) error {
	p, err := requireAdmin(ctx)
	if err != nil {
		return err
	}
	if p.User.ID == id {
		return conflict("cannot_delete_self", "you cannot delete your own account")
	}
	var username string
	err = s.store.WithLock(ctx, "admins", func() error {
		return s.store.WithTx(ctx, func(q store.Queries) error {
			u, err := q.GetUser(ctx, id)
			if errors.Is(err, store.ErrNotFound) {
				return notFound("user")
			}
			if err != nil {
				return err
			}
			if u.IsAdmin && !u.Disabled {
				if err := ensureAnotherAdmin(ctx, q); err != nil {
					return err
				}
			}
			username = u.Username
			return q.DeleteUser(ctx, id)
		})
	})
	if err == nil {
		s.audit(ctx, "user.delete", "user", username, nil, nil)
	}
	return err
}

func ensureAnotherAdmin(ctx context.Context, q store.Queries) error {
	n, err := q.CountActiveAdmins(ctx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return conflict("last_admin", "this is the last active admin; make another user an admin first")
	}
	return nil
}

// SetUserPassword resets a user's password (admin only). All of the user's
// sessions are revoked.
func (s *Service) SetUserPassword(ctx context.Context, id, password string) (store.User, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return store.User{}, err
	}
	u, err := SetPasswordUnchecked(ctx, s.store, id, password)
	if err == nil {
		s.audit(ctx, "user.password_set", "user", u.Username, nil, nil)
	}
	return u, err
}

// SetPasswordUnchecked validates and sets a password without an
// authorization check (see CreateUserUnchecked).
func SetPasswordUnchecked(ctx context.Context, q store.UserQueries, id, password string) (store.User, error) {
	if err := auth.ValidatePassword(password); err != nil {
		return store.User{}, invalid("password", "%s", err)
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return store.User{}, err
	}
	u, err := q.SetUserPassword(ctx, id, hash)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, notFound("user")
	}
	return u, err
}

// RevokeUserSessions logs a user out everywhere (admin, or the user themselves).
func (s *Service) RevokeUserSessions(ctx context.Context, id string) (store.User, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, err
	}
	if !p.Admin && p.User.ID != id {
		return store.User{}, errForbidden
	}
	u, err := s.store.BumpSessionEpoch(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, notFound("user")
	}
	if err == nil {
		s.audit(ctx, "user.sessions_revoke", "user", u.Username, nil, nil)
	}
	return u, err
}

// Me returns the caller and their project role bindings.
func (s *Service) Me(ctx context.Context) (store.User, []store.RoleBinding, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, nil, err
	}
	bindings, err := s.store.ListUserRoleBindings(ctx, p.User.ID)
	return p.User, bindings, err
}

// SetMyTheme sets the caller's UI color scheme (D-107).
func (s *Service) SetMyTheme(ctx context.Context, theme string) (store.User, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, err
	}
	switch theme {
	case store.ThemeSystem, store.ThemeLight, store.ThemeDark:
	default:
		return store.User{}, invalid("theme", "must be %s, %s or %s", store.ThemeSystem, store.ThemeLight, store.ThemeDark)
	}
	return s.store.SetUserTheme(ctx, p.User.ID, theme)
}

// SetMyTimezone sets the IANA time zone the UI shows the caller's times in
// (D-116).
func (s *Service) SetMyTimezone(ctx context.Context, timezone string) (store.User, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, err
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "" || timezone == "Local" {
		return store.User{}, invalid("timezone", "must be an IANA time zone, such as UTC or Europe/Berlin")
	}
	return s.store.SetUserTimezone(ctx, p.User.ID, timezone)
}

// ChangePassword changes the caller's password after verifying the current
// one. Every session of the user is revoked; callers using a session should
// re-issue it with auth.Authenticator.RenewedSessionCookie.
func (s *Service) ChangePassword(ctx context.Context, current, next string) (store.User, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.User{}, err
	}
	now := time.Now()
	if s.pwLimit != nil && s.pwLimit.Blocked(now, p.User.ID) {
		return store.User{}, &Error{Kind: KindRateLimited, Code: "rate_limited", Message: "too many failed password attempts; try again later"}
	}
	u, err := s.store.GetUser(ctx, p.User.ID)
	if err != nil {
		return store.User{}, err
	}
	if ok, _ := auth.VerifyPassword(u.PasswordHash, current); !ok {
		if s.pwLimit != nil {
			s.pwLimit.Fail(now, p.User.ID)
		}
		return store.User{}, invalid("current_password", "is incorrect")
	}
	if s.pwLimit != nil {
		s.pwLimit.Reset(p.User.ID)
	}
	if current == next {
		return store.User{}, invalid("new_password", "must differ from the current password")
	}
	u, err = SetPasswordUnchecked(ctx, s.store, u.ID, next)
	if err == nil {
		s.audit(ctx, "user.password_change", "user", u.Username, nil, nil)
	}
	return u, err
}

// ListMyTokens lists the caller's API tokens.
func (s *Service) ListMyTokens(ctx context.Context) ([]store.APIToken, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	return s.store.ListAPITokens(ctx, p.User.ID)
}

// CreateMyToken creates an API token for the caller. The returned token
// string is shown once and cannot be recovered.
func (s *Service) CreateMyToken(ctx context.Context, name string, expiresAt *time.Time) (store.APIToken, string, error) {
	p, err := principal(ctx)
	if err != nil {
		return store.APIToken{}, "", err
	}
	name = strings.TrimSpace(name)
	var v validator
	v.check(name != "" && utf8.RuneCountInString(name) <= maxTokenName, "name", "must be 1-%d characters", maxTokenName)
	if expiresAt != nil {
		v.check(expiresAt.After(time.Now()), "expires_at", "must be in the future")
	}
	if err := v.err(); err != nil {
		return store.APIToken{}, "", err
	}
	g, err := auth.GenerateToken()
	if err != nil {
		return store.APIToken{}, "", err
	}
	t, err := s.store.CreateAPIToken(ctx, store.NewAPIToken{
		ID: g.ID, UserID: p.User.ID, Name: name, SecretHash: g.SecretHash, ExpiresAt: expiresAt,
	})
	if errors.Is(err, store.ErrConflict) {
		return store.APIToken{}, "", conflict("token_name_taken", "you already have a token named "+name)
	}
	if err != nil {
		return store.APIToken{}, "", err
	}
	s.audit(ctx, "token.create", "token", t.Name, nil, map[string]any{"id": t.ID, "expires_at": t.ExpiresAt})
	return t, g.Token, nil
}

// DeleteMyToken revokes one of the caller's API tokens.
func (s *Service) DeleteMyToken(ctx context.Context, id string) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	err = s.store.DeleteAPIToken(ctx, p.User.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("API token")
	}
	if err == nil {
		s.audit(ctx, "token.delete", "token", id, nil, nil)
	}
	return err
}

// UserView is a user with their groups and project roles.
type UserView struct {
	store.User
	Groups []store.Group
	Roles  []store.RoleBinding
	// AdminVia names the admin groups that make the user a global admin.
	AdminVia []string
}

// GetUserView returns a user with their groups and project roles (admin).
func (s *Service) GetUserView(ctx context.Context, id string) (UserView, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return UserView{}, err
	}
	u, err := s.store.GetUser(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return UserView{}, notFound("user")
	}
	if err != nil {
		return UserView{}, err
	}
	v := UserView{User: u}
	if v.Groups, err = s.store.ListUserGroups(ctx, id); err != nil {
		return v, err
	}
	for _, g := range v.Groups {
		if g.IsAdmin {
			v.AdminVia = append(v.AdminVia, g.Name)
		}
	}
	v.Roles, err = s.store.ListUserRoleBindings(ctx, id)
	return v, err
}

// AdminGroupMembers maps each user ID that an admin group makes a global
// admin to those groups' names (admin).
func (s *Service) AdminGroupMembers(ctx context.Context) (map[string][]string, error) {
	if _, err := requireAdmin(ctx); err != nil {
		return nil, err
	}
	groups, err := s.store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, g := range groups {
		if !g.IsAdmin {
			continue
		}
		members, err := s.store.ListGroupMembers(ctx, g.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			out[m.ID] = append(out[m.ID], g.Name)
		}
	}
	return out, nil
}
