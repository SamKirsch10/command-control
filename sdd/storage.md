# Storage

## Relational database (D-003)

- STO-1: Both SQLite and Postgres MUST be supported, chosen by a DSN in configuration.
- STO-2: Standalone defaults to SQLite in `<data-dir>/command-control.db`, using WAL mode.
- STO-3: Multi-server (HA) deployments require Postgres.
- STO-4: Schema migrations are embedded in the binary and run on startup (with an opt-out), or via `command-control migrate`.
- STO-5: Dialect differences (locking, upserts, JSON columns, time types) are isolated behind the store layer, and the same test suite runs against both databases in CI.
- STO-6: Cluster coordination uses conditional updates rather than leaders: the dispatcher claims an execution with `WHERE status = 'queued'` (D-072), and the scheduler claims a fire time with `WHERE next_fire_at = <fire time>` (D-090). Serializing claims across server replicas, so concurrency limits hold there too, comes with HA in milestone 10. With SQLite there is a single server.

### Data access: sqlc + goose (D-019)

- STO-16: ID comparisons (cursors) must not rely on punctuation sentinels: Postgres' default collations sort `~` before letters. ULIDs (uppercase Crockford base32) sort the same way in every collation.

- STO-7: Queries are hand-written SQL, compiled to type-safe Go by **sqlc**, with one query set per dialect:
  ```
  internal/store/
    store.go              # Store interface (domain types in, domain types out)
    sqlite/
      migrations/*.sql    # goose migrations
      queries/*.sql       # sqlc input
      gen/                # sqlc output (committed)
      store.go            # implements Store
    postgres/
      migrations/*.sql
      queries/*.sql
      gen/
      store.go
    storetest/            # shared conformance suite, run against both
  ```
- STO-8: The rest of the code depends only on the `Store` interface and domain types, never on sqlc-generated types.
- STO-9: Migrations use **goose**, embedded through `go:embed`, with one migration directory per dialect. Migration numbers are kept in lockstep across dialects (the same version means the same logical schema) *(proposed)*, and CI checks this.
- STO-10: Transactions are exposed as `Store.WithTx(ctx, func(Queries) error)`. `Queries` is the data-access subset of `Store`, so schema and connection methods (`Migrate`, `Close`) can't be called inside a transaction.
- STO-13: SQLite opens with WAL, `busy_timeout=5000`, `foreign_keys=ON`, `synchronous=NORMAL`, and `BEGIN IMMEDIATE` transactions, so concurrent writers wait instead of failing with `SQLITE_BUSY`. The database file is created with mode `0600`. SQLite timestamps are fixed-width UTC text (`YYYY-MM-DDTHH:MM:SS.ffffffZ`), and both backends store microsecond precision.
- STO-14: With Postgres, goose takes an advisory lock while migrating, so concurrently starting replicas apply migrations one at a time. Waiters retry every second for up to 5 minutes.
- STO-15: With `database.auto_migrate: false`, a server refuses to start while migrations are pending. `/readyz` reports `migrations` as a check.
- STO-11: SQLite driver: `modernc.org/sqlite` (pure Go, no cgo). Postgres driver: `pgx/v5`.
- STO-12: JSON-ish fields (node attributes, job spec, outputs) are stored as `TEXT` with JSON in SQLite and `JSONB` in Postgres. The application never relies on database-side JSON querying for core features, so that behavior is the same on both.

## Log storage (D-014)

```go
type LogStore interface {
    Append(ctx context.Context, execID string, chunks []LogChunk) error
    Read(ctx context.Context, execID string, from Cursor, limit int) ([]LogChunk, Cursor, error)
    Finalize(ctx context.Context, execID string) error   // e.g. compress / upload
    Delete(ctx context.Context, execID string) error
}
```

| Backend | Use |
|---------|-----|
| `db` | Simple installs. Chunks are stored in a table |
| `filesystem` | Standalone default. One append-only file per execution, compressed when finalized |
| `s3` | HA and multi-server. Chunks are buffered and uploaded as objects at finalize, with an S3-compatible API (MinIO etc.) |
| `gcs` | Like `s3`, on Google Cloud Storage |

*(Implemented in milestone 10, D-102: `db`, `s3` and `gcs` share one implementation that keeps running output in the database and, with a bucket, uploads it when the execution finishes.)*

- STO-L0 *(implemented, D-073)*: the filesystem store writes `<data_dir>/logs/<execution>.jsonl`, gzips it to `.jsonl.gz` when the execution finishes, and ignores chunks at or below the last stored `seq`.
- STO-L1: While an execution is running, the server fans output out to SSE subscribers through an in-memory hub. Viewers subscribe first, then read persisted output, de-duplicating by `seq`. A viewer that falls more than 256 events behind is dropped and resyncs from the store, so a slow viewer never slows an execution.
- STO-L2: In multi-server setups, live tailing must work no matter which server the worker is streaming to. This uses **Postgres LISTEN/NOTIFY** (D-034). *(Implemented in milestone 10 as described in D-102: one channel, `command_control_events`, carries output, status, wake and cancel hints.)*
  - The server receiving a worker's log stream persists each chunk batch to the `LogStore`, then runs `NOTIFY exec_logs, '<exec-id>:<last-seq>'` (one shared channel with the execution ID in the payload, to avoid unbounded channel names *(proposed)*).
  - Every server `LISTEN`s once. When a notification arrives for an execution it has SSE subscribers for, it reads chunks after the subscriber's cursor from the `LogStore` and pushes them out.
  - Notifications are hints, not data. A missed notification only delays output, because a fallback poll every 2 s *(proposed)* catches up.
  - Status changes (started, finished, step results) use the same mechanism on an `exec_events` channel, which keeps UI status badges live too.
  - For live tailing in HA, the `LogStore` must make appended chunks readable before finalization. The S3 backend therefore keeps unfinalized chunks in the DB (or a staging prefix) until `Finalize` uploads the compacted object *(proposed)*.
  - With SQLite (single server) this reduces to in-process fan-out.
- STO-L3: The chunk format carries `{seq, ts, step, node, stream, data}` so the UI can filter by node and step.
- STO-L4: Retention policy: delete execution logs and records older than N days or beyond N executions per job (configurable). *(Implemented in milestone 10, D-101: both limits on the Settings page, off by default, applied hourly.)*
- STO-L5: Output can be downloaded as plain text, with or without timestamps (UI-6 in [interfaces.md](interfaces.md#web-ui-d-006)).
