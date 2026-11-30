-- +goose Up
-- Cron schedules (sdd/triggers.md#cron-schedules). next_fire_at is advanced
-- with a conditional update, so a fire time runs once even with several
-- servers.
CREATE TABLE schedules (
    id                    TEXT    NOT NULL PRIMARY KEY,
    project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    job_id                TEXT    NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    name                  TEXT    NOT NULL,
    description           TEXT    NOT NULL DEFAULT '',
    cron                  TEXT    NOT NULL,
    timezone              TEXT    NOT NULL DEFAULT 'UTC',
    options               JSONB    NOT NULL DEFAULT '{}',
    enabled               BOOLEAN NOT NULL DEFAULT TRUE,
    misfire               TEXT    NOT NULL DEFAULT 'skip' CHECK (misfire IN ('skip', 'run-once')),
    misfire_grace_seconds INTEGER NOT NULL DEFAULT 3600,
    next_fire_at          TIMESTAMPTZ,
    last_fire_at          TIMESTAMPTZ,
    origin_repository_id  TEXT    REFERENCES repositories (id) ON DELETE CASCADE,
    origin_path           TEXT    NOT NULL DEFAULT '',
    origin_commit         TEXT    NOT NULL DEFAULT '',
    created_at            TIMESTAMPTZ NOT NULL,
    updated_at            TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);
CREATE INDEX schedules_due ON schedules (enabled, next_fire_at);
CREATE INDEX schedules_job ON schedules (job_id);

-- What happened at each fire time (TRG-S3).
CREATE TABLE schedule_events (
    id           TEXT    NOT NULL PRIMARY KEY,
    schedule_id  TEXT    NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
    fire_at      TIMESTAMPTZ NOT NULL,
    status       TEXT    NOT NULL CHECK (status IN ('started', 'skipped', 'missed', 'failed')),
    execution_id TEXT    NOT NULL DEFAULT '',
    message      TEXT    NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL
);
CREATE INDEX schedule_events_schedule ON schedule_events (schedule_id, id);

-- Inbound webhooks (sdd/triggers.md#webhooks). token is the unguessable part
-- of the URL. The secret is sealed here, or comes from a generic credential
-- (webhooks defined in Git, which can't hold secrets).
CREATE TABLE webhooks (
    id                   TEXT    NOT NULL PRIMARY KEY,
    project_id           TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    job_id               TEXT    NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    name                 TEXT    NOT NULL,
    description          TEXT    NOT NULL DEFAULT '',
    token                TEXT    NOT NULL UNIQUE,
    auth_type            TEXT    NOT NULL CHECK (auth_type IN ('hmac-sha256', 'token')),
    auth_header          TEXT    NOT NULL DEFAULT '',
    secret               TEXT    NOT NULL DEFAULT '',
    secret_credential_id TEXT    REFERENCES credentials (id) DEFERRABLE INITIALLY DEFERRED,
    secret_key           TEXT    NOT NULL DEFAULT '',
    filters              JSONB    NOT NULL DEFAULT '[]',
    options              JSONB    NOT NULL DEFAULT '{}',
    enabled              BOOLEAN NOT NULL DEFAULT TRUE,
    origin_repository_id TEXT    REFERENCES repositories (id) ON DELETE CASCADE,
    origin_path          TEXT    NOT NULL DEFAULT '',
    origin_commit        TEXT    NOT NULL DEFAULT '',
    created_at           TIMESTAMPTZ NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);
CREATE INDEX webhooks_job ON webhooks (job_id);
CREATE INDEX webhooks_secret_credential ON webhooks (secret_credential_id);

CREATE TABLE webhook_deliveries (
    id           TEXT    NOT NULL PRIMARY KEY,
    webhook_id   TEXT    NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    received_at  TIMESTAMPTZ NOT NULL,
    status       TEXT    NOT NULL CHECK (status IN ('accepted', 'filtered', 'skipped', 'rejected', 'failed')),
    http_status  INTEGER NOT NULL,
    execution_id TEXT    NOT NULL DEFAULT '',
    message      TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX webhook_deliveries_webhook ON webhook_deliveries (webhook_id, id);

-- Job chaining (sdd/triggers.md#job-chaining).
CREATE TABLE chain_rules (
    id                   TEXT    NOT NULL PRIMARY KEY,
    project_id           TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name                 TEXT    NOT NULL,
    from_job_id          TEXT    NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    to_job_id            TEXT    NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    on_status            TEXT    NOT NULL CHECK (on_status IN ('succeeded', 'failed', 'any')),
    options              JSONB    NOT NULL DEFAULT '{}',
    enabled              BOOLEAN NOT NULL DEFAULT TRUE,
    origin_repository_id TEXT    REFERENCES repositories (id) ON DELETE CASCADE,
    origin_path          TEXT    NOT NULL DEFAULT '',
    origin_commit        TEXT    NOT NULL DEFAULT '',
    created_at           TIMESTAMPTZ NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);
CREATE INDEX chain_rules_from ON chain_rules (from_job_id);
CREATE INDEX chain_rules_to ON chain_rules (to_job_id);

-- Declared job outputs (D-026), chain links, and which trigger started an
-- execution (a schedule, webhook or chain rule id).
ALTER TABLE executions ADD COLUMN outputs JSONB NOT NULL DEFAULT '{}';
ALTER TABLE executions ADD COLUMN parent_execution_id TEXT;
ALTER TABLE executions ADD COLUMN chain_depth INTEGER NOT NULL DEFAULT 0;
ALTER TABLE executions ADD COLUMN trigger_id TEXT NOT NULL DEFAULT '';
CREATE INDEX executions_parent ON executions (parent_execution_id);

-- +goose Down
DROP INDEX executions_parent;
ALTER TABLE executions DROP COLUMN trigger_id;
ALTER TABLE executions DROP COLUMN chain_depth;
ALTER TABLE executions DROP COLUMN parent_execution_id;
ALTER TABLE executions DROP COLUMN outputs;
DROP TABLE chain_rules;
DROP TABLE webhook_deliveries;
DROP TABLE webhooks;
DROP TABLE schedule_events;
DROP TABLE schedules;
