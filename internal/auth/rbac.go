package auth

import "github.com/samkirsch10/command-control/internal/store"

// Permission is a project-scoped action (D-041). Global actions (creating
// projects, managing users, workers and settings) require the global admin
// role: User.IsAdmin, or membership of an admin group (Principal.Admin).
type Permission string

const (
	PermProjectView         Permission = "project:view"
	PermProjectEdit         Permission = "project:edit"
	PermRoleBindingsManage  Permission = "rolebindings:manage"
	PermExecutionRun        Permission = "execution:run" // run jobs, cancel and retry executions
	PermAdhocRun            Permission = "adhoc:run"
	PermJobEdit             Permission = "job:edit" // jobs, schedules, webhooks, chain rules
	PermInventoryEdit       Permission = "inventory:edit"
	PermCredentialUse       Permission = "credential:use"
	PermCredentialManage    Permission = "credential:manage"
	PermPluginInventoryEdit Permission = "inventory:plugin:edit"
	PermHostKeyAccept       Permission = "hostkey:accept"
	PermRepositoryManage    Permission = "repository:manage"
)

// rolePermissions is the permission matrix in sdd/security.md.
var rolePermissions = map[string]map[Permission]bool{
	store.RoleViewer: set(PermProjectView),
	store.RoleOperator: set(PermProjectView,
		PermExecutionRun),
	store.RoleEditor: set(PermProjectView,
		PermExecutionRun, PermAdhocRun, PermJobEdit, PermInventoryEdit, PermCredentialUse),
	store.RoleProjectAdmin: set(PermProjectView,
		PermExecutionRun, PermAdhocRun, PermJobEdit, PermInventoryEdit, PermCredentialUse,
		PermProjectEdit, PermRoleBindingsManage, PermCredentialManage, PermPluginInventoryEdit,
		PermHostKeyAccept, PermRepositoryManage),
}

// Roles lists the bindable roles, most privileged first.
var Roles = []string{store.RoleProjectAdmin, store.RoleEditor, store.RoleOperator, store.RoleViewer}

// ValidRole reports whether role can be bound in a project.
func ValidRole(role string) bool {
	_, ok := rolePermissions[role]
	return ok
}

// RoleAllows reports whether a project role grants perm.
func RoleAllows(role string, perm Permission) bool {
	return rolePermissions[role][perm]
}

func set(perms ...Permission) map[Permission]bool {
	m := make(map[Permission]bool, len(perms))
	for _, p := range perms {
		m[p] = true
	}
	return m
}
