# Storage

## Relational database (D-003)

- STO-1: Both SQLite and Postgres MUST be supported, chosen by a DSN in configuration.
- STO-2: Standalone defaults to SQLite in `<data-dir>/command-control.db`, using WAL mode.
- STO-3: Multi-server (HA) deployments require Postgres.
- STO-4: Schema migrations are embedded in the binary and run on startup (with an opt-out), or via `command-control migrate`.
- STO-5: Dialect differences (locking, upserts, JSON columns, time types) are isolated behind the store layer, and the same test suite runs against both databases in CI.
- STO-6: Cluster coordination (scheduler leader, dispatcher) uses Postgres advisory locks or lease rows. With SQLite it is a no-op, because there is a single server.

The libraries are open (Q-002): `sqlc` vs `ent` vs `bun` vs hand-written `database/sql`. Migrations could use `goose` or `golang-migrate`. A pure-Go SQLite driver (`modernc.org/sqlite`) is preferred, so that no cgo is needed.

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
