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

## Performance (D-054)

These are v1 release gates, checked by a load test (scripted standalone and Postgres setups at the D-012 scale) before each minor release.

- UI pages render in under 300 ms at p95 for typical lists.
- Live output latency from worker to browser is under 1 s at p95.
- The scheduler fires within 5 s of the scheduled time. *(It checks every second (D-090); a fire time handled more than a minute late counts as missed.)*
- Dispatch latency from queued to dispatched is under 2 s when capacity is free.

## Reliability

- Server restarts MUST NOT lose queued executions.
- Server restarts SHOULD NOT kill running executions. Workers keep running and reconnect.
- Graceful shutdown: workers finish or hand off current executions within a configurable drain timeout.

## Operability

- A single static binary for linux/amd64, linux/arm64 and darwin/arm64. No cgo.
- Official container images (D-039): `ghcr.io/samkirsch10/command-control:<version>` (server/worker/standalone) and `ghcr.io/samkirsch10/command-control-ee:<version>` (default Ansible execution environment).
- Configuration via a YAML file, overridable by environment variables (`COMMAND_CONTROL_*`) and flags (D-030, see [configuration.md](configuration.md)).
- Zero-config start: `command-control standalone` works with no flags (SQLite and filesystem logs in `./data`, with a generated admin password printed once).

## Compatibility

- Target OS for nodes: anything with SSH and a POSIX shell. Windows targets are out of scope for v1. Windows is planned for v2 through both OpenSSH + PowerShell and a native WinRM executor (D-035). Windows hosts can already be managed in v1 through Ansible steps (`ansible_connection: winrm`/`psrp`).
- Ansible (D-036): the ansible-core versions upstream currently maintains, typically the latest three minor releases. CI runs the Ansible integration tests against the oldest and the newest in that window. The default EE image ships the newest. When upstream ends support for a version, it is dropped in the next minor release of command-control, with a release-note warning. A worker reports its host `ansible-core` version, and the UI warns when it is unsupported.

## Quality

- Unit tests for core logic. Integration tests run against both SQLite and Postgres, with SSH targets in containers.
- Testing an end-to-end standalone setup in CI.
