// Code shared verbatim by the sqlite and postgres packages (only the package
// clause and gen import differ); dialect specifics live in cols.go.
// TestSharedAdaptersInSync (store/opener) fails if the copies drift apart.

package postgres

import (
	"context"

	"github.com/samkirsch10/command-control/internal/store"
	gen "github.com/samkirsch10/command-control/internal/store/postgres/gen"
)

func toGroup(r gen.UserGroup) (store.Group, error) {
	var c conv
	g := store.Group{ID: r.ID, Name: r.Name, Description: r.Description, Source: r.Source, IsAdmin: r.IsAdmin,
		CreatedAt: c.time(r.CreatedAt), UpdatedAt: c.time(r.UpdatedAt)}
	return g, c.err
}

func toGroups(rows []gen.UserGroup) ([]store.Group, error) {
	out := make([]store.Group, 0, len(rows))
	for _, r := range rows {
		g, err := toGroup(r)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

func (q queries) CreateGroup(ctx context.Context, g store.NewGroup) (store.Group, error) {
	now := store.Now()
	r, err := q.q.CreateGroup(ctx, gen.CreateGroupParams{ID: store.NewID(), Name: g.Name, Description: g.Description, Source: g.Source,
		IsAdmin: g.IsAdmin, CreatedAt: timeCol(now), UpdatedAt: timeCol(now)})
	if err != nil {
		return store.Group{}, mapErr(err, "create group "+g.Name)
	}
	return toGroup(r)
}

func (q queries) GetGroup(ctx context.Context, id string) (store.Group, error) {
	r, err := q.q.GetGroup(ctx, id)
	if err != nil {
		return store.Group{}, mapErr(err, "group "+id)
	}
	return toGroup(r)
}

func (q queries) GetGroupByName(ctx context.Context, source, name string) (store.Group, error) {
	r, err := q.q.GetGroupByName(ctx, gen.GetGroupByNameParams{Source: source, Name: name})
	if err != nil {
		return store.Group{}, mapErr(err, "group "+name)
	}
	return toGroup(r)
}

func (q queries) ListGroups(ctx context.Context) ([]store.Group, error) {
	rows, err := q.q.ListGroups(ctx)
	if err != nil {
		return nil, mapErr(err, "list groups")
	}
	out := make([]store.Group, 0, len(rows))
	for _, r := range rows {
		g, err := toGroup(gen.UserGroup{ID: r.ID, Name: r.Name, Description: r.Description, Source: r.Source, IsAdmin: r.IsAdmin,
			CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
		if err != nil {
			return nil, err
		}
		g.MemberCount = r.MemberCount
		out = append(out, g)
	}
	return out, nil
}

func (q queries) ListUserGroups(ctx context.Context, userID string) ([]store.Group, error) {
	rows, err := q.q.ListUserGroups(ctx, userID)
	if err != nil {
		return nil, mapErr(err, "list user groups")
	}
	return toGroups(rows)
}

func (q queries) UpdateGroup(ctx context.Context, g store.Group) (store.Group, error) {
	r, err := q.q.UpdateGroup(ctx, gen.UpdateGroupParams{ID: g.ID, Description: g.Description, IsAdmin: g.IsAdmin, UpdatedAt: timeCol(store.Now())})
	if err != nil {
		return store.Group{}, mapErr(err, "update group "+g.Name)
	}
	return toGroup(r)
}

func (q queries) DeleteGroup(ctx context.Context, id string) error {
	n, err := q.q.DeleteGroup(ctx, id)
	return rowsOrNotFound(n, err, "group "+id)
}

func (q queries) AddGroupMember(ctx context.Context, groupID, userID string) error {
	return mapErr(q.q.AddGroupMember(ctx, gen.AddGroupMemberParams{GroupID: groupID, UserID: userID, CreatedAt: timeCol(store.Now())}), "add group member")
}

func (q queries) RemoveGroupMember(ctx context.Context, groupID, userID string) error {
	n, err := q.q.RemoveGroupMember(ctx, gen.RemoveGroupMemberParams{GroupID: groupID, UserID: userID})
	return rowsOrNotFound(n, err, "group member")
}

func (q queries) ListGroupMembers(ctx context.Context, groupID string) ([]store.User, error) {
	rows, err := q.q.ListGroupMembers(ctx, groupID)
	if err != nil {
		return nil, mapErr(err, "list group members")
	}
	out := make([]store.User, 0, len(rows))
	for _, r := range rows {
		u, err := userRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

func (q queries) IsUserGroupAdmin(ctx context.Context, userID string) (bool, error) {
	ok, err := q.q.IsUserGroupAdmin(ctx, userID)
	return ok, mapErr(err, "group admin")
}

func (q queries) SetGroupRoleBinding(ctx context.Context, projectID, groupID, role string) (store.GroupRoleBinding, error) {
	r, err := q.q.UpsertGroupRoleBinding(ctx, gen.UpsertGroupRoleBindingParams{ID: store.NewID(), ProjectID: projectID, GroupID: groupID,
		Role: role, CreatedAt: timeCol(store.Now())})
	if err != nil {
		return store.GroupRoleBinding{}, mapErr(err, "group role binding")
	}
	var c conv
	b := store.GroupRoleBinding{ID: r.ID, ProjectID: r.ProjectID, GroupID: r.GroupID, Role: r.Role, CreatedAt: c.time(r.CreatedAt)}
	return b, c.err
}

func (q queries) DeleteGroupRoleBinding(ctx context.Context, projectID, groupID string) error {
	n, err := q.q.DeleteGroupRoleBinding(ctx, gen.DeleteGroupRoleBindingParams{ProjectID: projectID, GroupID: groupID})
	return rowsOrNotFound(n, err, "group role binding")
}

func (q queries) ListProjectGroupRoleBindings(ctx context.Context, projectID string) ([]store.GroupRoleBinding, error) {
	rows, err := q.q.ListProjectGroupRoleBindings(ctx, projectID)
	if err != nil {
		return nil, mapErr(err, "list group role bindings")
	}
	out := make([]store.GroupRoleBinding, 0, len(rows))
	for _, r := range rows {
		var c conv
		b := store.GroupRoleBinding{ID: r.ID, ProjectID: r.ProjectID, GroupID: r.GroupID, GroupName: r.GroupName, GroupSource: r.GroupSource,
			Role: r.Role, CreatedAt: c.time(r.CreatedAt)}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, b)
	}
	return out, nil
}

func (q queries) ListGroupRoleBindings(ctx context.Context, groupID string) ([]store.GroupRoleBinding, error) {
	rows, err := q.q.ListGroupRoleBindings(ctx, groupID)
	if err != nil {
		return nil, mapErr(err, "list group role bindings")
	}
	out := make([]store.GroupRoleBinding, 0, len(rows))
	for _, r := range rows {
		var c conv
		b := store.GroupRoleBinding{ID: r.ID, ProjectID: r.ProjectID, ProjectName: r.ProjectName, GroupID: r.GroupID, Role: r.Role,
			CreatedAt: c.time(r.CreatedAt)}
		if c.err != nil {
			return nil, c.err
		}
		out = append(out, b)
	}
	return out, nil
}

func (q queries) GetUserByOIDC(ctx context.Context, issuer, subject string) (store.User, error) {
	r, err := q.q.GetUserByOIDC(ctx, gen.GetUserByOIDCParams{OidcIssuer: nullString(&issuer), OidcSubject: nullString(&subject)})
	if err != nil {
		return store.User{}, mapErr(err, "user")
	}
	return userRow(r)
}

func (q queries) SetUserOIDC(ctx context.Context, userID, issuer, subject string) error {
	var iss, sub *string
	if issuer != "" {
		iss, sub = &issuer, &subject
	}
	n, err := q.q.SetUserOIDC(ctx, gen.SetUserOIDCParams{ID: userID, OidcIssuer: nullString(iss), OidcSubject: nullString(sub)})
	return rowsOrNotFound(n, err, "user "+userID)
}
