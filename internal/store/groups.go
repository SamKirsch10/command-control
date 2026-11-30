package store

import (
	"context"
	"time"
)

// Group sources (SEC-G1).
const (
	GroupLocal = "local"
	GroupOIDC  = "oidc"
)

// Group is a set of users that can be given roles, locally managed or
// synced from an OIDC group claim.
type Group struct {
	ID          string
	Name        string
	Description string
	Source      string
	// IsAdmin makes every member a global admin.
	IsAdmin     bool
	MemberCount int64 // set by ListGroups
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// NewGroup holds the fields for creating a group.
type NewGroup struct {
	Name        string
	Description string
	Source      string
	IsAdmin     bool
}

// GroupRoleBinding grants a group's members a role in a project.
type GroupRoleBinding struct {
	ID          string
	ProjectID   string
	ProjectName string // set by ListGroupRoleBindings
	GroupID     string
	GroupName   string // set by ListProjectGroupRoleBindings
	GroupSource string
	Role        string
	CreatedAt   time.Time
}

// roleRank orders project roles, highest last.
var roleRank = map[string]int{RoleViewer: 1, RoleOperator: 2, RoleEditor: 3, RoleProjectAdmin: 4}

// HighestRole returns the strongest of roles, or "".
func HighestRole(roles []string) string {
	best := ""
	for _, r := range roles {
		if roleRank[r] > roleRank[best] {
			best = r
		}
	}
	return best
}

// GroupQueries manages groups, their members and their project roles.
type GroupQueries interface {
	CreateGroup(ctx context.Context, g NewGroup) (Group, error)
	GetGroup(ctx context.Context, id string) (Group, error)
	GetGroupByName(ctx context.Context, source, name string) (Group, error)
	ListGroups(ctx context.Context) ([]Group, error)
	ListUserGroups(ctx context.Context, userID string) ([]Group, error)
	// UpdateGroup saves Description and IsAdmin.
	UpdateGroup(ctx context.Context, g Group) (Group, error)
	DeleteGroup(ctx context.Context, id string) error
	// AddGroupMember is a no-op if the user is already a member.
	AddGroupMember(ctx context.Context, groupID, userID string) error
	RemoveGroupMember(ctx context.Context, groupID, userID string) error
	ListGroupMembers(ctx context.Context, groupID string) ([]User, error)
	// IsUserGroupAdmin reports whether one of the user's groups is an admin group.
	IsUserGroupAdmin(ctx context.Context, userID string) (bool, error)

	// SetGroupRoleBinding creates or replaces a group's role in a project.
	SetGroupRoleBinding(ctx context.Context, projectID, groupID, role string) (GroupRoleBinding, error)
	DeleteGroupRoleBinding(ctx context.Context, projectID, groupID string) error
	ListProjectGroupRoleBindings(ctx context.Context, projectID string) ([]GroupRoleBinding, error)
	ListGroupRoleBindings(ctx context.Context, groupID string) ([]GroupRoleBinding, error)

	// GetUserByOIDC finds the user an OIDC identity signed in as.
	GetUserByOIDC(ctx context.Context, issuer, subject string) (User, error)
	// SetUserOIDC links a user to an OIDC identity ("" unlinks).
	SetUserOIDC(ctx context.Context, userID, issuer, subject string) error
}
