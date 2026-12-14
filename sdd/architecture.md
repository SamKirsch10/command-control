# Architecture

## Run modes

One binary, `command-control`, with these subcommands (D-002):

| Command | Purpose |
|---------|---------|
| `command-control server` | API, UI, scheduler, dispatcher, Git and inventory sync, gRPC worker gateway |
| `command-control worker` | Connects to a server, leases executions, runs SSH and Ansible steps |
| `command-control standalone` | Server plus one embedded worker in one process. Defaults to SQLite and the filesystem log store |
| `command-control <resource> <verb>` | CLI client against a remote server's REST API (see [interfaces.md](interfaces.md)) |
| `command-control migrate` | Run or inspect database migrations explicitly (`migrate`, `migrate status`) |
| `command-control admin` | Direct-DB administration (`user`, `secrets`, `worker token`) |
| `command-control config show` | Print effective configuration with secrets redacted |
| `command-control version` | Print version and build info |

The embedded worker in `standalone` mode SHOULD go through the same worker interface as remote workers (an in-process gRPC connection or an equivalent in-memory transport), so there is only one code path.

## Deployment shapes

```
1) Standalone (homelab, eval)              2) Distributed (production)

 ┌──────────────────────────┐                ┌──────────┐   ┌──────────┐
 │ command-control standalone│               │ server A │   │ server B │  (Postgres only)
 │  server + worker          │               └────┬─────┘   └────┬─────┘
 │  SQLite + local log files │                    └──── Postgres ┘   S3 logs
 └────────────┬─────────────┘                         ▲ gRPC/mTLS (outbound from workers)
              │ SSH                      ┌────────────┼────────────┐
         target nodes                 worker(dc1)  worker(dc2)  worker(dmz)
                                         │ SSH        │ SSH        │ SSH
                                       nodes        nodes        nodes
```

- SQLite implies exactly one server process. Remote workers are still allowed.
- Multiple server replicas require Postgres plus a shared log store (`db`, `s3` or `gcs`, D-102).

## Server components

| Component | Responsibility |
|-----------|----------------|
| **HTTP API** | REST `/api/v1`, auth middleware, OpenAPI document |
| **Web UI** | Server-rendered pages (html/template plus htmx), SSE endpoints for live output |
| **Scheduler** | Evaluates cron schedules every second and enqueues executions. Every server runs it; each fire time is claimed with a conditional update, so it runs once (D-090) |
| **Dispatcher / queue** | Holds queued executions and matches them to capable, available workers (labels, runtime, capacity) |
| **Worker gateway** | gRPC service: worker registration, heartbeats, leases, log and result streams |
| **Git syncer** | Clones and pulls repositories, parses resource YAML, reconciles it into the DB |
| **Inventory syncer** | Queues `ansible-inventory --list` system executions on workers after repo syncs and maps the resulting JSON into nodes (D-024) |
| **Webhook receiver** | Authenticates inbound webhooks (HMAC or token, D-091), rate-limits them per webhook (D-093), applies filters and maps payloads to job options |
| **Chain hooks** | When a job execution finishes, evaluate its declared outputs and start the jobs its chain rules name (D-092) |
| **Secret service** | Encrypts and decrypts credentials and resolves external secret references |
| **Log service** | Writes execution output to the `LogStore`, keeps a live ring buffer, fans out to SSE subscribers |
| **Audit** | Records security-relevant and mutating actions |

## Worker components

| Component | Responsibility |
|-----------|----------------|
| **Gateway client** | Maintains the gRPC stream, heartbeats, reconnects with backoff |
| **Runner** | Executes one leased execution: resolves the plan, runs steps, enforces timeouts and cancellation |
| **SSH executor** | Runs node-scoped command and script steps on target nodes |
| **Ansible runner** | Runs `ansible-playbook` (and `ansible-inventory` for inventory sync) on the host, or in a container through the `podman`/`docker` CLI (D-023) |
| **Workspace manager** | Per-execution temp dir with repo checkout, rendered inventory and credential files; always cleaned up |

## Execution data flow (happy path)

1. A trigger (manual, cron, webhook or chain) creates an **Execution** in state `queued`, with resolved options and a snapshot of the job definition.
2. The dispatcher selects a worker whose labels and capabilities match, and offers a **lease**.
3. The worker accepts the lease, receives the execution plan, the target node list, and the decrypted credentials it needs (in memory, over mTLS).
4. The worker runs the steps and streams log chunks and per-node and per-step results back.
5. The server persists logs through the `LogStore`, updates state, and pushes output to SSE subscribers.
6. On completion the server records the final status and evaluates chain triggers.

## Package layout (D-055)

Current repository layout:

```
api/openapi.yaml          REST API contract, source of truth (D-031)
api/embed.go              Embedded OpenAPI YAML
api/proto/                Worker protocol .proto files
cmd/command-control/      main, cobra commands
ee/                       Default Ansible execution environment Dockerfile & entrypoint
site/                     Hugo + Hextra documentation site (D-105)
tools/screenshots/        Chromedp demo-data screenshot generator (D-106)
tools/tests3/             Throwaway SeaweedFS runner for S3 logstore tests
tools/vendorassets/       Downloads and verifies vendored browser assets (D-070)
internal/buildinfo/       version/commit stamped via ldflags, VCS fallback
internal/config/          YAML < env < flags loading (D-030)
internal/obs/             slog setup, Prometheus registry, /healthz + /readyz, HTTP serve helper
internal/server/          wiring for server mode
internal/worker/          wiring for worker mode, runner, and Ansible runner
internal/api/             REST handlers implementing generated strict-server interfaces
internal/api/gen/         oapi-codegen output (server + types)
pkg/client/               oapi-codegen Go client (used by CLI)
internal/service/         business logic (including audit and trigger/schedule firing) shared by API and UI handlers
internal/ui/              templates, htmx handlers, static assets (embed)
internal/cron/            5-field cron and macro parser
internal/names/           readable case-insensitive resource name validation (D-104)
internal/resources/       D-045 YAML envelope parser/marshaler (Git sync, apply, export)
internal/triggers/        schedule, webhook auth/filter/mapping, and chain rule evaluation
internal/gitsync/         bare Git mirrors and pinned commit snapshot tarballs (D-087)
internal/secrets/         envelope encryption and master key rotation
internal/logstore/        filesystem, db, s3, gcs stores, Postgres LISTEN/NOTIFY relay, live output hub (D-102)
internal/store/           Store/Queries interfaces, domain types, goose Migrator (D-019)
internal/store/sqlite/    SQLite impl: migrations/, queries/, gen/ (sqlc)
internal/store/postgres/  Postgres impl: migrations/, queries/, gen/ (sqlc)
internal/store/opener/    picks the backend from the DSN (kept separate to avoid an import cycle)
internal/store/storetest/ conformance suite run against both backends
internal/subst/           ${...} substitution with context-aware shell quoting (D-017, D-071)
internal/jobs/            job spec, YAML envelope, defaults, validation
internal/engine/          server side of execution: claims, plans, reporter, cancel, recovery
internal/workerapi/       server <-> worker contract (in-process for the embedded worker)
internal/workergw/        worker gateway: gRPC server, enrollment, sessions, reports
internal/workerproto/     worker protocol (generated workerv1 + conversions)
internal/pki/             worker CA, certificates, join tokens
internal/executor/        Executor/Conn interface; ssh/ implementation and ssh/sshtest test server
internal/inventory/       effective node settings; filter/ node filter language
internal/auth/            local, tokens, OIDC, RBAC
```
