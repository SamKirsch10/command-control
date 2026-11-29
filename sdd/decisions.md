# Decision Log

Each entry records a decision, the alternatives considered, and the reason. New decisions are appended; superseded ones are marked, never deleted.

| ID | Topic | Decision | Status |
|----|-------|----------|--------|
| D-001 | Execution model | Agentless SSH | Decided |
| D-002 | Topology | One binary, multiple run modes | Decided |
| D-003 | Database | SQLite and Postgres | Decided |
| D-004 | Job definition source | Database (UI/API) plus Git sync | Decided |
| D-005 | Ansible runtime | Host install or container, configurable per job | Decided |
| D-006 | Web UI | Go templates, htmx and SSE | Decided |
| D-007 | AuthN/AuthZ | Local users, OIDC and project-scoped RBAC | Decided |
| D-008 | Secrets | Built-in encrypted store plus external provider interface | Decided |
| D-009 | Workflows | Sequential steps in v1, DAG workflows later | Decided |
| D-010 | v1 triggers | Manual, cron, webhooks, job chaining | Decided |
| D-011 | v1 inventory | Static (UI/YAML) and Ansible inventory files | Decided |
| D-012 | Scale target | Small to mid-sized teams | Decided |
| D-013 | Worker communication | gRPC from worker to server, with mTLS | Decided |
| D-014 | Log storage | Pluggable: DB, filesystem or S3 | Decided |
| D-015 | v1 interfaces | REST API with OpenAPI, CLI, Prometheus metrics | Decided |
| D-016 | Naming and license | Binary `command-control`, MIT license | Decided |
| D-017 | Templating syntax | Rundeck-style `${namespace.key}` substitution | Decided |
| D-018 | Editing Git-sourced resources | Read-only in UI/API | Decided |
| D-019 | DB access | sqlc + goose, one query set per dialect | Decided |
| D-020 | SSH host keys | TOFU by default, per-inventory `strict` / `insecure` | Decided |
| D-021 | Ad-hoc commands | In v1 | Decided |
| D-022 | Step outputs | `::set-output` marker lines | Decided |
| D-023 | Container runtime | Shell out to `podman`/`docker` CLI | Decided |
| D-024 | Ansible inventory parsing | `ansible-inventory --list` on a worker | Decided |

---

## D-001: Agentless SSH execution
- **Decision:** Workers connect to target nodes over SSH. Nothing is installed on targets.
- **Alternatives:** a Go agent on each node (pull model); a pluggable executor offering both.
- **Rationale:** This matches how Ansible already works and keeps onboarding at zero effort. Firewall and NAT cases are handled by placing workers in the network zones that need them (see D-013).
- **Note:** The executor should still sit behind a Go interface, so an agent or WinRM executor can be added later without redesign.

## D-002: One binary, multiple run modes
- **Decision:** A single `command-control` binary with the subcommands `server`, `worker` and `standalone` (server plus embedded worker), plus CLI client subcommands.
- **Alternatives:** single process only; separate services (AWX style).
- **Rationale:** Trivial to start with (`command-control standalone`) and able to grow into a distributed setup.

## D-003: SQLite and Postgres
- **Decision:** Support both. SQLite is for standalone and development; Postgres is for production and multi-server HA.
- **Alternatives:** Postgres only; SQLite only.
- **Consequences:** The data access layer must stay within a portable SQL subset, or isolate dialect-specific code. HA features (multiple server replicas, leader election) are Postgres-only.

## D-004: Jobs defined in the DB and synced from Git
- **Decision:** Jobs can be created through the UI and API, or declared as YAML in a Git repository that the server syncs.
- **Alternatives:** DB only (Rundeck); Git only.
- **Consequences:** Every resource carries a `source` (`local` or `git:<repo>`). Git-sourced resources are read-only (D-018).

## D-005: Ansible runtime is configurable
- **Decision:** Each Ansible step chooses `runtime: host` (uses `ansible-playbook` on the worker's PATH) or `runtime: container` (runs inside an OCI "execution environment" image).
- **Alternatives:** container only (AWX); host only.
- **Consequences:** Workers advertise which runtimes they support, and the dispatcher only sends a job to a worker that can run it.

## D-006: Server-rendered UI with htmx
- **Decision:** The UI uses Go `html/template` plus htmx, with Server-Sent Events for live logs. Static assets are embedded with `go:embed`.
- **Alternatives:** an embedded React/TS SPA; an embedded Svelte/Vue SPA.
- **Rationale:** No JS build toolchain, a single binary, and fast pages. A richer editor (for example a DAG editor in v2) can be added as an isolated island if needed.

## D-007: Local users, OIDC and project RBAC
- **Decision:** Local username/password accounts, API tokens, OIDC SSO, and roles scoped per project.
- **Alternatives:** local only; full AWX-style per-object RBAC.

## D-008: Built-in secrets plus an external provider interface
- **Decision:** Credentials are encrypted at rest in the DB (AES-256-GCM, envelope encryption under a master key), behind a `SecretProvider` interface so HashiCorp Vault or cloud secret managers can be added.
- **Alternatives:** built-in only; external only.

## D-009: Sequential steps now, DAG later
- **Decision:** In v1 a job is an ordered list of steps with per-step error handling. In v2, workflows become a DAG of jobs with success and failure edges.

## D-010: v1 triggers
- **Decision:** Manual runs (UI/API/CLI), cron schedules, inbound webhooks, and job chaining (on success, on failure, or always).

## D-011: v1 inventory sources
- **Decision:** Static nodes (UI/API or YAML in Git), and Ansible inventory files (INI/YAML) from a Git repo.
- **Deferred:** dynamic inventory scripts and plugins, and native cloud provider discovery.

## D-012: Scale target
- **Decision:** Up to about 10k nodes, tens of concurrent executions, and a handful of workers. Self-hosting should be easy. See [non-functional.md](non-functional.md).

## D-013: gRPC worker protocol
- **Decision:** Workers open an outbound gRPC connection to the server, secured with mTLS. They lease executions, receive credentials for each execution, and stream logs and results back. Workers never connect to the database.
- **Alternatives:** workers polling a shared DB; a message broker (NATS/Redis).
- **Rationale:** Workers can live in isolated network zones (DMZ, other VPCs) with only outbound access. It works with SQLite and adds no infrastructure dependency.

## D-014: Pluggable log storage
- **Decision:** A `LogStore` interface with database, filesystem and S3-compatible backends. Recent output for running executions is buffered in server memory for live tailing.

## D-015: v1 external interfaces
- **Decision:** A versioned REST API (`/api/v1`) with an OpenAPI spec, a CLI client built into the same binary, and Prometheus `/metrics`.
- **Deferred:** notifications (Slack, email, generic webhooks) move to v1.x or v2.

## D-016: Naming and license
- **Decision:** The binary is named `command-control`. The license is MIT.
- **Alternatives:** `cc` (rejected because it clashes with the C compiler), `cmdctl`; Apache-2.0, AGPL-3.0.
- **Rationale:** MIT is permissive and simple. Apache-2.0 would add an explicit patent grant, and AGPL-3.0 would require hosted forks to publish their changes. Neither was judged necessary.

## D-017: `${...}` templating (resolves Q-001)
- **Decision:** Rundeck-style substitution: `${option.x}`, `${node.hostname}`, `${execution.id}`, `${steps.<id>.outputs.<key>}`, and so on. No logic. Only known namespaces are substituted, so shell `${HOME}` passes through. `$${...}` escapes.
- **Alternatives:** Go templates (`{{ }}` collides with Jinja/Ansible); Go templates with custom delimiters; environment variables only.
- **Rationale:** Familiar to Rundeck users, can't collide with Ansible, and simple to implement and reason about. Options are also exported as env vars for safer use in scripts.
- **See:** [jobs.md](jobs.md#templating-d-017).

## D-018: Git-sourced resources are read-only (resolves Q-003)
- **Decision:** Resources with `source: git:*` cannot be modified through the UI or API (`409 Conflict`). The UI links to the file in the repo and offers "sync now". A resource can be explicitly *detached* into a local resource.
- **Alternatives:** a local override until the next sync; committing back to the repo.
- **Rationale:** Git stays the single source of truth, there is no drift to reconcile, and no push credentials are needed.

## D-019: sqlc + goose (resolves Q-002)
- **Decision:** Hand-written SQL compiled by sqlc, with separate `sqlite/` and `postgres/` query and migration sets behind one `Store` interface. Goose handles migrations, embedded in the binary. Drivers are `modernc.org/sqlite` and `pgx/v5`.
- **Alternatives:** ent, bun, plain `database/sql`.
- **Consequences:** Queries are written twice (once per dialect). A shared conformance test suite (`storetest`) keeps the implementations equivalent.
- **See:** [storage.md](storage.md#data-access-sqlc--goose-d-019).

## D-020: TOFU host keys with per-inventory policy (resolves Q-005)
- **Decision:** The default is `tofu`. The first-seen key is stored in the DB, and later mismatches fail the node. Each inventory can choose `strict` (keys must be pre-loaded) or `insecure` (no check, with a warning). Accepting a changed key requires `project-admin` and is audited.
- **Alternatives:** strict only; disabled by default.

## D-021: Ad-hoc commands in v1 (resolves Q-004)
- **Decision:** Ad-hoc commands are in v1. They are implemented as an ephemeral single-step job execution (`kind: adhoc`) that reuses the full execution path. They are gated by a separate `adhoc:run` permission.

## D-022: Step outputs through marker lines (resolves Q-009)
- **Decision:** A step publishes outputs by printing `::set-output key=value` (or a heredoc form for multi-line values). Outputs are referenced as `${steps.<id>.outputs.<key>}` in later steps, and as `${parent.steps...}` in chained jobs. Ansible `set_stats` maps to step outputs.
- **Alternatives:** regex capture (Rundeck log filters); deferring the feature.
- **See:** [jobs.md](jobs.md#step-outputs-d-022).

## D-023: Container CLI shell-out (resolves Q-006)
- **Decision:** Workers run execution environments by invoking `podman` or `docker` (or `nerdctl`) on PATH. The runtime is auto-detected or configured. No container SDK dependency.
- **Alternatives:** the Docker Engine API SDK; native integrations for both.
- **Rationale:** Works with rootless Podman and Docker alike, keeps the binary small, and has a simple failure model.

## D-024: `ansible-inventory` on a worker (resolves Q-010)
- **Decision:** Ansible inventory files are parsed by running `ansible-inventory --list` as a `system` execution on an Ansible-capable worker. The server maps the JSON into nodes.
- **Alternatives:** a native Go parser on the server; native parsing with a worker fallback.
- **Rationale:** Exactly matches Ansible's semantics (group_vars/host_vars directories, ranges, vaulted vars) with no reimplementation.
- **Consequences:** Inventory parsing is asynchronous and needs at least one Ansible-capable worker, including the embedded worker in standalone mode. The server itself never needs Ansible. It also makes inventory *plugins* technically possible (Q-021).
