# Storage

## Relational database (D-003)

- STO-1: Both SQLite and Postgres MUST be supported, chosen by a DSN in configuration.
- STO-2: Standalone defaults to SQLite in `<data-dir>/command-control.db`, using WAL mode.
- STO-3: Multi-server (HA) deployments require Postgres.
- STO-4: Schema migrations are embedded in the binary and run on startup (with an opt-out), or via `command-control migrate`.
- STO-5: Dialect differences (locking, upserts, JSON columns, time types) are isolated behind the store layer, and the same test suite runs against both databases in CI.
- STO-6: Cluster coordination (scheduler leader, dispatcher) uses Postgres advisory locks or lease rows. With SQLite it is a no-op, because there is a single server.

### Data access: sqlc + goose (D-019)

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
- STO-10: Transactions are exposed as `Store.WithTx(ctx, func(Store) error)`.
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

- STO-L1: While an execution is running, the server keeps a ring buffer of recent output in memory and fans it out to SSE subscribers. Late joiners read the persisted output first, then switch to live.
- STO-L2: In multi-server setups, live tailing must work no matter which server the worker is streaming to. The mechanism is open (Q-011): route workers and viewers to an owner server, use Postgres LISTEN/NOTIFY, or poll.
- STO-L3: The chunk format carries `{seq, ts, step, node, stream, data}` so the UI can filter by node and step.
- STO-L4: Retention policy: delete execution logs and records older than N days or beyond N executions per job (configurable).
- STO-L5: Output can be downloaded as plain text.
