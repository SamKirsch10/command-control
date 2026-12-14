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
| D-011 | v1 inventory | Static (UI/YAML) and Ansible inventory files | Amended by D-029 |
| D-012 | Scale target | Small to mid-sized teams | Decided |
| D-013 | Worker communication | gRPC from worker to server, with mTLS | Amended by D-083 |
| D-014 | Log storage | Pluggable: DB, filesystem, S3 or GCS | Amended by D-102 |
| D-015 | v1 interfaces | REST API with OpenAPI, CLI, Prometheus metrics | Decided |
| D-016 | Naming and license | Binary `command-control`, MIT license | Superseded by D-082 |
| D-017 | Templating syntax | Rundeck-style `${namespace.key}` substitution | Decided |
| D-018 | Editing Git-sourced resources | Read-only in UI/API | Amended by D-113 |
| D-019 | DB access | sqlc + goose, one query set per dialect | Decided |
| D-020 | SSH host keys | TOFU by default, per-inventory `strict` / `insecure` | Decided |
| D-021 | Ad-hoc commands | In v1 | Decided |
| D-022 | Step outputs | `::set-output` marker lines | Decided |
| D-023 | Container runtime | Shell out to `podman`/`docker` CLI | Decided |
| D-024 | Ansible inventory parsing | `ansible-inventory --list` on a worker | Decided |
| D-025 | Shell quoting | Auto POSIX-quote substitutions, `${raw:...}` opt-out | Amended by D-071 |
| D-026 | Chained job data | Declared job `outputs`, `${parent.outputs.*}` | Decided |
| D-027 | Webhook mapping | `${payload.*}`, `${header.*}`, `${query.*}` plus simple filters | Decided |
| D-028 | Ansible source | `runtime: auto`: host Ansible, else default EE image | Decided |
| D-029 | Inventory plugins | In v1 as opt-in `ansible-plugin` kind | Decided |
| D-030 | Configuration | YAML < env < flags, `_FILE` secrets | Decided |
| D-031 | API design | Spec-first OpenAPI with oapi-codegen | Decided |
| D-032 | Tenancy | Projects only, local and OIDC groups | Decided |
| D-033 | Queue fairness | Per-project and per-job `max_concurrent`, no priorities | Decided |
| D-034 | HA live tailing | Postgres LISTEN/NOTIFY as hints, reads from LogStore | Decided |
| D-035 | Windows targets | v2: OpenSSH + PowerShell and native WinRM | Decided |
| D-036 | Ansible versions | Upstream-maintained ansible-core versions | Decided |
| D-037 | Lost executions | Retry opt-in per job (`idempotent` + `retry_lost`) | Decided |
| D-038 | Job editor | Forms plus a YAML tab | Amended by D-069 |
| D-039 | Hosting | `github.com/samkirsch10/command-control`, GHCR images | Decided |
| D-040 | Worker enrollment | Join token, then a certificate from the server's built-in CA | Amended by D-084 |
| D-041 | RBAC | 5 fixed roles with a documented permission matrix, no custom roles | Decided |
| D-042 | Multi-node step order | `step-first` (default) and `node-first` | Decided |
| D-043 | Node failure | `stop` (default) or `continue`, no percentage threshold | Decided |
| D-044 | Node filter syntax | Boolean DSL (`tags:web && env=prod`) | Amended by D-089 |
| D-045 | Resource YAML | K8s-style apiVersion/kind/metadata/spec envelope | Decided |
| D-046 | v1 step types | `command`, `script`, `ansible` (plus `job`, `sync`, `refresh` via D-111) | Amended by D-111 |
| D-047 | Option types | string, int, bool, enum, multi-enum, secret, node-list, node-filter (D-115) | Amended by D-115 |
| D-048 | Privilege escalation | Become settings on the credential, `become` override per job or step | Decided |
| D-049 | Credential types | ssh-key, ssh-password, ansible-vault, git, registry, generic | Decided |
| D-050 | Schedule misfire | `skip` default, `run-once` with a grace window opt-in | Decided |
| D-051 | Git layout and sync | `.command-control/` directory, push-webhook sync | Decided |
| D-052 | Worker disconnect | Keep running, buffer to disk, `lost` after 5m grace | Amended by D-085 |
| D-053 | CLI and API conventions | `apply`, `/api/docs`, single-server CLI, simple JSON error envelope | Decided |
| D-054 | Performance | Proposed targets adopted as v1 release gates | Decided |
| D-055 | Package layout | Proposed layout adopted as the starting structure | Decided |
| D-056 | OpenAPI timing | Spec-first API set up in milestone 2, not 9 | Decided |
| D-057 | Initial admin | Auto-generated and logged once, or configured; offline `admin user` CLI | Decided |
| D-058 | UI sessions | HMAC-signed cookies, revoked via a per-user session epoch | Decided |
| D-059 | CSRF | Go `http.CrossOriginProtection` (Fetch metadata), no tokens | Decided |
| D-060 | API token format | `cmdctl_<ULID>_<secret>`, SHA-256 hashed | Decided |
| D-061 | Admin and groups | Global admin is a user flag; local and OIDC groups added in D-098 | Completed by D-098 |
| D-062 | Milestone 2 UI scope | Login, sign-out and a home page on the htmx layout | Decided |
| D-063 | Master key sourcing | Generated for SQLite when unset; required for Postgres | Decided |
| D-064 | Envelope format | AES-256-GCM DEK and KEK, record-bound AAD, canary, rewrap rotation | Decided |
| D-065 | Credential storage | Plain non-secret fields plus one sealed secrets blob; write-only merge | Decided |
| D-066 | Credential references | Deferred FKs: in-use deletes refused, project deletes cascade | Decided |
| D-067 | Node attributes and defaults | String attributes; node, then inventory, then credential precedence | Decided |
| D-068 | Milestone 3 UI scope | Full CRUD forms for inventories, nodes and credentials | Decided |
| D-069 | Milestone 4 job editor | Forms + YAML tab now, round-tripped on the server; CodeMirror 5 | Decided |
| D-070 | Vendored browser assets | Committed files with an ASSETS.json checksum manifest and a test | Decided |
| D-071 | Shell quoting | Context-aware quoting (outside, inside "…", inside '…'); amends D-025 | Decided |
| D-072 | Dispatch model | Workers claim queued executions via a conditional update | Decided |
| D-073 | Execution output | JSON lines per execution, gzipped when finished; in-memory live hub | Decided |
| D-074 | Secret option values | Sealed per execution, discarded when it finishes; stored options redacted | Decided |
| D-075 | Script steps and sudo | Upload/run/clean-up execs; sudo password on stdin with exec </dev/null | Decided |
| D-076 | Learned host keys | Per project and host:port, recorded by the worker; "forget" to re-learn | Decided |
| D-077 | Shutdown and recovery | Worker drain_timeout; standalone marks orphans lost at startup | Decided |
| D-078 | Ad-hoc command defaults | Parallelism 5, node_failure continue, node credentials | Decided |
| D-079 | Output stream path | Project-scoped SSE endpoint; amends API-7 | Decided |
| D-080 | Ad-hoc retry | Retry all or only failed nodes; "Run again" pre-fills the form | Decided |
| D-081 | Ansible before Git sync | Playbooks at an absolute path on the worker, optionally confined by `playbook_roots` | Decided |
| D-082 | License | Apache-2.0 with a `NOTICE` file; amends D-016 | Decided |
| D-083 | Worker protocol as built | Leases carry the plan; one `Report` RPC per event; started is confirmed synchronously | Decided |
| D-084 | Worker PKI | Built-in CA in the database; server identity by URI SAN, not host name; `cmdctljoin_` tokens | Decided |
| D-085 | Disconnect buffering | A per-execution on-disk journal delivered in order; amends D-052 | Decided |
| D-086 | Target a worker by name | Built-in, reserved label `worker=<name>` | Decided |
| D-087 | Git sync as built | go-git mirrors on the server; workers fetch pinned commit snapshots from it | Decided |
| D-088 | Inventory syncs as system executions | An internal task in the job spec; results reported by the worker | Decided |
| D-089 | Bare words in node filters | Match a node name or a tag, like Ansible hosts and groups; amends D-044 | Decided |
| D-090 | Schedule fire-time claiming | Conditional `next_fire_at` update replaces leader election (amends TRG-S2) | Decided |
| D-091 | Webhook URLs, secrets & responses | 192-bit token URLs, constant-time HMAC/token auth, 50-entry delivery history | Decided |
| D-092 | Chain rule semantics | `succeeded`/`failed`/`any` status matching, depth cap, cancel stops chaining | Decided |
| D-093 | Webhook rate limiting | Per-webhook in-memory token bucket after auth; capped refusal recording (TRG-W6) | Decided |
| D-094 | Client CLI conventions | Single-server `cli.yaml`, `-o table\|json\|yaml`, `--follow` exit codes | Decided |
| D-095 | Server-side `apply` | Transactional all-or-nothing YAML reconciliation with `--dry-run`/`--diff` | Decided |
| D-096 | `/api/docs` UI | Vendored Scalar API reference with tight per-page CSP | Decided |
| D-097 | OIDC single sign-on | PKCE flow, `(issuer, sub)` identity, no username-based account linking | Amended by D-099, D-108 |
| D-098 | Local & OIDC groups | Local and IdP-synced groups with project roles and admin-group support | Decided |
| D-099 | SSO settings in DB | Sealed `auth.sso` setting edited in Admin UI/API (amends D-097) | Decided |
| D-100 | Audit log | Append-only service-layer `audit_events` with 365-day default retention | Decided |
| D-101 | Execution retention | Configurable age and per-job count limits on finished executions | Decided |
| D-102 | Log stores & HA | `db`, `s3`, `gcs` chunk-to-object stores plus Postgres `command_control_events` relay | Decided |
| D-103 | Project sidebar & Members | Split project pages with sidebar nav and unified Members role editor | Decided |
| D-104 | Readable resource names | Case-insensitive unique Unicode/spaced names for jobs, inventories, triggers | Decided |
| D-105 | Documentation site | Hugo + Hextra site generated from `docs/` to GitHub Pages | Decided |
| D-106 | Demo-data screenshots | `chromedp` lossless WebP captures from live demo server (`tools/screenshots`) | Decided |
| D-107 | User theme preference | Per-user `system`/`light`/`dark` persisted in DB using CSS `light-dark()` | Decided |
| D-108 | Explicit SSO secret update | Keep/Replace/Remove radio controls prevent password-manager clobbering | Decided |
| D-109 | Flash confirmations | Signed one-time `command_control_flash` cookie after form redirects | Decided |
| D-110 | Admin Users & groups UI | Global admin management pages for users, local/OIDC groups, admin groups | Decided |
| D-111 | Server-side action steps | `job`, `sync`, `refresh` steps via `StepAction` RPC with slot lending (amends D-046) | Decided |
| D-112 | Export & Git adopt | `export` YAML generator and `sync --adopt` to attach local resources | Decided |
| D-113 | Git job editor download | Edit UI validates and downloads patched repo YAML file (amends D-018) | Decided |
| D-114 | Inventory `default_port` | Inventory `default_port` omitted from generated Ansible inventories | Decided |
| D-115 | `node-filter` job options | Dynamic run-time node filter option narrowing targets (amends D-047) | Decided |
| D-116 | User time zone preference | Per-user IANA `timezone` persisted on `users` for UI timestamp formatting | Decided |

---

## D-001: Agentless SSH execution
- **Decision:** Workers connect to target nodes over SSH. Nothing is installed on targets.
- **Alternatives:** a Go agent on each node (pull model); a pluggable executor offering both.
- **Rationale:** This matches how Ansible already works and keeps onboarding at zero effort. Firewall and NAT cases are handled by placing workers in the network zones that need them (see D-013).
- **Note:** The executor should still sit behind a Go interface, so an agent or WinRM executor can be added later without redesign. WinRM is now planned for v2 (D-035).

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
- **Deferred:** dynamic inventory scripts, and native cloud provider discovery.
- **Amended by D-029:** Ansible inventory *plugins* were pulled into v1 as the opt-in `ansible-plugin` kind.

## D-012: Scale target
- **Decision:** Up to about 10k nodes, tens of concurrent executions, and a handful of workers. Self-hosting should be easy. See [non-functional.md](non-functional.md).

## D-013: gRPC worker protocol
- **Decision:** Workers open an outbound gRPC connection to the server, secured with mTLS. They lease executions, receive credentials for each execution, and stream logs and results back. Workers never connect to the database.
- **Alternatives:** workers polling a shared DB; a message broker (NATS/Redis).
- **Rationale:** Workers can live in isolated network zones (DMZ, other VPCs) with only outbound access. It works with SQLite and adds no infrastructure dependency.

## D-014: Pluggable log storage
- **Decision:** A `LogStore` interface with database, filesystem and S3-compatible backends. Recent output for running executions is buffered in server memory for live tailing.
- **Amended by D-102:** Added GCS (`gcs`) and unified `db`, `s3`, and `gcs` on a shared DB-staging-then-object design.

## D-015: v1 external interfaces
- **Decision:** A versioned REST API (`/api/v1`) with an OpenAPI spec, a CLI client built into the same binary, and Prometheus `/metrics`.
- **Deferred:** notifications (Slack, email, generic webhooks) move to v1.x or v2.

## D-016: Naming and license
- **Decision:** The binary is named `command-control`. The license is MIT (superseded by D-082: Apache-2.0).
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

## D-025: Automatic shell quoting (resolves Q-019)
- **Decision:** In every field a shell interprets (command steps, script args, ad-hoc commands), substituted values are POSIX single-quoted as one shell word. `${raw:<ref>}` inserts the value verbatim and is flagged by the linter and the UI. References that can't be resolved fail the step. Non-shell fields (Ansible extra-vars through a JSON file, chain and webhook mappings) are never quoted.
- **Alternatives:** no quoting (Rundeck behavior); raw substitution but a required `pattern`.
- **Rationale:** Safe by default against injection through option values and webhook payloads, with an explicit escape hatch.
- **Gotcha:** users must not wrap references in quotes. The linter warns.

## D-026: Declared job outputs (resolves Q-020)
- **Decision:** Jobs declare `outputs:`, which map names to templates over their steps and options. Chained jobs read only `${parent.outputs.*}` (plus `parent.option` and `parent.execution`), not `parent.steps.*`.
- **Alternatives:** declared outputs plus `parent.steps`; only `parent.steps`.
- **Rationale:** Gives each job a stable public interface, so internal step ids can change. It also maps directly onto DAG workflow edges in v2.

## D-027: Webhook mapping extends `${...}` (resolves Q-007)
- **Decision:** Webhook option mappings use `${payload.<gjson path>}`, `${header.<Name>}` and `${query.<name>}`. Filters are a list of `equals`/`not_equals`/`matches`/`exists` conditions, all of which must pass. Mapped values go through normal option validation.
- **Alternatives:** CEL expressions; static values only.
- **Rationale:** One templating syntax across the product. CEL can be added later for complex filters if needed.

## D-028: Ansible runtime `auto` and a default EE (resolves Q-022)
- **Decision:** An Ansible step or inventory `runtime` defaults to `auto`: host `ansible-playbook` if present, otherwise a container using the step's image or the project-published default EE image. Workers with neither don't advertise Ansible capabilities, and the UI explains why.
- **Alternatives:** require host Ansible; always use containers.
- **Consequences:** The project must build and publish a versioned default EE image as part of each release.

## D-029: Ansible inventory plugins in v1 (resolves Q-021)
- **Decision:** A new opt-in inventory kind, `ansible-plugin`, with a plugin config (in a repo or inline), a refresh interval, and credentials injected as env vars. The `ansible-file` kind is locked to `ANSIBLE_INVENTORY_ENABLED=ini,yaml`. Creating a plugin inventory requires `project-admin` *(proposed)*.
- **Alternatives:** allow plugins unofficially; block them until v2.
- **Consequences:** Amends D-011. Native cloud discovery and custom inventory scripts stay deferred.

## D-030: Configuration (resolves Q-016)
- **Decision:** A YAML config file, overridden by `COMMAND_CONTROL_*` env vars, overridden by flags. Every secret setting accepts a `_FILE` variant. Runtime-tunable settings live in the DB and Admin UI.
- **See:** [configuration.md](configuration.md).

## D-031: Spec-first OpenAPI (resolves Q-012)
- **Decision:** A hand-written `api/openapi.yaml` is the contract. `oapi-codegen` generates the strict-server interfaces and types (`net/http`) plus the Go client used by the CLI. Generated code is committed and checked in CI. UI and API handlers share an internal service layer.
- **Alternatives:** code-first (huma or similar).

## D-032: Projects are the only tenancy level (resolves Q-015)
- **Decision:** No organizations in v1. RBAC is bound per project to users or groups, where groups are either local (managed in the UI) or OIDC (synced from claims).
- **Alternatives:** first-class local teams only; organizations from the start.

## D-033: Concurrency limits, no priorities (resolves Q-008)
- **Decision:** A global FIFO queue with optional `max_concurrent` per project and per job. Executions held back by a limit wait without blocking others.
- **Alternatives:** priorities plus quotas; neither.
- **Rationale:** Prevents one project from starving others without a priority scheduler. Priorities can be layered on later.

## D-034: Postgres LISTEN/NOTIFY for HA live tailing (resolves Q-011)
- **Decision:** The server that ingests logs persists them, then sends a NOTIFY with `<exec-id>:<seq>`. Servers holding SSE viewers read new chunks from the LogStore. A slow fallback poll covers missed notifications. The same mechanism carries execution status events.
- **Alternatives:** owner routing; pure polling.
- **Consequences:** The LogStore must expose unfinalized chunks to readers on every server, which affects the S3 backend design.

## D-035: Windows targets in v2, both OpenSSH and WinRM (resolves Q-013)
- **Decision:** Out of scope for v1, apart from Ansible steps using winrm/psrp. v2 adds `shell: powershell` over OpenSSH and a native WinRM executor.
- **Consequences:** v1 must define the `Executor`/`Session` interface and a node `transport` attribute up front. The quoting rules (D-025) need a PowerShell variant in v2.

## D-036: Support upstream-maintained ansible-core versions (resolves Q-014)
- **Decision:** Support the ansible-core versions upstream maintains. CI tests the oldest and newest, and the default EE ships the newest. A version is dropped in the next minor release after upstream end of life.

## D-037: Opt-in retry for lost executions (resolves Q-017)
- **Decision:** No automatic retry by default. Jobs that set `idempotent: true` plus `retry_lost.attempts` are re-queued as a new execution with `retry_of` set. A manual retry is always available.

## D-038: Forms plus a YAML tab (resolves Q-018)
- **Decision:** The local job editor has a forms tab and a YAML tab (CodeMirror 6, vendored pre-built), sharing one validation path. Unknown fields are rejected.
- **Amended by D-069:** CodeMirror 5 instead of 6.
- **Alternatives:** forms only; YAML only.

## D-039: Hosting (resolves Q-023)
- **Decision:** Go module and repo `github.com/samkirsch10/command-control`. Images `ghcr.io/samkirsch10/command-control` and `ghcr.io/samkirsch10/command-control-ee`.

## D-040: Join-token enrollment with a built-in CA
- **Decision:** Admins create short-lived, single- or multi-use join tokens that embed the CA fingerprint. Workers send a CSR with the token and receive a short-lived client certificate from the server's built-in CA, which auto-renews and can be revoked in the UI. The CA key is stored encrypted in the DB so HA replicas share it.
- **Amended by D-084:** Bring-your-own CA cert/key files are supported via `grpc.ca.cert_file`/`key_file`, though the server still signs worker certificates from that CA.
- **Alternatives:** full external PKI; built-in CA only.
- **See:** [execution.md](execution.md#worker-enrollment-d-040).

## D-041: Five fixed RBAC roles (review R-01)
- **Decision:** `admin` (global), plus `project-admin`, `editor`, `operator` and `viewer` per project, with the permission matrix in [security.md](security.md#authorization-rbac). There are no custom roles in v1. `adhoc:run` and credential management are excluded from operator and editor respectively.
- **Alternatives:** 4 roles (merging editor into project-admin); 5 roles plus custom roles.

## D-042: Step-first by default, node-first optional (review R-02)
- **Decision:** `strategy.order: step-first` (default, with a barrier between steps, like Ansible's linear strategy) or `node-first` (each node runs the whole job on its own, which suits rolling restarts).

## D-043: Node failure `stop` or `continue` (review R-02)
- **Decision:** `stop` (default) or `continue`. Failed nodes drop out of later steps. There is no `max_fail_percentage` in v1.
- **Alternatives:** adding a percentage threshold; defaulting to continue.

## D-044: Boolean node filter DSL (review R-04)
- **Decision:** `name:`/`hostname:`/`tags:` terms, `key=value`/`key!=value` attribute terms with globs, combined with `&&`, `||`, `!` and parentheses. A hand-written parser with fuzz tests. Grammar in [inventory.md](inventory.md#node-filters).
- **Alternatives:** Kubernetes label selectors; Rundeck syntax; Ansible patterns.

## D-045: Kubernetes-style resource envelope (review R-03)
- **Decision:** All YAML resources use `apiVersion: command-control/v1`, `kind`, `metadata` and `spec`, with multiple documents per file allowed. The same format serves Git sync and `apply`.

## D-046: Three step types in v1 (review R-03)
- **Decision:** `command`, `script` and `ansible` initially; worker-local, HTTP and approval steps are deferred.
- **Amended by D-111:** Added three server-side action step types (`job`, `sync`, `refresh`), bringing v1 to six step types.
- **Consequences:** Every job still needs targets. Templating rules only concern node-scoped and Ansible steps.

## D-047: Option types (review R-03)
- **Decision:** string, int, bool, enum, multi-enum, secret, plus `node-list`. A `node-list` narrows the job's targets at run time and can never widen them. At most one per job.
- **Amended by D-115:** Added `node-filter` options.
- **Deferred:** options whose choices are fetched remotely, and file upload options.

## D-048: Become on the credential with job and step overrides (review R-05)
- **Decision:** The credential holds `become_method` and `become_password`. A job or step sets `become` and `become_user`. The worker wraps commands (`sudo -S`, with the password on stdin), and Ansible steps map to the `--become*` flags.

## D-049: Credential types (review R-05)
- **Decision:** ssh-key, ssh-password, ansible-vault, git, registry, generic. Cloud credentials are `generic` with documented env var names. Typed cloud credentials are deferred.

## D-050: Schedule misfire policy (review R-06)
- **Decision:** `misfire: skip` by default. `misfire: run-once` runs a single catch-up if the miss is within `misfire_grace` (default 1h). Missed fire times are always recorded.

## D-051: Git resource directory and push-webhook sync (review R-07)
- **Decision:** Resources are discovered under `.command-control/` (configurable per repository). Syncs are triggered by the interval, manually, or by a push webhook with GitHub, Gitea or GitLab authentication, debounced, with other branches ignored.

## D-052: Workers keep running when disconnected (review R-08)
- **Decision:** Keep executing and buffer logs and results to disk (512 MiB cap per execution). Flush on reconnect. The execution is marked `lost` after a 5-minute heartbeat grace period. Late results after `lost` are kept as annotations.
- **Alternatives:** abort locally after the grace period.

## D-053: CLI and API conventions (review R-09)
- **Decision:** `command-control apply -f` (with `--dry-run` and `--diff`, no prune) and an interactive API reference at `/api/docs` are in v1. The CLI targets one server (`login` stores the URL and token, with env vars and flags overriding). Errors use a simple `{"error": {code, message, details[]}}` envelope.
- **Not adopted:** named CLI contexts (deferred), RFC 9457 problem+json.

## D-054: Performance targets are release gates (review R-10)
- **Decision:** UI p95 < 300 ms, worker-to-browser log latency p95 < 1 s, scheduler fires within 5 s, dispatch < 2 s, ≥ 5 MB/s log ingest. Checked by a load test before each minor release.

## D-055: Package layout (review R-11)
- **Decision:** The layout in [architecture.md](architecture.md#package-layout-d-055) is the starting structure. Changes are recorded there.

## D-056: Spec-first OpenAPI from milestone 2
- **Decision:** Auth needed HTTP endpoints, so the D-031 setup (`api/openapi.yaml`, generated strict server and Go client, `make check-generated`) was built in milestone 2 instead of 9. Milestone 9 becomes "CLI client".
- **Alternatives:** hand-written handlers converted later; no HTTP in milestone 2.

## D-057: Initial admin bootstrap
- **Decision:** On first start with no users, create `admin` with `auth.bootstrap_admin_password`, or with a generated password logged once at WARN. Replicas racing to bootstrap are safe, because the unique username makes the losers no-ops. The offline commands `command-control admin user create|set-password|list` write directly to the database.
- **Alternatives:** a one-time setup URL; CLI only.
- **Trade-off:** the generated password lands in the logs. Operators who ship logs elsewhere should set `auth.bootstrap_admin_password_FILE`.

## D-058: Signed-cookie sessions with epoch revocation
- **Decision:** Stateless HMAC-signed session cookies. Revocation without a deny list works through a per-user `session_epoch` embedded in the cookie. The key is configured or generated and stored in the DB, so it's shared across replicas. Idle TTL is 12h (sliding), maximum age 7d.
- **Alternatives:** DB-backed sessions.
- **Trade-offs:** no per-session revocation: sign-out clears the browser cookie, and "sign out everywhere" revokes all of a user's sessions. Each request still loads the user, for the epoch, disabled-state and RBAC checks.

## D-059: CSRF via Fetch metadata
- **Decision:** Go 1.25+ `http.CrossOriginProtection` wraps the UI and API. `http.public_url` is a trusted origin.
- **Alternatives:** synchronizer or double-submit CSRF tokens.
- **Rationale:** No token plumbing in templates or htmx, and all supported browsers send `Sec-Fetch-Site`.

## D-060: API token format
- **Decision:** `cmdctl_<26-char ULID>_<base64url 32-byte secret>`. Lookup is by ULID, and the secret is compared by SHA-256 in constant time. A slow hash isn't needed, because the secret has 256 bits of entropy.

## D-061: Global admin flag; groups deferred
- **Decision:** `users.is_admin` is the global admin role. Role bindings are user-to-project-to-role, one per user per project. Local and OIDC groups (SEC-G1) are deferred to milestone 10, with OIDC.

## D-062: Milestone 2 UI scope
- **Decision:** The UI shell (html/template layout, vendored htmx 2.0.4, CSS with light and dark themes, a strict CSP, cache-busted embedded assets) plus login, sign-out, a home page listing your projects and roles, and 404/error pages. Admin screens come later.

## D-063: Master key sourcing
- **Decision:** Use `secrets.master_key_file` or `secrets.master_key` when set. Otherwise, with SQLite, generate `<data_dir>/master.key` (0600, created exclusively) and warn to back it up. With Postgres, refuse to start without a configured key.
- **Alternatives:** always require one; always auto-generate.
- **Rationale:** Zero-config standalone keeps working, and multi-replica Postgres can't silently end up with one key per replica.

## D-064: Envelope encryption format
- **Decision:** `v1.<8-hex key id>.<base64url wrapped DEK>.<base64url nonce‖ciphertext>`, AES-256-GCM at both layers, with associated data `credential:<id>` or `setting:<key>`. A sealed canary (`secrets.canary`) checks the key at startup. The keyring opens values with the current key or any previous key and seals with the current one. `admin secrets rewrap` re-seals everything (in one transaction) for rotation.

## D-065: Credential storage and update semantics
- **Decision:** Per-type field definitions (D-049) drive validation, the API (`GET /credential-types`) and the UI forms. Non-secret fields are plain JSON. All secrets are one sealed JSON object, and `secrets_set` in the API (`secret_keys` in the store) lists which ones are set. Updates merge fields and secrets, where an empty value deletes. The type and name are immutable. SSH keys and passphrases are validated at save time.

## D-066: Credential reference integrity
- **Decision:** `inventories.default_credential_id` and `nodes.credential_id` are `DEFERRABLE INITIALLY DEFERRED` foreign keys. Deleting a credential in use fails (`409 credential_in_use`, with a reference count), while deleting a project cascades cleanly.
- **Why deferred:** with an immediate check, Postgres evaluates the credential delete inside a project cascade before the referencing nodes are gone. The conformance suite caught this, and SQLite didn't show it.

## D-067: Node attributes and effective connection settings
- **Decision:** Node attributes are string-to-string (filterable, easy to edit); nested Ansible host vars are stored JSON-encoded (INV-A5). Effective settings: the node's port and username, else the inventory default, with the username finally falling back to the credential's `username`. The credential is the node's own, else the inventory default. The UI shows inherited values greyed out. Node, inventory and credential names are immutable (recreate to rename), and `new` is reserved because UI routes use it.

## D-068: Milestone 3 UI scope
- **Decision:** Full CRUD forms: the project page (inventories, credentials, members), the inventory page with a live htmx node-filter preview, create and edit forms for inventories, nodes and credentials (generated from the credential type definitions), and delete confirmation pages. Controls are hidden when the caller lacks the permission, and the server enforces it regardless.

## D-069: Job editor in milestone 4
- **Decision:** The full forms + YAML editor shipped with the execution core. Structural actions (add/remove/move steps and options, switching tabs, validate) post the whole form and the server re-renders it, so the editor works without JavaScript. Switching tabs converts form ↔ YAML on the server; YAML errors keep you on the YAML tab. JavaScript only adds CodeMirror and hides the unused command/script fields.
- **CodeMirror 5, not 6:** CodeMirror 6 is distributed only as ES modules that need a bundler, which would break the no-build-step rule (D-006). CodeMirror 5 is three plain files and works under the strict CSP.

## D-070: Vendored browser assets
- **Decision:** Third-party browser files are committed under `internal/ui/static/` and embedded. `internal/ui/static/vendor/ASSETS.json` records each file's name, version, license, source URL and SHA-256. `make vendor-assets` (`tools/vendorassets`) re-downloads and verifies them, and `-record` records checksums for new or upgraded files after review. `TestVendoredAssets` fails if an embedded file doesn't match the manifest.
- **Alternatives considered:** loading from a CDN (breaks air-gapped installs, loosens the CSP); npm + bundler (adds a Node toolchain); Go modules repackaging JS (unofficial, just vendoring by a third party); `go generate` downloads (a clean `go build` would fail).

## D-071: Context-aware shell quoting (amends D-025)
- **Decision:** Substitution tracks shell quote state across the literal text and escapes each value for its position: as a single-quoted word outside quotes, backslash-escaped inside double quotes, and with `'\''` sequences inside single quotes. `${raw:…}` still inserts verbatim.
- **Why:** with word-only quoting, the natural `echo "hi ${option.x}"` printed literal quotes, and `test "${node.name}" != x` silently compared the wrong string. Writing the milestone 4 tests hit this immediately. A test runs six quoting contexts × fourteen hostile values (`$(…)`, backticks, quotes, `'; echo pwned; '`) through a real `/bin/sh`.

## D-072: Claim-model dispatch
- **Decision:** Workers ask for work. The engine (serialized by a lock) picks the oldest queued execution within its job's concurrency limits, moves it to `dispatched` with a conditional update, builds the plan, and hands it over with a cancel channel. There is no push dispatcher. The embedded worker uses an in-process `workerapi.Gateway`; milestone 6 exposes the same claim over gRPC as the lease RPC.
- **Consequence:** with several server replicas, concurrency limits are only enforced per replica until claims are serialized in the database (milestone 6 or 10).

## D-073: Execution output format
- **Decision:** Chunks are `{seq, ts, step, node, stream, data}`, with streams `stdout`, `stderr` and `system`. The worker splits output into lines (flushing partial lines at 16 KiB), masks secrets, strips `::set-output` lines, numbers chunks, and sends them in batches (every 100 ms or 200 chunks). The filesystem store writes JSON lines and gzips on finalize. An in-memory hub fans out to live viewers and drops viewers that lag.

## D-074: Secret option values
- **Decision:** Secret option values are sealed into `executions.secret_options` with associated data `execution:<id>`. Only the engine opens them, when it builds the plan. They are cleared when the execution finishes. The stored `options` show `****`, re-run forms never prefill secrets, and the values are masked in output.

## D-075: Script steps and privilege escalation
- **Decision:** Script steps upload the inline script to a `mktemp` file (mode 0755) as the login user, run it with its interpreter (possibly escalated), and remove it as the login user. Arguments are each one shell word. Every command runs as `sh -c '…'`. `sudo` gets the become password on stdin, with `exec </dev/null` so the command can't read it; without a password it uses `sudo -n`. `doas` only works without a password, and `su` (which needs a PTY) is rejected.

## D-076: Learned host keys
- **Decision:** Keys learned on first use are stored per project and `host:port`, reported by the worker after it accepts the first key. Trusted keys for a node are its pre-loaded `host_key` plus the learned one. "Accepting a changed key" is implemented as **forget** (project-admin): the next connection learns the host's current key.

## D-077: Shutdown and recovery
- **Decision:** Workers drain for `drain_timeout` (default 30s) and then cancel running executions. Standalone mode marks executions its previous process left running as `lost` at startup. The server closes its store only after the embedded worker has stopped.

## D-078: Ad-hoc command defaults
- **Decision:** Ad-hoc commands run with parallelism 5 and `node_failure: continue`, using each node's effective credential. An optional become applies. Per-run credential override is deferred. Only `node.*` references are available.

## D-079: Project-scoped output stream
- **Decision:** `GET /api/v1/projects/{project}/executions/{id}/output/stream`, consistent with the other project-scoped paths. API-7 is updated to match.

## D-080: Retrying ad-hoc commands
- **Decision:** Finished ad-hoc executions offer **Retry failed nodes** (one click, a new execution with the filter narrowed to the nodes whose status is `failed`) and **Run again** (the Run command form pre-filled). The API is `POST /projects/{p}/executions/{id}/retry` with `{"failed_only": bool}`, which needs `adhoc:run`. The new execution's `retry_of` links back.
- **Why:** transient network failures (a host waking up, a brief ARP miss) are common, and re-running only the affected nodes avoids repeating work on the healthy ones.
- **Not yet:** retrying job executions (failed nodes only, same options). Secret option values are discarded when an execution finishes (D-074), so a job retry would have to ask for them again.

## D-081: Ansible steps before Git sync
- **Decision:** Ansible moved ahead of remote workers (now milestone 5). Until Git sync (milestone 7) adds `repository:`, an `ansible` step's `playbook` is a clean absolute path on the worker, and the playbook's directory is the Ansible project directory (its `ansible.cfg`, roles and vars apply; in a container it is mounted read-only). The worker setting `ansible.playbook_roots` can restrict which directories playbooks may come from.
- **Why:** it makes Ansible usable now with existing playbook checkouts, without building repository sync first. Confining paths matters because anyone with `job:edit` chooses the path.
- **Consequences:** jobs depend on what's installed on the worker, which isn't versioned with the job. Repository playbooks, pinned to a commit, become the recommended form once Git sync exists. The path form stays for local setups.

## D-082: Apache-2.0 license (amends D-016)
- **Decision:** The license changes from MIT to Apache-2.0. A top-level `NOTICE` file carries the attribution.
- **Why:** MIT's only condition is keeping the copyright notice, which redistributors can bury. Apache-2.0 requires redistributions to pass on the `NOTICE` file in a readable place and to mark modified files, and it adds an explicit patent grant. It is also what Rundeck and AWX use.
- **Alternatives:** keeping MIT; AGPL-3.0 (aimed at hosted forks rather than attribution, and many companies won't adopt it); a custom attribution clause (non-standard, not OSI-approved).
- **Consequences:** copies taken before the change remain MIT. Every distribution must ship `LICENSE` and `NOTICE`: the EE image is built from the repo root (`-f ee/Dockerfile`, with an allowlist `.dockerignore`) and puts them in `/usr/share/doc/command-control-ee/`. The server image and release archives must do the same.

## D-083: The worker protocol as built (amends D-013)
- **Decision:** Started with five RPCs (`api/proto/commandcontrol/worker/v1/worker.proto`), later extended to seven with `FetchSnapshot` (D-087) and `StepAction` (D-111). Leases travel on the `Session` stream and carry the execution plan as JSON, which replaces a separate `GetExecutionPlan` call. Progress, including output batches, goes through one unary `Report` call per event instead of a `StreamLogs` client stream and `ReportResult`. A lease is confirmed by the `started` report, synchronously: a worker never runs an execution it couldn't confirm, and an unconfirmed lease is queued again after `grpc.lease_timeout`. Workers ask for work once per free slot, so dispatch stays a pull (D-072).
- **Why:** the plan is already a Go type that changes with the server; JSON in a bytes field avoids mirroring it in protobuf. Unary reports make retries and the at-least-once buffer (D-085) simple: each journal entry is one call that either succeeded or didn't. Code generation uses `buf` and the protoc plugins as pinned `go tool`s, with no protoc install.
- **Consequences:** a lease the session drops before delivery is queued again at once; one delivered but never confirmed waits for the lease timeout.

## D-084: Worker PKI
- **Decision:** A built-in ECDSA CA, created on first server start, stored as the `worker_ca.cert` setting and the sealed `worker_ca.key` setting (rewrapped with the master key), overridable with `grpc.ca.cert_file`/`key_file`. Worker certificates carry the worker ID as a URI SAN (`command-control://worker/<id>`) and are checked against the database on every call, so revocation needs no serial deny list. The server's certificate carries `command-control://server`, and workers verify the CA and that identity instead of a host name, so they can dial the server by IP address or through NAT. Join tokens look like `cmdctljoin_<id>_<ca-sha256>_<secret>`; the fingerprint lets a new worker verify the server before it has the CA. `command-control worker token` works directly on the database like `admin`.
- **Why:** a shared CA in the database works for several server replicas without extra setup, and pinning by identity rather than host name avoids certificate errors in segmented networks, which are the reason to have remote workers.
- **Consequences:** anyone holding the master key and database can mint worker certificates, the same trust boundary as credentials.

## D-085: Disconnect buffering on disk (amends D-052)
- **Decision:** Every report a remote worker makes goes to `<data_dir>/buffer/<exec-id>/events.jsonl` first, and a sender delivers entries in order, at least once, recording its progress in an `acked` file and compacting delivered entries. Undelivered output is capped at 512 MiB per execution with a truncation marker; results are always kept. An execution counts as running until its buffer is delivered, and buffers left by a restart are delivered before the worker registers. A lost execution's output stays open for late delivery and is finalized when a late result arrives.
- **Why:** a worker that loses its connection keeps running; its output and results must reach the server however long the outage lasts, and in the right order relative to registration, which marks unknown executions lost.
- **Consequences:** the buffer uses disk for undelivered reports only. On shutdown a worker gives buffered reports 10s, then leaves them for its next start.

## D-086: Targeting a worker by name
- **Decision:** Every worker has the label `worker=<its name>`, so `worker_selector: {worker: dmz-1}` sends a job to that worker. The key `worker` is reserved: worker configs, registrations and join tokens can't set it.
- **Why:** pinning a job to one machine (for testing, or a host only it can reach) shouldn't require re-enrolling or reconfiguring the worker with a label.
- **Consequences:** a job selected this way waits while that worker is away; labels remain the better choice for groups of workers.

## D-087: Git sync as built
- **Decision:** The server talks to Git with go-git (no git install), keeping a bare mirror per repository. Executions pin repository commits when queued; workers fetch a gzipped tar of each pinned commit from the server (`FetchSnapshot` over the worker gateway, or in-process for the embedded worker) and cache it unpacked per commit. Snapshots hold regular files only (no symlinks or submodules). SSH Git hosts are trusted on first use like nodes (D-020). Local filesystem URLs are refused outside tests.
- **Why:** workers in segmented networks (the reason for remote workers) often can't reach the Git host and shouldn't hold Git credentials; serving pinned snapshots keeps runs reproducible and gives each worker only what its executions need. go-git keeps the server a single static binary.
- **Alternatives:** workers cloning from Git themselves; the git command line.
- **Consequences:** the server needs disk for mirrors and snapshots; LFS and submodules are not supported; very large repositories are slower than with git.

## D-088: Inventory syncs as system executions
- **Decision:** An inventory sync is an execution of `kind: system` whose spec carries an internal `inventory_sync` task (rejected in job definitions). It runs through the normal queue and leases; eligibility comes from its runtime (`ansible-host`/`ansible-container`) and the inventory's `worker_selector`. The worker runs `ansible-inventory --list` and reports the JSON as an `InventoryResult`; the server maps it to nodes in one transaction. Mapping problems are recorded on the inventory, never returned to the worker, so a bad inventory can't make it retry forever. Plugin credentials (generic) become environment variables, passed to containers in a 0600 env file rather than on the command line.
- **Why:** it reuses dispatch, cancellation, lost handling and the output view instead of building a second mechanism, and failed syncs can be read like any run.

## D-089: Bare words in node filters match names or tags (amends D-044)
- **Decision:** A bare word in a node filter (`os_linux`) matches nodes with that exact name or that exact tag. `name:` and `tags:` still mean only one of them, with globs.
- **Why:** nodes often come from Ansible inventories, where groups become tags, and Ansible's `--limit os_linux` means "the host or group os_linux". Requiring `tags:` surprised users who typed a group name.
- **Consequences:** an existing filter that named a node also matches nodes with a tag of that name, so job targets can grow when names and tags overlap. Filters the server builds from node names use `name:` to stay exact.

## D-090: Schedules claim fire times instead of electing a leader (amends TRG-S2)
- **Decision:** Every server looks for due schedules every second. A fire time is claimed by moving the schedule's `next_fire_at` from that time to the next with a conditional update (`WHERE next_fire_at = <the fire time>`); only the server whose update succeeds starts the run and records the events. Misfires are worked out by the same claim: the fire times between the stored `next_fire_at` and now are missed, except the last one when it is under a minute old (on time) or when `misfire: run-once` allows one catch-up within `misfire_grace`.
- **Why:** it gives the property leader election was for (each fire time runs once) with one database update, works the same on SQLite and Postgres, and has no lease to expire or hand over when a server stops.
- **Alternatives:** a Postgres advisory lock or lease row naming one scheduler.
- **Consequences:** every server queries due schedules once a second (an indexed query). Fire times are claimed one schedule at a time, so a slow database delays later schedules rather than duplicating them.

## D-091: Webhook URLs, secrets and responses
- **Decision:** A webhook's URL carries a random token (`/api/v1/hooks/<token>`) that only finds the webhook; requests authenticate separately with an HMAC-SHA256 signature of the body or with the secret itself in a header. The secret is generated and shown once (sealed with the master key), or comes from a generic credential, which Git-defined webhooks must use. Filters that don't pass give `204`; a disabled webhook or a run skipped by `concurrency: skip` gives `409`; options that can't be resolved or are invalid give `422`. The last 50 requests are kept per webhook with the reason.
- **Why:** the URL token keeps webhooks unguessable without a user, and the separate secret lets Git hosts sign payloads. Credentials keep secrets out of repositories. Recording why a request did nothing is what people need when a hook "doesn't work".
- **Consequences:** a client that has the URL but not the secret only gets `401`s, recorded within a budget (D-093).

## D-092: Chain rule semantics
- **Decision:** `on: failed` matches `failed` and `lost`; `on: any` matches succeeded and failed; a canceled execution starts nothing. Job outputs are evaluated before chain rules, when the execution finishes, and both write their notes (absent outputs, started runs, "chain trigger failed: …") at the end of the parent's output. Cycles are refused at definition time over all rules in the project, enabled or not; at run time a chain stops at depth 10 (11 jobs). Chained executions record their parent and depth, and are started by the rule (not by a user).
- **Why:** a lost run usually needs the same follow-up as a failed one, while a cancel is a person deciding to stop. Counting disabled rules in cycle checks means enabling a rule can never create a loop.

## D-093: Webhook rate limiting (TRG-W6)
- **Decision:** A token bucket per webhook, in each server's memory: `webhooks.rate_limit` requests a minute (default 60) with bursts of `webhooks.burst` (default 20), checked after the request authenticates. Over the limit the response is `429` with `Retry-After`. Refused requests (wrong secret or rate limited) are recorded in the webhook's history at most 10 times a minute.
- **Why:** counting only authenticated requests means a leaked URL without the secret can't block legitimate deliveries, and checking the HMAC costs no database writes. Bounding what refusals record keeps a flood from turning into database load. An in-memory bucket needs no coordination; the limit exists to protect the queue and the database from a misbehaving sender, not to be exact.
- **Alternatives:** a per-webhook limit stored with each webhook; limiting before authentication; a shared counter in the database.
- **Consequences:** with N servers behind a load balancer a webhook can get up to N times the limit. The limit is server-wide, not per webhook.

## D-094: Client CLI conventions (milestone 9)
- **Decision:** Client commands live in the same binary next to the run modes: `login`, `logout`, `whoami`, `project list|use`, `job list|get|run`, `exec list|get|logs|cancel|retry`, `run` (ad-hoc), `inventory list`, `node list`, `repo list|sync`, `schedule list`, `webhook list`, `chain-rule list` and `apply`. `login <url>` signs in with a username and password like the UI and creates an API token named after the machine (or stores a token from `--token-stdin`); the URL, token and an optional default project go in `~/.config/command-control/cli.yaml` (0600; `$XDG_CONFIG_HOME` and `COMMAND_CONTROL_CLI_CONFIG` move it). Flags (`--server`, `--token`, `-p`) beat `COMMAND_CONTROL_SERVER`/`_TOKEN`/`_PROJECT`, which beat the file. `logout` deletes the token on the server too. Every listing has `-o table|json|yaml`. `--follow` streams the SSE output with node-name prefixes for command and script steps (as in the UI), reconnecting with `Last-Event-ID`; it exits 0 when the execution succeeds, 2 when it finishes any other way, and 130 on Ctrl-C (which stops following, not the execution). Ad-hoc `run` follows by default (`--detach` doesn't).
- **Why:** signing in with a password is what people expect from `login`, and a per-machine token can be revoked on its own. Distinct exit codes let CI tell "the job failed" from "the CLI failed".
- **Consequences:** `COMMAND_CONTROL_SERVER` means the worker's gateway address to `command-control worker` and the API URL to client commands; client commands reject a value that isn't an `http(s)://` URL with a clear message.

## D-095: apply runs on the server, all or nothing
- **Decision:** `apply` sends the files to `POST /projects/{p}/apply`, which parses them like a Git sync, validates every resource (with the same checks as the UI and API, problems naming file and line), and writes them in one transaction, so nothing is applied unless everything is valid. It creates and updates local resources, never deletes, and refuses resources defined in a repository. The server returns each resource as YAML before and after; identical ones are `unchanged` and not written (a job's version doesn't move), and `--diff` shows the difference. `dry_run` validates and reports without writing. Steps in applied jobs must name the `repository` of any file they use, since the job isn't defined in one. Webhooks applied without a credential get a generated secret, returned once.
- **Why:** validation needs the database (job and inventory names, credentials, cycle checks), and doing it on the server keeps the CLI thin and the rules identical to Git sync. All-or-nothing matches Git sync and avoids half-applied directories.
- **Alternatives:** the client calling the CRUD endpoints one by one (no dry run, partial failures); kubectl-style client-side merge.

## D-096: Scalar for the API reference
- **Decision:** `/api/docs` serves Scalar's API reference (`@scalar/api-reference` 1.86.0, MIT), vendored and checksummed in `internal/ui/static/vendor/` like CodeMirror, reading `/api/v1/openapi.json`. It needs no sign-in (the OpenAPI document is public); its "Test request" client calls this server with a bearer token or the browser session. Fonts, the AI agent and telemetry are off. The page has its own CSP: the UI's, except `style-src 'self' 'unsafe-inline'`, because Scalar injects styles at run time (some without its CSP nonce, so a nonce-only policy breaks it). Scripts, connections and fonts remain same-origin. Third-party license texts are vendored next to each asset and listed in `NOTICE`.
- **Why:** the user chose Scalar over Redoc and Swagger UI for its interactive client and modern layout. Allowing inline styles on one page that loads no third-party script sources is a small, contained relaxation.
- **Alternatives:** Redoc (read-only), Swagger UI (dated); a nonce-only style policy (breaks Scalar 1.86).
- **Consequences:** the binary grows by about 4.7 MB.

## D-097: OIDC single sign-on as built (SEC-A3)
- **Decision:** One OpenID Connect provider with an issuer, client ID and secret, scopes, `username_claim` (default `preferred_username`), `groups_claim` (default `groups`) and a button label. *(First built as config-file keys; moved to database settings by D-099.)* It uses the authorization code flow with PKCE (S256), a nonce, and a state value kept in a signed 10-minute cookie scoped to `/auth/oidc`. The redirect URL is `<http.public_url>/auth/oidc/callback`, so `http.public_url` is required. The provider is discovered on first use and again after a failure, so an unreachable provider doesn't stop the server. Claims missing from the ID token are taken from userinfo.
  - Users are found by issuer and subject. On first sign-in a user is created with a username made from the username claim (lowercased, other characters replaced by `-`), no password, and the `name` claim as display name. If a local user already has that username, sign-in is refused: accounts are never linked by name, which would let whoever controls the provider's usernames take accounts over. Disabled users can't sign in. Every sign-in updates the display name and the user's OIDC groups.
  - Limiting password sign-in to global admins (break-glass; the "Password sign-in" setting) works while SSO is on; the sign-in page then puts the password form behind "Administrator sign-in". API tokens keep working.
  - SSO users create API tokens on the new **Account** page (which also lists their groups and roles, changes passwords for local users, and signs out everywhere), and use `command-control login <url> --token-stdin`.
- **Why:** self-hosted deployments almost always have one identity provider. Refusing name-based linking is the safe default.
- **Alternatives:** several providers; linking existing accounts by username or email.
- **Consequences:** an existing local user who moves to SSO must be deleted by an admin first (usernames are immutable).

## D-098: Groups as built (SEC-G1, SEC-G2)
- **Decision:** Groups are `local` (created by admins, members added and removed by admins) or `oidc` (created the first time a sign-in's groups claim names them; membership is exactly the claim at each sign-in and can't be edited by hand; a sign-in without the claim leaves memberships alone). Names are unique per source. A group can have a role in each project (`/projects/{p}/group-role-bindings/{group}`), and members get the highest of their own role and their groups' roles. A group can be an admin group, which makes its members global admins (computed per request, so leaving the group takes effect at once). Groups are managed through the API (`/groups`), by ID or name; the project page lists group roles. The last-admin protection still counts only users with the admin flag.
- **Why:** mapping IdP groups to project roles is the main reason teams want SSO; highest-role-wins is the least surprising combination.
- **Consequences:** deleting an OIDC group deletes its project roles; it comes back without roles at the next sign-in that names it.

## D-099: Single sign-on settings live in the database (amends D-097)
- **Decision:** The OIDC provider and the password sign-in rule are server-wide settings in the database (setting `auth.sso`, a JSON object sealed with the master key because it holds the client secret, and re-sealed by `admin secrets rewrap`), not config-file keys. Admins edit them on a new **Admin → Settings** page (with **Test connection**, which runs discovery without saving) or through `GET/PUT /api/v1/settings/sso` and `POST /api/v1/settings/sso/test`. Saving applies them at once on that server; every server re-reads them every 10 seconds. The client secret is write-only: blank keeps it. `http.public_url` stays in the config file and is required to turn SSO on. Issuers must be `https://`, except on this machine (loopback) for development. The Settings page is where other runtime settings (CFG-6: retention, the default EE image) will go.
- **Why:** changes need no restart and every replica shares one source of truth, which matters once several servers run (milestone 10). Lockout is covered: password sign-in for admins always works, and so do the offline `admin user` commands.
- **Alternatives:** the config file (D-097 as first built); config keys that seed the database on first start (more moving parts, and two places to look).
- **Consequences:** infrastructure-as-code setups configure SSO through the API (`PUT /settings/sso`) rather than the config file.

## D-100: The audit log as built (SEC-AU1, SEC-AU2)
- **Decision:** An append-only `audit_events` table: time, actor (name, ID and type: `user`, `token`, `system`, `worker` or `trigger`), action (`<resource>.<verb>`, such as `job.update`), resource type and name, project, source IP and details. Names are copied into each event, so it stays readable after what it names is deleted. Details never contain secret values (credential events name the credential and its type only).
  - **Recorded:** sign-ins (password and single sign-on), user, token, project, role binding, group and group role changes, credential changes and **use** (each time an execution's plan decrypts a credential, on behalf of whoever started it), changes to inventories, nodes, jobs, schedules, webhooks, chain rules and repositories (including detach and secret rotation), host keys forgotten, repository syncs that changed something or failed (and every manual sync), `apply` (with the changes), execution starts (by a user, or by the schedule, webhook or chain rule that started them) and cancels, settings changes, worker enrollment, revocation and deletion, and join tokens. Failed sign-ins aren't recorded (the logs have them).
  - Events are written by the service layer after a change succeeds, so the UI, API and CLI record the same events. Writing is best effort: a failure is logged and the change stands.
  - **Reading:** admins only, through `GET /api/v1/audit` (filters by actor, action or action prefix, project and resource; cursor paging), the **Admin → Audit log** page, and `command-control audit list`. Nothing updates or deletes events except retention.
  - **Retention:** a database setting on the Settings page (`/api/v1/settings/audit`), 365 days by default, 0 keeps everything; servers delete older events hourly.
- **Why:** recording in the service layer covers every entry point with one mechanism. Best-effort writes keep an audit outage from taking the product down; for stricter needs, ship the structured logs as well.
- **Consequences:** the generated client now always prefixes enum constants (`client.RoleEditor`, `client.WebhookAuthTypeHmacSha256`), so new enum values elsewhere can't rename them.

## D-101: Execution retention as built (STO-L4)
- **Decision:** Two limits, set on Admin → Settings or `/api/v1/settings/retention` (setting `retention.executions`): delete finished executions older than N days, and keep only the newest N executions of each job, counting each inventory's syncs as a job of their own. Ad-hoc commands follow the age limit only. Queued, dispatched and running executions are never deleted (they count toward a job's newest N). Deleting removes the execution, its per-node and per-step results, and its output. Both limits are off by default. Every server runs a bounded pass (up to 5,000) hourly; each pass that deleted something adds one `executions.prune` audit event. Schedule events, webhook deliveries and audit events that name a deleted execution are kept.
- **Why:** off by default means an upgrade never deletes history nobody asked to delete. Counting syncs per inventory matters because plugin inventories refresh every 15 minutes.
- **Alternatives:** per-project or per-job limits (later, if needed); archiving output to object storage before deleting (with the S3 log store).

## D-102: Log stores and several servers as built (STO-L2, D-014, D-034)
- **Decision:** `logs.store` is `filesystem` (default), `db`, `s3` or `gcs`.
  - `db` keeps output as rows (`execution_log_chunks`, bytes, so NUL survives), which every server can read.
  - `s3` and `gcs` keep a running execution's output in the same rows, then at finalize upload one gzipped JSON-lines object (the filesystem store's format) and delete the rows. A finalize whose upload fails leaves the rows, which still serve readers, and every server retries such output every 5 minutes.
  - S3 uses minio-go (any S3-compatible service; static keys or the AWS credential chain). GCS uses its JSON API with Application Default Credentials or a service account key file (only that credential type is accepted from the file).
- **Several servers** (Postgres):
  - A relay on each server LISTENs on `command_control_events`. Payloads are hints (`<server> <kind> <execution> <arg>`): new output up to a seq, a status, `wake` or `cancel`.
  - A server with viewers of an execution reads new output from the log store after its cursor and polls every 2 s for lost notifications.
  - `wake` makes idle workers on every server look for work when something is queued or finishes. `cancel` reaches the worker's session wherever it is connected, and heartbeats re-check `cancel_requested` in case the signal was lost.
  - Claims of jobs with `concurrency: queue` or `max_concurrent` check and dispatch under a Postgres advisory lock per job, so two servers can't both start the last allowed run.
- **Why:** hints rather than data keep NOTIFY payloads small and make a lost notification only a delay. The rows-then-object design gives live output on every server without object storage appends, and keeps the object store optional.
- **Alternatives:** routing viewers to the ingesting server; streaming output through NOTIFY; the official cloud SDKs (much larger dependencies for three calls).

## D-103: Project pages with a sidebar
- **Decision:** A project's sections are separate pages, listed in a sidebar on every page inside the project: Jobs (the landing page, with recent executions), Executions, Inventories, Repositories, Credentials, Host keys and Members (`/projects/{p}`, `/projects/{p}/executions`, `/inventories`, `/repositories`, `/credentials`, `/host-keys`, `/members`). The current section comes from the URL, so nested pages (a job, an inventory, a credential form) highlight their section without each handler saying so. Breadcrumbs of inventory, credential and repository pages include the section. At narrow widths the sidebar becomes a scrolling row of tabs. Error pages don't show it.
- **Why:** the single project page had grown to seven sections; each page now loads only what it shows.
- **Members:** project admins add a person by username or a group by kind (local or single sign-on, since names are only unique per kind) and name, change roles with a picker per row, and remove members after a confirmation. Only global admins get name suggestions, because listing users and groups is admin-only. A change that removes the signed-in user's own access sends them home.

## D-104: Readable names
- **Decision:** Jobs, inventories, credentials, repositories, schedules, webhooks and chain rules have names people read: 1-100 letters (any script), digits, spaces and `. _ - ( ) [ ] : , ' + & @`, starting with a letter or digit, without a trailing space or two spaces in a row (`internal/names`). Forms trim surrounding spaces. `new`, `preview` and `options` are reserved because UI routes would shadow them.
  - Names are unique per project **ignoring case** (`UNIQUE (project_id, lower(name))`, migration 00012), and lookups by name ignore case, so `/jobs/deploy` finds `Deploy`.
  - Git sync and `apply` match existing resources ignoring case. A name whose case changed renames the resource in place (the update queries now set `name`), keeping its ID, history and webhook URL. Two names in one repository that differ only in case are a duplicate.
  - References inside specs (`targets.inventory`, `ansible.repository`, a trigger's `job`, `from`, `to`) use the name as written.
  - Projects, users, groups, nodes, step IDs, option names, labels and workers keep identifier rules: they're typed in `-p`, node filters, templates and Ansible host names.
  - The UI escapes names in URLs (`url.PathEscape` in its URL helpers; html/template in links), and the API client escapes path parameters.
- **Why:** job and trigger names are labels people read in lists, schedules and notifications; slugs made them awkward. Disallowing `/ ? # %` and `$ { }` keeps names safe in URL paths and away from template syntax.
- **Alternatives:** a separate display name next to a slug (two names to keep in sync); case-sensitive uniqueness (`Deploy` and `deploy` side by side would be confusing in lists and the CLI).

## D-105: The documentation site
- **Decision:** The user docs are published with **Hugo** (pinned in the Makefile, v0.170.1) and the **Hextra** theme (a Hugo module, v0.13.0) to GitHub Pages at `samkirsch10.github.io/command-control`, by `.github/workflows/docs.yml` on pushes to `main`. Pull requests that touch the docs only build them.
  - `docs/` stays the single source and plain Markdown that reads well on GitHub. `site/` holds the config, the section landing pages and two render hooks, and mounts `docs/` as content with `docs/README.md` as the home page.
  - Each page's `# Title` line is dropped on the site, which shows the front matter `title`. Pages are ordered by a `weight` in their front matter.
  - Relative `.md` links become site links; links that leave `docs/` (the design spec, the API spec) point at the file on GitHub. A link that resolves to nothing is a warning, and `make docs` builds with `--panicOnWarning`, so it fails the build.
  - Locally, `make docs-serve` installs the pinned Hugo into `bin/` with `go install`; CI downloads the same release and checks it against the published checksums.
- **Why:** Hugo is a single Go binary with a long track record, which fits a Go project. MkDocs Material, the first candidate, is in maintenance mode until its end of life in May 2027, and its successor Zensical is still pre-1.0.
- **Alternatives:** MkDocs Material; Zensical; Docusaurus (needs Node).

## D-106: Screenshots from demo data
- **Decision:** `make screenshots` (`tools/screenshots`) runs the real `bin/command-control standalone` with a fresh data directory, four in-process SSH servers as nodes (`sshtest.New`), and demo data created through the public API and `apply`: three projects, members and a group, a credential, an inventory, five jobs, schedules, a webhook, a chain rule, and runs (one failing on purpose) whose outcomes it checks. It then drives an installed Chrome-family browser with chromedp (v0.24.0) through 17 pages, signing in through the login form, once with `prefers-color-scheme: light` and once with `dark`, and saves 1280-wide viewports at 2x into `docs/images` as `<page>.webp` and `<page>-dark.webp`: lossless WebP encoded in Go (nativewebp v1.3.0), about half the size of PNG, so both themes take about 3.7 MB. Before each capture it rewrites, in the page text only, the throwaway server's address to `https://cc.example.com` and each node's `127.0.0.1` and random port to a private address and 22. `make demo` runs the same server and data until interrupted.
  - The docs link the images relatively (as GitHub shows them), each twice with GitHub's `#gh-light-mode-only` and `#gh-dark-mode-only`, so GitHub shows the one for the reader's theme. The site mounts `docs/images` at `/images`; its image render hook resolves the paths and turns the markers into classes that `site/assets/css/custom.css` shows according to Hextra's light/dark toggle.
  - The admin's time zone (D-116) and the browser's (`Emulation.setTimezoneOverride`) are both `America/New_York`, so times show in a zone other than UTC and the pages look the same on any machine.
  - Screenshots are committed and retaken by hand when the UI changes, not in CI: they differ on every run (IDs and times).
- **Why:** screenshots of real pages with realistic data, rerun in a minute after a UI change, stay accurate where hand-made ones drift. Driving the browser through the DevTools protocol works with whichever Chrome-family browser is installed.
- **Alternatives:** Playwright (needs Node or Python and its own browsers); go-rod (unmaintained since 2024); hand-made screenshots; Chrome's own WebP capture (lossy: text edges change by up to 39/255); `cwebp` (about 30% smaller, but another tool to install).

## D-107: A color scheme preference
- **Decision:** Each user has a `theme`: `system` (the default), `light` or `dark`, set on the Account page (Appearance) or with `PATCH /api/v1/me` and returned on the user (`users.theme`, migration 00013). Pages for a user who chose light or dark carry `<html data-theme="…">`.
  - The stylesheet writes each color token once as `light-dark(light, dark)`. `:root` has `color-scheme: light dark`, so the browser's preference picks, and `data-theme` forces `color-scheme: light` or `dark`. The CodeMirror colors follow the same tokens.
  - The API reference passes the choice to Scalar (`forceDarkModeState`, hiding its own toggle); with `system` Scalar follows the browser.
  - The sign-in page, before anyone is signed in, follows the browser.
- **Why:** a server-side preference follows the person to every browser and device, unlike one kept in the browser. `light-dark()` lets one set of tokens serve all three choices without repeating the dark palette.
- **Alternatives:** a per-browser toggle in local storage; keeping the `prefers-color-scheme` media query and repeating the dark tokens under `[data-theme="dark"]`.

## D-108: Replacing the stored single sign-on secret is explicit
- **Decision:** Once a client secret is stored, the Settings form offers Keep (the default), Replace it with a new one, or Remove it; the server ignores the secret box unless Replace is chosen, and refuses Replace with an empty box. Clicking into the box chooses Replace. The box has `autocomplete="new-password"` and the 1Password, LastPass and Bitwarden ignore attributes. A sign-in that fails with `invalid_client` explains what to check.
- **Why:** browsers and password managers fill a saved sign-in password into any password box, `autocomplete="off"` notwithstanding; re-saving other settings then replaced the secret with the admin's password, and sign-in failed with `invalid_client` (found with Authentik). The API was not affected: leaving `client_secret` out keeps the stored one.

## D-109: Confirmations after a save
- **Decision:** A form that redirects back can leave a one-time message for the next page ("Members of group ops are now an operator in web."), shown at the top of the page in green with `role="status"`. It travels in a cookie (`command_control_flash`, one minute, HttpOnly, SameSite=Lax) signed with a key derived from the session key, so nobody can make the UI show text of theirs, and it's cleared when shown. The Members page's adds, role changes and removals use it, as does the Appearance setting; every delete confirms itself with its confirm page's title in the past tense ("Delete job deploy?" → "Deleted job deploy.").
- **Why:** a save that redirects to the page it came from otherwise looks like nothing happened.
- **Alternatives:** a `?saved=1` query parameter (as the Settings page has; fine for fixed text, but a message with names in the URL could be forged by a link); htmx partial updates.

## D-110: Admin → Users & groups
- **Decision:** Global admins manage accounts and groups at `/admin/users`: a users table (sign-in method; global admin by flag or through named admin groups; disabled; last sign-in; Make admin and Disable per row), a New user form for password accounts, a groups table (kind, member count, admin group) and a New local group form. A user's page shows their groups and project roles and sets the admin flag, disables, changes their display name, sets a password (password accounts only), signs out everywhere and deletes; your own page leaves out what would lock you out. A group's page toggles Admin group, adds and removes members of local groups (single sign-on groups' members come from the provider), lists its project roles and deletes it. A change that removes your own admin role sends you home. Every action confirms itself (D-109). The pages use the service calls the API uses, so the last-admin and self-delete rules hold.
- **Why:** making an identity provider's group global admins, or disabling someone, needed the API.

## D-111: Job, sync and refresh steps
- **Decision:** Three step types are carried out by the server, once for the whole job, and the step waits: `job: {name, options}` runs another job of the project (the step fails unless it succeeds; its job outputs become the step's outputs), `sync: {repository}` syncs a repository now (output `commit`), and `refresh: {inventory}` refreshes an Ansible inventory.
  - The worker asks with `StepAction` (in process for the built-in worker; a gRPC call for remote workers, which advertise the `actions` capability). What to do comes from the execution's stored spec; the worker sends only a job step's expanded options. The server answers within about 20 seconds and the worker asks again until done. The child run is found by `executions.parent_step` (migration 00014), so asking again never starts a second one.
  - A sync step replaces the execution's pins for that repository (`SetExecutionRepositories`), and the worker uses the new commit for the rest of the run, so "sync, then run the script from the repository" runs the new script.
  - The result is reported on every node still in the run, so the node×step grid, `node_failure` and the final status work unchanged. `${steps.<id>.outputs.<key>}` resolves without naming a node when every node has the same value. Action steps need step-first order and can't retry.
  - A waiting step lends its worker slot to one more execution loop until it finishes, so a child (or grandchild) can run on the same worker even when every slot is busy. Ending the parent run (cancel, timeout, failure) cancels the children its steps started. Child runs have trigger `step`, link to the parent, and count toward the chain depth limit.
- **Why:** sequencing inside one job ("sync, then deploy, then check") with one result, which chain rules (after the whole job) and repository sync intervals can't give.
- **Alternatives:** steps run by the worker calling the API with a token (workers have no user); fire-and-forget job steps (later steps couldn't use the result); a separate workflow resource (v2, D-009).

## D-112: Export, and adopting local resources into a repository
- **Decision:** `GET /api/v1/projects/{p}/export` (and `command-control export`, and **Export YAML** on the Jobs and job pages) writes jobs, inventories, schedules, webhooks and chain rules as YAML documents in the apply/Git format: everything, kinds, or `kind/name`s. It reuses apply's YAML for each kind, names credentials, writes no secrets, and flags webhooks with generated secrets in a header comment, since Git-defined webhooks need `auth.credential`.
  - A sync with **adopt** (project-admin; **Adopt them and sync** on the repository page after a sync failed for that reason, `repo sync --adopt`, `?adopt=true`) treats local resources with the names the repository defines as its own: they are updated in place with the repository as their origin, keeping IDs, history and triggers, and are listed as `adopted` in the sync's summary and audit event. What a sync may delete still goes by strict ownership, so adopting never deletes local resources the repository doesn't define; resources from another repository are never adopted.
- **Why:** moving hand-made jobs into Git otherwise meant deleting them first, which unlinks their run history and deletes their schedules and webhooks.
- **Alternatives:** adopting automatically on every sync (a repository could silently take over UI-made jobs); an "attach to repository" action per resource.

## D-113: Editing a Git-defined job downloads its file
- **Decision:** A job defined in a repository opens in the job editor (Edit on its page). The editor says where it comes from, validates with the repository's rules (paths in "its own" repository are allowed), and replaces Save with **Download <file>**: the job's file at the repository's last synced commit with the job's YAML document replaced, keeping the file's other documents and the comments above the job byte for byte. Nothing is saved; the next sync after a commit applies the change. If the file can't be read (no mirror, the file moved), the download is the job's document alone.
- **Why:** editing Git-managed jobs with the form and validation, without detaching them or hand-editing YAML.

## D-114: The inventory's default port isn't passed to Ansible
- **Decision:** The generated Ansible inventory sets a host's `ansible_port` only when the port is the node's own: set on the node, or `ansible_port` from an Ansible inventory (already the host's own variable there). The inventory's `default_port` applies only to command and script steps (SSH). Ansible steps otherwise get the port from Ansible's settings: `group_vars`, `ansible.cfg`, or the connection's default (22 for SSH, 5985/5986 for WinRM). The server tells the worker which ports are the node's own (`OwnPort` in the plan; older workers ignore it and keep writing every port). The node list and node page say an inherited port is for command and script steps, and show "winrm default" for nodes with a non-SSH `ansible_connection`.
- **Why:** inventory host variables override `group_vars`, so writing the inheriting default as every host's `ansible_port` overrode WinRM's 5985/5986 for a Windows host in a mixed (Proxmox) inventory, and any port set in `group_vars`.
- **Alternatives:** dropping a node's own port too (an Ansible inventory's explicit `ansible_port`, or a port set on a static node, would be silently lost); applying the default only for SSH connections (still overrides `group_vars`).

## D-115: node-filter options
- **Decision:** A `node-filter` option takes a node filter expression at run time, ANDed with `targets.filter` (and with any other `node-filter` options), so like `node-list` it narrows the targets and never widens them. Values are parsed when the run is requested, and a run they would leave without nodes is refused with a validation error on the option. It may have a default, and a job may have several. The run form shows the nodes the run would target as the filter is typed. Ansible steps see it as a smaller generated inventory, the same as any other narrowing of the targets, so it serves as a run-time `--limit`.
- **Why:** narrowing a run by tag or attribute (`tags:web && region=us-*`) rather than ticking node names, which a `node-list` can't do and which doesn't scale to large inventories.
- **Alternatives:** an `ansible.limit` step field passed as `--limit` (Ansible pattern syntax, but nodes it excludes would show as succeeded and still run later steps, a pattern matching nothing fails every node, and the run form can't preview it); templating `targets.filter` with `${option.*}` (the job's targets would no longer be knowable before a run, which `node-list` validation and previews rely on).

## D-116: A time zone preference
- **Decision:** Each user has a `timezone`, an IANA zone name (`users.timezone`, migration 00015, default `UTC`), set on the Account page (Time zone) or with `PATCH /api/v1/me` and returned on the user. Validated like a schedule's zone: it must load, and `Local` (the server's zone) is refused. The UI's `ts` helper, which formats every timestamp except a schedule's, shows times in the user's zone with its abbreviation (`Dec 7 09:30:00 EST`). Schedules keep showing their own zone. The API and log downloads stay RFC 3339 in UTC.
  - `html/template` can't change a template's functions once it has run, so the UI parses a set of pages per zone in use, on first use, and keeps it; the set for `UTC` is parsed at start-up and serves anyone signed out or whose zone no longer loads.
  - The Account page offers the browser's zone (`Intl.DateTimeFormat().resolvedOptions().timeZone`) with one click.
- **Why:** UTC times made people convert in their heads to answer "did last night's run happen?". A server-side preference follows the person between browsers, as the theme does (D-107), and keeps the pages server-rendered.
- **Alternatives:** converting `<time>` elements in the browser (times would change after load and not show without JavaScript, and htmx swaps would need re-converting); always using the browser's zone (no way to pick another, such as the servers' zone).
