-- +goose Up
-- Remote workers (sdd/execution.md#worker-enrollment-d-040). labels,
-- capabilities and capacity are what the worker last registered with;
-- pinned_labels come from its join token and override its own.
CREATE TABLE workers (
    id              TEXT    NOT NULL PRIMARY KEY,
    name            TEXT    NOT NULL UNIQUE,
    labels          JSONB    NOT NULL DEFAULT '{}',
    pinned_labels   JSONB    NOT NULL DEFAULT '{}',
    capabilities    JSONB    NOT NULL DEFAULT '[]',
    capacity        INTEGER NOT NULL DEFAULT 0,
    version         TEXT    NOT NULL DEFAULT '',
    cert_serial     TEXT    NOT NULL DEFAULT '',
    cert_expires_at TIMESTAMPTZ,
    join_token_id   TEXT,
    created_at      TIMESTAMPTZ NOT NULL,
    last_seen_at    TIMESTAMPTZ,
    revoked_at      TIMESTAMPTZ
);

-- Join tokens for enrolling workers. Only the secret's hash is stored.
-- max_uses 0 means unlimited (for autoscaling groups).
CREATE TABLE worker_join_tokens (
    id              TEXT    NOT NULL PRIMARY KEY,
    description     TEXT    NOT NULL DEFAULT '',
    secret_hash     TEXT    NOT NULL,
    labels          JSONB    NOT NULL DEFAULT '{}',
    max_uses        INTEGER NOT NULL DEFAULT 1,
    uses            INTEGER NOT NULL DEFAULT 0,
    expires_at      TIMESTAMPTZ NOT NULL,
    created_by      TEXT    REFERENCES users (id) ON DELETE SET NULL,
    created_by_name TEXT    NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL,
    revoked_at      TIMESTAMPTZ
);

-- dispatched_at times out leases a worker never confirmed (EXE-2);
-- avoid_worker makes a lost execution's retry prefer another worker (RTY-3).
ALTER TABLE executions ADD COLUMN dispatched_at TIMESTAMPTZ;
ALTER TABLE executions ADD COLUMN avoid_worker TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE executions DROP COLUMN avoid_worker;
ALTER TABLE executions DROP COLUMN dispatched_at;
DROP TABLE worker_join_tokens;
DROP TABLE workers;
