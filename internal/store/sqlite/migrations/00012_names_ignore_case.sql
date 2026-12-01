-- +goose Up
-- Names of jobs, triggers, inventories, credentials and repositories may now
-- have capitals and spaces (D-104); keep them unique per project ignoring case,
-- so "Deploy" and "deploy" cannot both exist. Existing names are lowercase.
CREATE UNIQUE INDEX jobs_project_name_ci ON jobs (project_id, lower(name));
CREATE UNIQUE INDEX inventories_project_name_ci ON inventories (project_id, lower(name));
CREATE UNIQUE INDEX credentials_project_name_ci ON credentials (project_id, lower(name));
CREATE UNIQUE INDEX repositories_project_name_ci ON repositories (project_id, lower(name));
CREATE UNIQUE INDEX schedules_project_name_ci ON schedules (project_id, lower(name));
CREATE UNIQUE INDEX webhooks_project_name_ci ON webhooks (project_id, lower(name));
CREATE UNIQUE INDEX chain_rules_project_name_ci ON chain_rules (project_id, lower(name));

-- +goose Down
DROP INDEX jobs_project_name_ci;
DROP INDEX inventories_project_name_ci;
DROP INDEX credentials_project_name_ci;
DROP INDEX repositories_project_name_ci;
DROP INDEX schedules_project_name_ci;
DROP INDEX webhooks_project_name_ci;
DROP INDEX chain_rules_project_name_ci;
