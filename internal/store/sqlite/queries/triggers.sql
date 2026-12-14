-- name: CreateSchedule :one
INSERT INTO schedules (id, project_id, job_id, name, description, cron, timezone, options, enabled, misfire,
                       misfire_grace_seconds, next_fire_at, origin_repository_id, origin_path, origin_commit, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(job_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(cron),
        sqlc.arg(timezone), sqlc.arg(options), sqlc.arg(enabled), sqlc.arg(misfire), sqlc.arg(misfire_grace_seconds),
        sqlc.narg(next_fire_at), sqlc.narg(origin_repository_id), sqlc.arg(origin_path), sqlc.arg(origin_commit),
        sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetSchedule :one
SELECT * FROM schedules WHERE id = sqlc.arg(id);

-- name: GetScheduleByName :one
SELECT * FROM schedules WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListSchedules :many
SELECT * FROM schedules WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: ListSchedulesByJob :many
SELECT * FROM schedules WHERE job_id = sqlc.arg(job_id) ORDER BY name;

-- name: ListSchedulesByOrigin :many
SELECT * FROM schedules WHERE origin_repository_id = sqlc.arg(origin_repository_id) ORDER BY name;

-- name: UpdateSchedule :one
UPDATE schedules
SET name = sqlc.arg(name), job_id = sqlc.arg(job_id), description = sqlc.arg(description), cron = sqlc.arg(cron), timezone = sqlc.arg(timezone),
    options = sqlc.arg(options), enabled = sqlc.arg(enabled), misfire = sqlc.arg(misfire),
    misfire_grace_seconds = sqlc.arg(misfire_grace_seconds), next_fire_at = sqlc.narg(next_fire_at),
    origin_repository_id = sqlc.narg(origin_repository_id), origin_path = sqlc.arg(origin_path),
    origin_commit = sqlc.arg(origin_commit), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteSchedule :execrows
DELETE FROM schedules WHERE id = sqlc.arg(id);

-- name: ListDueSchedules :many
SELECT * FROM schedules WHERE enabled AND next_fire_at IS NOT NULL AND next_fire_at <= sqlc.arg(now) ORDER BY next_fire_at;

-- name: AdvanceSchedule :execrows
UPDATE schedules SET next_fire_at = sqlc.narg(next_fire_at), last_fire_at = sqlc.arg(last_fire_at)
WHERE id = sqlc.arg(id) AND next_fire_at = sqlc.arg(prev);

-- name: CreateScheduleEvent :exec
INSERT INTO schedule_events (id, schedule_id, fire_at, status, execution_id, message, created_at)
VALUES (sqlc.arg(id), sqlc.arg(schedule_id), sqlc.arg(fire_at), sqlc.arg(status), sqlc.arg(execution_id), sqlc.arg(message),
        sqlc.arg(created_at));

-- name: PruneScheduleEvents :exec
DELETE FROM schedule_events
WHERE schedule_events.schedule_id = sqlc.arg(schedule_id) AND schedule_events.id NOT IN (
    SELECT e.id FROM schedule_events e WHERE e.schedule_id = sqlc.arg(schedule_id) ORDER BY e.id DESC LIMIT sqlc.arg(keep_rows));

-- name: ListScheduleEvents :many
SELECT * FROM schedule_events WHERE schedule_id = sqlc.arg(schedule_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: CreateWebhook :one
INSERT INTO webhooks (id, project_id, job_id, name, description, token, auth_type, auth_header, secret, secret_credential_id,
                      secret_key, filters, options, enabled, origin_repository_id, origin_path, origin_commit, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(job_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(token),
        sqlc.arg(auth_type), sqlc.arg(auth_header), sqlc.arg(secret), sqlc.narg(secret_credential_id), sqlc.arg(secret_key),
        sqlc.arg(filters), sqlc.arg(options), sqlc.arg(enabled), sqlc.narg(origin_repository_id), sqlc.arg(origin_path),
        sqlc.arg(origin_commit), sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetWebhook :one
SELECT * FROM webhooks WHERE id = sqlc.arg(id);

-- name: GetWebhookByToken :one
SELECT * FROM webhooks WHERE token = sqlc.arg(token);

-- name: GetWebhookByName :one
SELECT * FROM webhooks WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListWebhooks :many
SELECT * FROM webhooks WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: ListAllWebhooks :many
SELECT * FROM webhooks ORDER BY id;

-- name: ListWebhooksByJob :many
SELECT * FROM webhooks WHERE job_id = sqlc.arg(job_id) ORDER BY name;

-- name: ListWebhooksByOrigin :many
SELECT * FROM webhooks WHERE origin_repository_id = sqlc.arg(origin_repository_id) ORDER BY name;

-- name: UpdateWebhook :one
UPDATE webhooks
SET name = sqlc.arg(name), job_id = sqlc.arg(job_id), description = sqlc.arg(description), auth_type = sqlc.arg(auth_type),
    auth_header = sqlc.arg(auth_header), secret = sqlc.arg(secret), secret_credential_id = sqlc.narg(secret_credential_id),
    secret_key = sqlc.arg(secret_key), filters = sqlc.arg(filters), options = sqlc.arg(options), enabled = sqlc.arg(enabled),
    origin_repository_id = sqlc.narg(origin_repository_id), origin_path = sqlc.arg(origin_path),
    origin_commit = sqlc.arg(origin_commit), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteWebhook :execrows
DELETE FROM webhooks WHERE id = sqlc.arg(id);

-- name: CreateWebhookDelivery :exec
INSERT INTO webhook_deliveries (id, webhook_id, received_at, status, http_status, execution_id, message)
VALUES (sqlc.arg(id), sqlc.arg(webhook_id), sqlc.arg(received_at), sqlc.arg(status), sqlc.arg(http_status),
        sqlc.arg(execution_id), sqlc.arg(message));

-- name: PruneWebhookDeliveries :exec
DELETE FROM webhook_deliveries
WHERE webhook_deliveries.webhook_id = sqlc.arg(webhook_id) AND webhook_deliveries.id NOT IN (
    SELECT d.id FROM webhook_deliveries d WHERE d.webhook_id = sqlc.arg(webhook_id) ORDER BY d.id DESC LIMIT sqlc.arg(keep_rows));

-- name: ListWebhookDeliveries :many
SELECT * FROM webhook_deliveries WHERE webhook_id = sqlc.arg(webhook_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: CreateChainRule :one
INSERT INTO chain_rules (id, project_id, name, from_job_id, to_job_id, on_status, options, enabled, origin_repository_id,
                         origin_path, origin_commit, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(name), sqlc.arg(from_job_id), sqlc.arg(to_job_id), sqlc.arg(on_status),
        sqlc.arg(options), sqlc.arg(enabled), sqlc.narg(origin_repository_id), sqlc.arg(origin_path), sqlc.arg(origin_commit),
        sqlc.arg(created_at), sqlc.arg(updated_at))
RETURNING *;

-- name: GetChainRule :one
SELECT * FROM chain_rules WHERE id = sqlc.arg(id);

-- name: GetChainRuleByName :one
SELECT * FROM chain_rules WHERE project_id = sqlc.arg(project_id) AND lower(name) = lower(sqlc.arg(name));

-- name: ListChainRules :many
SELECT * FROM chain_rules WHERE project_id = sqlc.arg(project_id) ORDER BY name;

-- name: ListChainRulesFrom :many
SELECT * FROM chain_rules WHERE from_job_id = sqlc.arg(from_job_id) ORDER BY name;

-- name: ListChainRulesTo :many
SELECT * FROM chain_rules WHERE to_job_id = sqlc.arg(to_job_id) ORDER BY name;

-- name: ListChainRulesByOrigin :many
SELECT * FROM chain_rules WHERE origin_repository_id = sqlc.arg(origin_repository_id) ORDER BY name;

-- name: UpdateChainRule :one
UPDATE chain_rules
SET name = sqlc.arg(name), from_job_id = sqlc.arg(from_job_id), to_job_id = sqlc.arg(to_job_id), on_status = sqlc.arg(on_status),
    options = sqlc.arg(options), enabled = sqlc.arg(enabled), origin_repository_id = sqlc.narg(origin_repository_id),
    origin_path = sqlc.arg(origin_path), origin_commit = sqlc.arg(origin_commit), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteChainRule :execrows
DELETE FROM chain_rules WHERE id = sqlc.arg(id);
