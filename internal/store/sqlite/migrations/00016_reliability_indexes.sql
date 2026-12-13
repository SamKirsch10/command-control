-- +goose Up
-- Project concurrency limit (D-033) and indexes for hot lookups and retention.
ALTER TABLE projects ADD COLUMN max_concurrent INTEGER NOT NULL DEFAULT 0;

CREATE INDEX jobs_origin_repository ON jobs (origin_repository_id);
CREATE INDEX inventories_origin_repository ON inventories (origin_repository_id);
CREATE INDEX schedules_origin_repository ON schedules (origin_repository_id);
CREATE INDEX webhooks_origin_repository ON webhooks (origin_repository_id);
CREATE INDEX chain_rules_origin_repository ON chain_rules (origin_repository_id);
CREATE INDEX executions_finished_at ON executions (finished_at);
CREATE INDEX executions_project_kind_job ON executions (project_id, kind, job_id, id);
CREATE INDEX executions_worker_status ON executions (worker, status);

-- +goose Down
DROP INDEX executions_worker_status;
DROP INDEX executions_project_kind_job;
DROP INDEX executions_finished_at;
DROP INDEX chain_rules_origin_repository;
DROP INDEX webhooks_origin_repository;
DROP INDEX schedules_origin_repository;
DROP INDEX inventories_origin_repository;
DROP INDEX jobs_origin_repository;
ALTER TABLE projects DROP COLUMN max_concurrent;
