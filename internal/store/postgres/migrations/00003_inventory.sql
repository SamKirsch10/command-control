-- +goose Up
-- Credentials (D-008, D-049). Non-secret fields (username, become_method,
-- registry host, ...) are plain JSON; secret fields are one sealed JSON blob
-- (internal/secrets). secret_keys lists which secret fields are set.
CREATE TABLE credentials (
    id          TEXT NOT NULL PRIMARY KEY,
    project_id  TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    type        TEXT NOT NULL CHECK (type IN ('ssh-key', 'ssh-password', 'ansible-vault', 'git', 'registry', 'generic')),
    description TEXT NOT NULL DEFAULT '',
    fields      JSONB NOT NULL DEFAULT '{}',
    secret_keys JSONB NOT NULL DEFAULT '[]',
    secret_data TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);

-- Inventories (sdd/inventory.md). Only kind 'static' exists so far.
-- Credential references are DEFERRABLE INITIALLY DEFERRED: deleting a
-- referenced credential still fails, but the check runs at commit, after a
-- project delete has cascaded through nodes and inventories. (Checked at
-- statement end, Postgres can see the credential delete before the nodes'.)
CREATE TABLE inventories (
    id                    TEXT    NOT NULL PRIMARY KEY,
    project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name                  TEXT    NOT NULL,
    kind                  TEXT    NOT NULL DEFAULT 'static' CHECK (kind IN ('static')),
    description           TEXT    NOT NULL DEFAULT '',
    host_key_policy       TEXT    NOT NULL DEFAULT 'tofu' CHECK (host_key_policy IN ('tofu', 'strict', 'insecure')),
    default_username      TEXT    NOT NULL DEFAULT '',
    default_port          INTEGER NOT NULL DEFAULT 22,
    default_credential_id TEXT    REFERENCES credentials (id) DEFERRABLE INITIALLY DEFERRED,
    created_at            TIMESTAMPTZ NOT NULL,
    updated_at            TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, name)
);

-- Nodes. NULL port / empty username fall back to the inventory defaults.
CREATE TABLE nodes (
    id            TEXT    NOT NULL PRIMARY KEY,
    inventory_id  TEXT    NOT NULL REFERENCES inventories (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL,
    hostname      TEXT    NOT NULL,
    port          INTEGER,
    username      TEXT    NOT NULL DEFAULT '',
    tags          JSONB   NOT NULL DEFAULT '[]',
    attributes    JSONB   NOT NULL DEFAULT '{}',
    credential_id TEXT    REFERENCES credentials (id) DEFERRABLE INITIALLY DEFERRED,
    host_key      TEXT    NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    UNIQUE (inventory_id, name)
);
CREATE INDEX nodes_credential_id ON nodes (credential_id);
CREATE INDEX inventories_default_credential_id ON inventories (default_credential_id);

-- +goose Down
DROP TABLE nodes;
DROP TABLE inventories;
DROP TABLE credentials;
