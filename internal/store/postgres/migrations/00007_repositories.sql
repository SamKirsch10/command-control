-- +goose Up
-- Git repositories (sdd/git-sync.md). The webhook secret is sealed with the
-- master key. last_* describe the most recent sync.
CREATE TABLE repositories (
    id                    TEXT    NOT NULL PRIMARY KEY,
    project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name                  TEXT    NOT NULL,
    description           TEXT    NOT NULL DEFAULT '',
    url                   TEXT    NOT NULL,
    ref                   TEXT    NOT NULL DEFAULT 'main',
    credential_id         TEXT    REFERENCES credentials (id) DEFERRABLE INITIALLY DEFERRED,
    resource_dir          TEXT    NOT NULL DEFAULT '.command-control',
    sync_interval_seconds INTEGER NOT NULL DEFAULT 300,
    webhook_secret        TEXT    NOT NULL DEFAULT '',
    last_commit           TEXT    NOT NULL DEFAULT '',
    last_sync_at          TIMESTAMPTZ,
    last_sync_status      TEXT    NOT NULL DEFAULT '',
    last_sync_error       TEXT    NOT NULL DEFAULT '',
    created_at            TIMESTAMPTZ NOT NULL,
    updated_at            TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);
CREATE INDEX repositories_credential_id ON repositories (credential_id);

-- One row per sync attempt (GIT-7). summary lists the resources created,
-- updated and deleted.
CREATE TABLE repository_syncs (
    id              TEXT    NOT NULL PRIMARY KEY,
    repository_id   TEXT    NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    trigger         TEXT    NOT NULL,
    status          TEXT    NOT NULL CHECK (status IN ('succeeded', 'failed')),
    commit_sha      TEXT    NOT NULL DEFAULT '',
    previous_commit TEXT    NOT NULL DEFAULT '',
    author          TEXT    NOT NULL DEFAULT '',
    message         TEXT    NOT NULL DEFAULT '',
    summary         JSONB    NOT NULL DEFAULT '{}',
    error           TEXT    NOT NULL DEFAULT '',
    started_at      TIMESTAMPTZ NOT NULL,
    finished_at     TIMESTAMPTZ NOT NULL
);
CREATE INDEX repository_syncs_repository ON repository_syncs (repository_id, id);

-- Resources defined in a repository are read-only (D-018); origin_* say
-- where they come from.
ALTER TABLE jobs ADD COLUMN origin_repository_id TEXT REFERENCES repositories (id) ON DELETE CASCADE;
ALTER TABLE jobs ADD COLUMN origin_path TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN origin_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE inventories ADD COLUMN origin_repository_id TEXT REFERENCES repositories (id) ON DELETE CASCADE;
ALTER TABLE inventories ADD COLUMN origin_path TEXT NOT NULL DEFAULT '';
ALTER TABLE inventories ADD COLUMN origin_commit TEXT NOT NULL DEFAULT '';

-- Ansible inventories: where nodes come from (source), and the last
-- inventory sync (D-024, D-029).
ALTER TABLE inventories ADD COLUMN source JSONB NOT NULL DEFAULT '{}';
ALTER TABLE inventories ADD COLUMN sync_status TEXT NOT NULL DEFAULT '';
ALTER TABLE inventories ADD COLUMN sync_error TEXT NOT NULL DEFAULT '';
ALTER TABLE inventories ADD COLUMN synced_at TIMESTAMPTZ;
ALTER TABLE inventories ADD COLUMN synced_commit TEXT NOT NULL DEFAULT '';
ALTER TABLE inventories ADD COLUMN sync_execution_id TEXT NOT NULL DEFAULT '';

-- Repository commits an execution runs with, pinned when it is queued (GIT-3).
ALTER TABLE executions ADD COLUMN repositories JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE executions DROP COLUMN repositories;
ALTER TABLE inventories DROP COLUMN sync_execution_id;
ALTER TABLE inventories DROP COLUMN synced_commit;
ALTER TABLE inventories DROP COLUMN synced_at;
ALTER TABLE inventories DROP COLUMN sync_error;
ALTER TABLE inventories DROP COLUMN sync_status;
ALTER TABLE inventories DROP COLUMN source;
ALTER TABLE inventories DROP COLUMN origin_commit;
ALTER TABLE inventories DROP COLUMN origin_path;
ALTER TABLE inventories DROP COLUMN origin_repository_id;
ALTER TABLE jobs DROP COLUMN origin_commit;
ALTER TABLE jobs DROP COLUMN origin_path;
ALTER TABLE jobs DROP COLUMN origin_repository_id;
DROP TABLE repository_syncs;
DROP TABLE repositories;
