-- +goose Up
-- The IANA time zone the UI shows each user's times in (D-116).
ALTER TABLE users ADD COLUMN timezone TEXT NOT NULL DEFAULT 'UTC';

-- +goose Down
ALTER TABLE users DROP COLUMN timezone;
