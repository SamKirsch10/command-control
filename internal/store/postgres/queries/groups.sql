-- name: CreateGroup :one
INSERT INTO user_groups (id, name, description, source, is_admin, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(source), sqlc.arg(is_admin), sqlc.arg(created_at),
        sqlc.arg(updated_at))
RETURNING *;

-- name: GetGroup :one
SELECT * FROM user_groups WHERE id = sqlc.arg(id);

-- name: GetGroupByName :one
SELECT * FROM user_groups WHERE source = sqlc.arg(source) AND name = sqlc.arg(name);

-- name: ListGroups :many
SELECT g.*, (SELECT count(*) FROM user_group_members m WHERE m.group_id = g.id) AS member_count
FROM user_groups g ORDER BY g.source, g.name;

-- name: ListUserGroups :many
SELECT g.* FROM user_groups g JOIN user_group_members m ON m.group_id = g.id
WHERE m.user_id = sqlc.arg(user_id) ORDER BY g.source, g.name;

-- name: UpdateGroup :one
UPDATE user_groups SET description = sqlc.arg(description), is_admin = sqlc.arg(is_admin), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteGroup :execrows
DELETE FROM user_groups WHERE id = sqlc.arg(id);

-- name: AddGroupMember :exec
INSERT INTO user_group_members (group_id, user_id, created_at) VALUES (sqlc.arg(group_id), sqlc.arg(user_id), sqlc.arg(created_at))
ON CONFLICT (group_id, user_id) DO NOTHING;

-- name: RemoveGroupMember :execrows
DELETE FROM user_group_members WHERE group_id = sqlc.arg(group_id) AND user_id = sqlc.arg(user_id);

-- name: ListGroupMembers :many
SELECT u.* FROM users u JOIN user_group_members m ON m.user_id = u.id WHERE m.group_id = sqlc.arg(group_id) ORDER BY u.username;

-- name: IsUserGroupAdmin :one
SELECT EXISTS (SELECT 1 FROM user_group_members m JOIN user_groups g ON g.id = m.group_id
               WHERE m.user_id = sqlc.arg(user_id) AND g.is_admin) AS is_admin;

-- name: UpsertGroupRoleBinding :one
INSERT INTO group_role_bindings (id, project_id, group_id, role, created_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(group_id), sqlc.arg(role), sqlc.arg(created_at))
ON CONFLICT (project_id, group_id) DO UPDATE SET role = excluded.role
RETURNING *;

-- name: DeleteGroupRoleBinding :execrows
DELETE FROM group_role_bindings WHERE project_id = sqlc.arg(project_id) AND group_id = sqlc.arg(group_id);

-- name: ListProjectGroupRoleBindings :many
SELECT grb.*, g.name AS group_name, g.source AS group_source FROM group_role_bindings grb
JOIN user_groups g ON g.id = grb.group_id
WHERE grb.project_id = sqlc.arg(project_id) ORDER BY g.source, g.name;

-- name: ListGroupRoleBindings :many
SELECT grb.*, p.name AS project_name FROM group_role_bindings grb JOIN projects p ON p.id = grb.project_id
WHERE grb.group_id = sqlc.arg(group_id) ORDER BY p.name;

-- name: GetUserByOIDC :one
SELECT * FROM users WHERE oidc_issuer = sqlc.arg(oidc_issuer) AND oidc_subject = sqlc.arg(oidc_subject);

-- name: SetUserOIDC :execrows
UPDATE users SET oidc_issuer = sqlc.narg(oidc_issuer), oidc_subject = sqlc.narg(oidc_subject) WHERE id = sqlc.arg(id);
