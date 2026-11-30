-- +goose Up
-- Groups (SEC-G1): local ones managed by admins, and OIDC ones created from
-- a login's group claim, whose membership follows that claim.
CREATE TABLE user_groups (
    id          TEXT    NOT NULL PRIMARY KEY,
    name        TEXT    NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    source      TEXT    NOT NULL CHECK (source IN ('local', 'oidc')),
    is_admin    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL,
    UNIQUE (source, name)
);

CREATE TABLE user_group_members (
    group_id   TEXT NOT NULL REFERENCES user_groups (id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (group_id, user_id)
);
CREATE INDEX user_group_members_user ON user_group_members (user_id);

-- A group's role in a project; members get the highest of their own role
-- and their groups' roles.
CREATE TABLE group_role_bindings (
    id         TEXT NOT NULL PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    group_id   TEXT NOT NULL REFERENCES user_groups (id) ON DELETE CASCADE,
    role       TEXT NOT NULL CHECK (role IN ('project-admin', 'editor', 'operator', 'viewer')),
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, group_id)
);
CREATE INDEX group_role_bindings_group ON group_role_bindings (group_id);

-- Users signed in through OIDC are found by issuer and subject.
ALTER TABLE users ADD COLUMN oidc_issuer TEXT;
ALTER TABLE users ADD COLUMN oidc_subject TEXT;
CREATE UNIQUE INDEX users_oidc ON users (oidc_issuer, oidc_subject);

-- +goose Down
DROP INDEX users_oidc;
ALTER TABLE users DROP COLUMN oidc_subject;
ALTER TABLE users DROP COLUMN oidc_issuer;
DROP TABLE group_role_bindings;
DROP TABLE user_group_members;
DROP TABLE user_groups;
