-- name: CreateRoleBinding :one
INSERT INTO role_bindings (id, project_id, user_id, role, created_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(user_id), sqlc.arg(role), sqlc.arg(created_at))
RETURNING *;

-- name: GetRoleBinding :one
SELECT * FROM role_bindings WHERE id = sqlc.arg(id);

-- name: ListProjectRoleBindings :many
SELECT rb.id, rb.project_id, rb.user_id, rb.role, rb.created_at, u.username, p.name AS project_name
FROM role_bindings rb
JOIN users u ON u.id = rb.user_id
JOIN projects p ON p.id = rb.project_id
WHERE rb.project_id = sqlc.arg(project_id)
ORDER BY u.username;

-- name: ListUserRoleBindings :many
SELECT rb.id, rb.project_id, rb.user_id, rb.role, rb.created_at, u.username, p.name AS project_name
FROM role_bindings rb
JOIN users u ON u.id = rb.user_id
JOIN projects p ON p.id = rb.project_id
WHERE rb.user_id = sqlc.arg(user_id)
ORDER BY p.name;

-- name: GetUserProjectRole :one
SELECT role FROM role_bindings WHERE user_id = sqlc.arg(user_id) AND project_id = sqlc.arg(project_id);

-- name: DeleteRoleBinding :execrows
DELETE FROM role_bindings WHERE id = sqlc.arg(id);
