-- name: CreateProject :one
INSERT INTO projects (id, name, description, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetProject :one
SELECT * FROM projects WHERE id = sqlc.arg(id);

-- name: GetProjectByName :one
SELECT * FROM projects WHERE name = sqlc.arg(name);

-- name: ListProjects :many
SELECT * FROM projects WHERE id > sqlc.arg(after) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: ListProjectsForUser :many
SELECT p.* FROM projects p
JOIN role_bindings rb ON rb.project_id = p.id
WHERE rb.user_id = sqlc.arg(user_id) AND p.id > sqlc.arg(after)
ORDER BY p.id
LIMIT sqlc.arg(max_rows);

-- name: UpdateProject :one
UPDATE projects SET description = sqlc.arg(description), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = sqlc.arg(id);
