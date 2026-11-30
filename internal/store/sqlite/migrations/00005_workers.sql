-- +goose Up
-- Remote workers (sdd/execution.md#worker-enrollment-d-040). labels,
-- capabilities and capacity are what the worker last registered with;
-- pinned_labels come from its join token and override its own.
CREATE TABLE workers (
    id              TEXT    NOT NULL PRIMARY KEY,
    name            TEXT    NOT NULL UNIQUE,
    labels          TEXT    NOT NULL DEFAULT '{}',
    pinned_labels   TEXT    NOT NULL DEFAULT '{}',
    capabilities    TEXT    NOT NULL DEFAULT '[]',
    capacity        INTEGER NOT NULL DEFAULT 0,
    version         TEXT    NOT NULL DEFAULT '',
    cert_serial     TEXT    NOT NULL DEFAULT '',
    cert_expires_at TEXT,
    join_token_id   TEXT,
    created_at      TEXT NOT NULL,
    last_seen_at    TEXT,
    revoked_at      TEXT
);

-- Join tokens for enrolling workers. Only the secret's hash is stored.
-- max_uses 0 means unlimited (for autoscaling groups).
CREATE TABLE worker_join_tokens (
    id              TEXT    NOT NULL PRIMARY KEY,
    description     TEXT    NOT NULL DEFAULT '',
    secret_hash     TEXT    NOT NULL,
    labels          TEXT    NOT NULL DEFAULT '{}',
    max_uses        INTEGER NOT NULL DEFAULT 1,
    uses            INTEGER NOT NULL DEFAULT 0,
    expires_at      TEXT NOT NULL,
    created_by      TEXT    REFERENCES users (id) ON DELETE SET NULL,
    created_by_name TEXT    NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    revoked_at      TEXT
);

-- dispatched_at times out leases a worker never confirmed (EXE-2);
-- avoid_worker makes a lost execution's retry prefer another worker (RTY-3).
ALTER TABLE executions ADD COLUMN dispatched_at TEXT;
ALTER TABLE executions ADD COLUMN avoid_worker TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE executions DROP COLUMN avoid_worker;
ALTER TABLE executions DROP COLUMN dispatched_at;
DROP TABLE worker_join_tokens;
DROP TABLE workers;
