package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// Limits on what an OIDC groups claim may create.
const (
	maxOIDCGroups      = 200
	maxGroupNameLength = 256
)

// oidcUsername makes a username out of a claim: lowercase, with characters
// usernames can't have replaced by "-" (Jane.Doe@example.com becomes
// jane.doe-example.com).
func oidcUsername(claim string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(claim)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), "-._")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// SignInOIDC finds the user an OIDC identity belongs to, creating it on the
// first sign-in, and syncs its OIDC group memberships (SEC-A3, SEC-G2,
// D-097). The identity provider vouched for the user, so no principal is
// needed. A local user with the same username is never taken over.
func (s *Service) SignInOIDC(ctx context.Context, id auth.OIDCIdentity) (store.User, error) {
	u, err := s.store.GetUserByOIDC(ctx, id.Issuer, id.Subject)
	switch {
	case errors.Is(err, store.ErrNotFound):
		username := oidcUsername(id.Username)
		if !usernameRe.MatchString(username) {
			return store.User{}, invalid("username", "the identity provider's username %q can't be made into a valid username", id.Username)
		}
		if _, err := s.store.GetUserByUsername(ctx, username); err == nil {
			return store.User{}, conflict("username_taken", fmt.Sprintf(
				"the username %s already belongs to an account that doesn't use single sign-on; an admin must rename or delete it first", username))
		} else if !errors.Is(err, store.ErrNotFound) {
			return store.User{}, err
		}
		err = s.store.WithTx(ctx, func(q store.Queries) error {
			var err error
			if u, err = q.CreateUser(ctx, store.NewUser{Username: username, DisplayName: strings.TrimSpace(id.Name)}); err != nil {
				return err
			}
			if err := q.SetUserOIDC(ctx, u.ID, id.Issuer, id.Subject); err != nil {
				return err
			}
			u.OIDCIssuer, u.OIDCSubject = id.Issuer, id.Subject
			return nil
		})
		if errors.Is(err, store.ErrConflict) {
			return store.User{}, conflict("username_taken", "the account was just created by another sign-in; try again")
		}
		if err != nil {
			return store.User{}, err
		}
		s.logger.Info("created user from single sign-on", "user", u.Username, "issuer", id.Issuer)
	case err != nil:
		return store.User{}, err
	}
	if u.Disabled {
		return store.User{}, &Error{Kind: KindForbidden, Code: "user_disabled", Message: "this account is disabled"}
	}
	if name := strings.TrimSpace(id.Name); name != "" && name != u.DisplayName {
		u.DisplayName = name
		if u, err = s.store.UpdateUser(ctx, u); err != nil {
			return store.User{}, err
		}
	}
	if id.Groups != nil {
		if err := s.syncOIDCGroups(ctx, u.ID, id.Groups); err != nil {
			return store.User{}, err
		}
	}
	if err := s.store.RecordUserLogin(ctx, u.ID, store.Now()); err != nil {
		s.logger.Warn("recording login time", "user", u.Username, "error", err)
	}
	return u, nil
}

// syncOIDCGroups makes the user's OIDC groups exactly those in the claim,
// creating groups the first time they're seen. Local groups aren't touched.
func (s *Service) syncOIDCGroups(ctx context.Context, userID string, names []string) error {
	want := map[string]bool{}
	for _, n := range names {
		if n != "" && len(n) <= maxGroupNameLength && len(want) < maxOIDCGroups {
			want[n] = true
		}
	}
	current, err := s.store.ListUserGroups(ctx, userID)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, g := range current {
		if g.Source != store.GroupOIDC {
			continue
		}
		have[g.Name] = true
		if !want[g.Name] {
			if err := s.store.RemoveGroupMember(ctx, g.ID, userID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
	}
	for name := range want {
		if have[name] {
			continue
		}
		g, err := s.store.GetGroupByName(ctx, store.GroupOIDC, name)
		if errors.Is(err, store.ErrNotFound) {
			g, err = s.store.CreateGroup(ctx, store.NewGroup{Name: name, Source: store.GroupOIDC})
			if errors.Is(err, store.ErrConflict) { // created by a concurrent sign-in
				g, err = s.store.GetGroupByName(ctx, store.GroupOIDC, name)
			}
		}
		if err != nil {
			return err
		}
		if err := s.store.AddGroupMember(ctx, g.ID, userID); err != nil {
			return err
		}
	}
	return nil
}
