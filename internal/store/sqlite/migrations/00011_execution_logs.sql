-- +goose Up
-- Execution output for the db, s3 and gcs log stores (D-014, D-102). Every
-- server can read it, which multi-server live output needs. The object
-- stores keep chunks here until the execution finishes, then upload one
-- object and delete the rows. data is bytes: output may contain NUL.
CREATE TABLE execution_log_chunks (
    execution_id TEXT    NOT NULL,
    seq          INTEGER  NOT NULL,
    ts           TEXT NOT NULL,
    step         INTEGER NOT NULL,
    node         TEXT    NOT NULL DEFAULT '',
    stream       TEXT    NOT NULL,
    data         BLOB    NOT NULL,
    PRIMARY KEY (execution_id, seq)
);

CREATE TABLE execution_log_state (
    execution_id TEXT    NOT NULL PRIMARY KEY,
    finalized    BOOLEAN NOT NULL DEFAULT FALSE,
    -- object_key names the uploaded object; "" while the rows are the output.
    object_key   TEXT    NOT NULL DEFAULT '',
    last_seq     INTEGER  NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE execution_log_state;
DROP TABLE execution_log_chunks;
