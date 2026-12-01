-- name: CreateAuditEvent :exec
INSERT INTO audit_events (id, at, actor_id, actor_name, actor_type, action, resource_type, resource_name, project_id, project_name,
                          source_ip, details)
VALUES (sqlc.arg(id), sqlc.arg(at), sqlc.arg(actor_id), sqlc.arg(actor_name), sqlc.arg(actor_type), sqlc.arg(action),
        sqlc.arg(resource_type), sqlc.arg(resource_name), sqlc.arg(project_id), sqlc.arg(project_name), sqlc.arg(source_ip),
        sqlc.arg(details));

-- name: ListAuditEvents :many
SELECT * FROM audit_events
WHERE (CAST(sqlc.arg(before) AS TEXT) = '' OR id < CAST(sqlc.arg(before) AS TEXT))
  AND (CAST(sqlc.arg(actor) AS TEXT) = '' OR actor_name = CAST(sqlc.arg(actor) AS TEXT))
  AND (CAST(sqlc.arg(project) AS TEXT) = '' OR project_name = CAST(sqlc.arg(project) AS TEXT))
  AND (CAST(sqlc.arg(action_prefix) AS TEXT) = '' OR action = CAST(sqlc.arg(action_prefix) AS TEXT) OR action LIKE CAST(sqlc.arg(action_prefix) AS TEXT) || '.%')
  AND (CAST(sqlc.arg(resource) AS TEXT) = '' OR resource_name = CAST(sqlc.arg(resource) AS TEXT))
ORDER BY id DESC
LIMIT sqlc.arg(max_rows);

-- name: DeleteAuditEventsBefore :execrows
DELETE FROM audit_events WHERE at < sqlc.arg(cutoff);
