package store

import (
	"context"
	"time"

	"github.com/oklog/ulid/v2"
)

// NewID returns a new lexically sortable unique ID (a ULID). IDs from one
// process increase monotonically, even within the same millisecond.
func NewID() string {
	return ulid.Make().String()
}

// Roles that can be bound to a user in a project (D-041). The global admin
// role is User.IsAdmin rather than a binding.
const (
	RoleProjectAdmin = "project-admin"
	RoleEditor       = "editor"
	RoleOperator     = "operator"
	RoleViewer       = "viewer"
)

// User is a local user account.
type User struct {
	ID          string
	Username    string
	DisplayName string
	// PasswordHash is an argon2id PHC string, or "" if password login is disabled.
	PasswordHash string
	IsAdmin      bool
	Disabled     bool
	// SessionEpoch is embedded in session cookies. Bumping it invalidates every
	// existing session of the user.
	SessionEpoch int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastLoginAt  *time.Time
	// OIDCIssuer and OIDCSubject identify a user who signs in through OIDC.
	OIDCIssuer  string
	OIDCSubject string
	// Theme is the UI's color scheme: ThemeSystem, ThemeLight or ThemeDark.
	Theme string
	// Timezone is the IANA time zone the UI shows times in (D-116).
	Timezone string
}

// UI color schemes (D-107).
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// NewUser holds the fields for creating a user.
type NewUser struct {
	Username     string
	DisplayName  string
	PasswordHash string
	IsAdmin      bool
}

// APIToken is a bearer token's metadata. The secret itself is never stored.
type APIToken struct {
	ID         string
	UserID     string
	Name       string
	SecretHash string
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// NewAPIToken holds the fields for creating a token. The caller picks the ID
// because it is embedded in the token string.
type NewAPIToken struct {
	ID         string
	UserID     string
	Name       string
	SecretHash string
	ExpiresAt  *time.Time
}

// Project is the top-level namespace and RBAC boundary.
type Project struct {
	ID            string
	Name          string
	Description   string
	MaxConcurrent int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// NewProject holds the fields for creating a project.
type NewProject struct {
	Name          string
	Description   string
	MaxConcurrent int
}

// RoleBinding grants a user a role in a project. Username and ProjectName are
// filled in by list queries.
type RoleBinding struct {
	ID          string
	ProjectID   string
	UserID      string
	Role        string
	CreatedAt   time.Time
	Username    string
	ProjectName string
}

// NewRoleBinding holds the fields for creating a role binding.
type NewRoleBinding struct {
	ProjectID string
	UserID    string
	Role      string
}

// Page selects a slice of an ID-ordered list: items with ID > After, at most Limit.
type Page struct {
	After string
	Limit int
}

// UserQueries manages users.
type UserQueries interface {
	CreateUser(ctx context.Context, u NewUser) (User, error)
	GetUser(ctx context.Context, id string) (User, error)
	GetUserByUsername(ctx context.Context, username string) (User, error)
	ListUsers(ctx context.Context, page Page) ([]User, error)
	// UpdateUser saves DisplayName, IsAdmin and Disabled.
	UpdateUser(ctx context.Context, u User) (User, error)
	// SetUserPassword replaces the hash and bumps SessionEpoch.
	SetUserPassword(ctx context.Context, id, passwordHash string) (User, error)
	SetUserTheme(ctx context.Context, id, theme string) (User, error)
	SetUserTimezone(ctx context.Context, id, timezone string) (User, error)
	BumpSessionEpoch(ctx context.Context, id string) (User, error)
	RecordUserLogin(ctx context.Context, id string, at time.Time) error
	DeleteUser(ctx context.Context, id string) error
	CountUsers(ctx context.Context) (int64, error)
	// CountActiveAdmins counts admins that are not disabled.
	CountActiveAdmins(ctx context.Context) (int64, error)
}

// APITokenQueries manages API tokens.
type APITokenQueries interface {
	CreateAPIToken(ctx context.Context, t NewAPIToken) (APIToken, error)
	GetAPIToken(ctx context.Context, id string) (APIToken, error)
	ListAPITokens(ctx context.Context, userID string) ([]APIToken, error)
	DeleteAPIToken(ctx context.Context, userID, id string) error
	TouchAPIToken(ctx context.Context, id string, at time.Time) error
}

// ProjectQueries manages projects.
type ProjectQueries interface {
	CreateProject(ctx context.Context, p NewProject) (Project, error)
	GetProject(ctx context.Context, id string) (Project, error)
	GetProjectByName(ctx context.Context, name string) (Project, error)
	ListProjects(ctx context.Context, page Page) ([]Project, error)
	// ListProjectsForUser lists projects the user has a role binding in.
	ListProjectsForUser(ctx context.Context, userID string, page Page) ([]Project, error)
	// UpdateProject saves Description and MaxConcurrent.
	UpdateProject(ctx context.Context, p Project) (Project, error)
	DeleteProject(ctx context.Context, id string) error
}

// RoleBindingQueries manages project role bindings.
type RoleBindingQueries interface {
	CreateRoleBinding(ctx context.Context, b NewRoleBinding) (RoleBinding, error)
	GetRoleBinding(ctx context.Context, id string) (RoleBinding, error)
	ListProjectRoleBindings(ctx context.Context, projectID string) ([]RoleBinding, error)
	ListUserRoleBindings(ctx context.Context, userID string) ([]RoleBinding, error)
	// GetUserProjectRole returns the user's role in the project, the
	// highest of their own and their groups', or ErrNotFound.
	GetUserProjectRole(ctx context.Context, userID, projectID string) (string, error)
	DeleteRoleBinding(ctx context.Context, id string) error
}
