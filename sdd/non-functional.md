# Non-Functional Requirements

## Scale targets (D-012)

| Dimension | v1 target |
|-----------|-----------|
| Nodes per installation | ≤ 10,000 |
| Nodes per execution | ≤ 1,000 |
| Concurrent executions | ~50 |
| Workers | ~1–20 |
| Projects | ~100 |
| Execution history | ≥ 1M executions (with retention) |
| Log throughput | ≥ 5 MB/s aggregate ingest on a modest server *(proposed)* |

## Performance *(proposed)*

- UI pages render in under 300 ms at p95 for typical lists.
- Live output latency from worker to browser is under 1 s at p95.
- The scheduler fires within 5 s of the scheduled time.
- Dispatch latency from queued to dispatched is under 2 s when capacity is free.

## Reliability

- Server restarts MUST NOT lose queued executions.
- Server restarts SHOULD NOT kill running executions. Workers keep running and reconnect.
- Graceful shutdown: workers finish or hand off current executions within a configurable drain timeout.

## Operability

- A single static binary for linux/amd64, linux/arm64 and darwin/arm64. No cgo.
- An official container image.
- Configuration via a YAML file, overridable by environment variables (`COMMAND_CONTROL_*`) and flags (D-030, see [configuration.md](configuration.md)).
- Zero-config start: `command-control standalone` works with no flags (SQLite and filesystem logs in `./data`, with a generated admin password printed once).

## Compatibility

- Target OS for nodes: anything with SSH and a POSIX shell. Windows targets are out of scope for v1 (Q-013).
- Ansible: a supported range is to be defined (Q-014).

## Quality

- Unit tests for core logic. Integration tests run against both SQLite and Postgres, with SSH targets in containers.
- Testing an end-to-end standalone setup in CI.
