-- +goose Up
-- Local users (SEC-A1). An empty password_hash disables password login.
-- session_epoch is embedded in session cookies; bumping it revokes all of the
-- user's sessions (password change, "log out everywhere", disable).
CREATE TABLE users (
    id            TEXT    NOT NULL PRIMARY KEY,
    username      TEXT    NOT NULL UNIQUE,
    display_name  TEXT    NOT NULL DEFAULT '',
    password_hash TEXT    NOT NULL DEFAULT '',
    is_admin      BOOLEAN NOT NULL DEFAULT FALSE,
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    session_epoch BIGINT  NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL,
    last_login_at TIMESTAMPTZ
);

-- API tokens (SEC-A2). Only a SHA-256 of the secret part is stored.
CREATE TABLE api_tokens (
    id           TEXT NOT NULL PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    secret_hash  TEXT NOT NULL,
    expires_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL,
    UNIQUE (user_id, name)
);

CREATE TABLE projects (
    id          TEXT NOT NULL PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL
);

-- Project-scoped roles (D-041). The global admin role is users.is_admin.
CREATE TABLE role_bindings (
    id         TEXT NOT NULL PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('project-admin', 'editor', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, user_id)
);
CREATE INDEX role_bindings_user_id ON role_bindings (user_id);

-- +goose Down
DROP TABLE role_bindings;
DROP TABLE projects;
DROP TABLE api_tokens;
DROP TABLE users;
