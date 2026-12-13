-- name: CreateProject :one
INSERT INTO projects (id, name, description, max_concurrent, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(max_concurrent), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetProject :one
SELECT * FROM projects WHERE id = sqlc.arg(id);

-- name: GetProjectByName :one
SELECT * FROM projects WHERE name = sqlc.arg(name);

-- name: ListProjects :many
SELECT * FROM projects WHERE id > sqlc.arg(after) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: ListProjectsForUser :many
SELECT p.* FROM projects p
WHERE p.id > sqlc.arg(after) AND (
    EXISTS (SELECT 1 FROM role_bindings rb WHERE rb.project_id = p.id AND rb.user_id = sqlc.arg(user_id))
    OR EXISTS (SELECT 1 FROM group_role_bindings grb JOIN user_group_members m ON m.group_id = grb.group_id
               WHERE grb.project_id = p.id AND m.user_id = sqlc.arg(user_id)))
ORDER BY p.id
LIMIT sqlc.arg(max_rows);

-- name: UpdateProject :one
UPDATE projects SET description = sqlc.arg(description), max_concurrent = sqlc.arg(max_concurrent), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = sqlc.arg(id);
