-- +goose Up
-- Job definitions (sdd/jobs.md). spec is the normalized JSON spec.
CREATE TABLE jobs (
    id          TEXT    NOT NULL PRIMARY KEY,
    project_id  TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    spec        JSONB    NOT NULL,
    version     INTEGER NOT NULL DEFAULT 1,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);

-- Executions (sdd/execution.md). spec is a snapshot of what ran; options are
-- redacted (secret values replaced) and secret_options holds the real secret
-- values sealed with the master key until the execution finishes.
-- Deleting a job keeps its history: job_id becomes NULL, job_name stays.
CREATE TABLE executions (
    id                TEXT    NOT NULL PRIMARY KEY,
    project_id        TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    job_id            TEXT    REFERENCES jobs (id) ON DELETE SET NULL,
    kind              TEXT    NOT NULL CHECK (kind IN ('job', 'adhoc')),
    job_name          TEXT    NOT NULL DEFAULT '',
    job_version       INTEGER NOT NULL DEFAULT 0,
    spec              JSONB    NOT NULL,
    options           JSONB    NOT NULL DEFAULT '{}',
    secret_options    TEXT    NOT NULL DEFAULT '',
    trigger           TEXT    NOT NULL,
    triggered_by      TEXT    REFERENCES users (id) ON DELETE SET NULL,
    triggered_by_name TEXT    NOT NULL DEFAULT '',
    status            TEXT    NOT NULL CHECK (status IN ('queued', 'dispatched', 'running', 'succeeded', 'failed', 'canceled', 'timed_out', 'lost')),
    worker            TEXT    NOT NULL DEFAULT '',
    cancel_requested  BOOLEAN NOT NULL DEFAULT FALSE,
    error             TEXT    NOT NULL DEFAULT '',
    retry_of          TEXT,
    queued_at         TIMESTAMPTZ NOT NULL,
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ
);
CREATE INDEX executions_project ON executions (project_id, id);
CREATE INDEX executions_job ON executions (job_id, id);
CREATE INDEX executions_status ON executions (status);

-- Target nodes of an execution, resolved at dispatch.
CREATE TABLE execution_nodes (
    execution_id TEXT    NOT NULL REFERENCES executions (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL,
    position     INTEGER NOT NULL,
    hostname     TEXT    NOT NULL,
    status       TEXT    NOT NULL,
    error        TEXT    NOT NULL DEFAULT '',
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ,
    PRIMARY KEY (execution_id, name)
);

-- One row per step per node.
CREATE TABLE step_results (
    execution_id TEXT    NOT NULL REFERENCES executions (id) ON DELETE CASCADE,
    step_index   INTEGER NOT NULL,
    step_id      TEXT    NOT NULL,
    node_name    TEXT    NOT NULL,
    status       TEXT    NOT NULL,
    exit_code    INTEGER,
    attempts     INTEGER NOT NULL DEFAULT 0,
    outputs      JSONB    NOT NULL DEFAULT '{}',
    error        TEXT    NOT NULL DEFAULT '',
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ,
    PRIMARY KEY (execution_id, step_index, node_name)
);

-- SSH host keys learned on first use (D-020), per project.
CREATE TABLE known_host_keys (
    id          TEXT    NOT NULL PRIMARY KEY,
    project_id  TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    host        TEXT    NOT NULL,
    port        INTEGER NOT NULL,
    public_key  TEXT    NOT NULL,
    fingerprint TEXT    NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, host, port)
);

-- +goose Down
DROP TABLE known_host_keys;
DROP TABLE step_results;
DROP TABLE execution_nodes;
DROP TABLE executions;
DROP TABLE jobs;
