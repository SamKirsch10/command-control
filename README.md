# command-control

An open-source automation and job runner: run ad-hoc and scheduled commands, scripts and
Ansible playbooks across your servers over SSH, and follow their output live in a web UI.

> **Status:** early development. Milestone 1 (skeleton) is done: run modes, configuration,
> SQLite/Postgres storage with migrations, logging, health and metrics endpoints. Jobs, auth
> and the UI come in later milestones. See [`sdd/roadmap.md`](sdd/roadmap.md).

The full spec lives in [`sdd/`](sdd/main.md).

## Quick start

```sh
make build
./bin/command-control standalone --log-format text
curl localhost:8080/readyz
```

With no configuration, `standalone` stores everything under `./data` (SQLite).

## Run modes

| Command | Purpose |
|---------|---------|
| `command-control server` | API/UI server (SQLite or Postgres) |
| `command-control worker` | Worker that executes jobs leased from a server |
| `command-control standalone` | Server plus embedded worker in one process |
| `command-control migrate [status]` | Apply or inspect database migrations |
| `command-control config show [worker]` | Print effective config and where each value came from |
| `command-control version` | Print build information |

## Configuration

Built-in defaults < YAML file < `COMMAND_CONTROL_*` env vars < flags. Every setting has all
three forms: `database.dsn` ⇔ `COMMAND_CONTROL_DATABASE_DSN` ⇔ `--database-dsn`. Secret
settings also accept `<NAME>_FILE`. See [`sdd/configuration.md`](sdd/configuration.md).

## Development

```sh
make test            # unit tests; Postgres tests skip without a DSN
make test-postgres   # Postgres store tests, DSN from env or .env.test (see .env.example)
make generate        # regenerate sqlc code after editing SQL in internal/store/*/queries
make all             # fmt-check, vet, test, build
```

Requires Go 1.27+. No cgo: SQLite uses `modernc.org/sqlite`, and sqlc runs as a pinned `go tool`.

## License

MIT
