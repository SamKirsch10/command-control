-- +goose Up
-- The UI's color scheme for each user: follow the system, or always light or
-- dark (D-107).
ALTER TABLE users ADD COLUMN theme TEXT NOT NULL DEFAULT 'system';

-- +goose Down
ALTER TABLE users DROP COLUMN theme;
