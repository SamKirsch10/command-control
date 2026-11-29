-- +goose Up
-- Runtime settings edited in the Admin UI (CFG-6).
-- Timestamps are stored as fixed-width UTC text (YYYY-MM-DDTHH:MM:SS.ffffffZ)
-- so they sort lexically and round-trip at microsecond precision.
CREATE TABLE settings (
    key        TEXT NOT NULL PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE settings;
