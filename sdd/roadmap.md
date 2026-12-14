# Roadmap

## v1 (MVP)

The milestones are ordered so that each one is usable on its own. Ansible and remote workers swapped places after milestone 4.

1. ✅ **Skeleton:** the binary with run modes, config, the store layer (SQLite and Postgres), migrations, slog, `/healthz`, `/metrics`. *(done: the worker has a lifecycle only, with the protocol arriving in milestone 5. The only table is `settings`.)*
2. ✅ **Auth:** local users, bootstrap admin, sessions, API tokens, project RBAC. *(done: also pulled in the spec-first OpenAPI setup (D-056), projects, and the UI shell with login (D-062). Groups and service accounts are deferred.)*
3. ✅ **Inventory and credentials:** projects, static inventory, built-in encrypted credentials. *(done: master key and rotation (D-063, D-064), six credential types, static inventories and nodes, the node filter language, and full CRUD UI (D-068).)*
4. ✅ **Execution core:** jobs with command and script steps, `${...}` templating, step outputs, ad-hoc commands, the SSH executor with TOFU host keys, the embedded worker, the execution lifecycle, the log store (filesystem), the live log UI. *(done: claim-model engine (D-072), SSH executor with TOFU, embedded worker, file log store, live UI, and the forms + YAML job editor pulled forward (D-069). Deferred: job outputs/chaining (milestone 8), retry_lost (done in milestone 6), su become, project-level max_concurrent.)*
5. ✅ **Ansible:** host and container runtimes, credential materialization, structured events. *(done, swapped ahead of remote workers: `ansible` steps with playbooks at a path on the worker until Git sync (D-081), host and container runtimes, the callback plugin for per-node results and `set_stats` outputs, vault and registry credentials, and the default EE image (`ee/`, published by CI). Deferred: worker capabilities (with remote workers), per-task results in the UI.)*
6. ✅ **Remote workers:** the gRPC protocol, mTLS enrollment, dispatcher with labels and capabilities. *(done: the worker protocol over mTLS (D-083), the built-in CA and join tokens (D-084), certificate renewal and revocation, dispatch by `worker_selector` and capabilities with queue reasons, lease expiry, disconnect buffering on disk (D-052, D-085), lost detection and opt-in `retry_lost` (D-037), the Workers admin page, the API and `worker token` CLI. Deferred: claims serialized in the database for several server replicas (done in milestone 10, D-102), a manual retry for lost job executions.)*
7. ✅ **Git sync and Ansible inventories:** repositories, YAML resources (read-only in the UI), `ansible-file` and `ansible-plugin` inventories through worker system executions, commit pinning, the default EE image. *(done: go-git mirrors on the server with commit snapshots shipped to workers (D-087), interval, manual and push-webhook syncs with all-or-nothing reconciliation, detach, Git-defined jobs and inventories, repository playbooks and `script.path`, `ansible-file` and `ansible-plugin` inventories synced by `ansible-inventory` on workers (D-088). The default EE image was done in milestone 5. Deferred: INV-A4 (passing the original inventory file to playbooks), Schedule/Webhook/ChainRule resources (milestone 8), submodules and LFS.)*
8. ✅ **Triggers:** cron scheduler, webhooks, job chaining. *(done: cron schedules with time zones, misfire handling and history, claimed per fire time instead of leader election (D-090); webhooks with HMAC or token auth, filters, payload mapping and a request log (D-091); chain rules with cycle checks and a depth limit (D-092); declared job outputs (D-026); all three as Git resources, in the API, and on the job page; webhook rate limiting (D-093). Deferred: audit logging (milestone 10).)*
9. ✅ **CLI client** (the OpenAPI setup was done in milestone 2, D-056) and the `/api/docs` reference. *(done: `login`/`logout`/`whoami`, project, job, exec, ad-hoc `run`, inventory, node, repo and trigger listings with `-o table|json|yaml`, `--follow` with CI-friendly exit codes (D-094), server-side all-or-nothing `apply` with `--dry-run` and `--diff` (D-095), and the Scalar API reference (D-096). Deferred: commands to create and edit single resources (use `apply` or the API), named contexts.)*
10. ✅ **OIDC, groups (local and OIDC), audit log, retention, S3, GCS and DB log stores.** *(done: OIDC single sign-on (D-097), set on the new Admin → Settings page (D-099), local and OIDC groups with project and admin roles (D-098), the Account page with API tokens, the audit log with retention (D-100), execution retention (D-101), and the db, S3 and GCS log stores with live output, wake-ups, cancels and concurrency limits across server replicas (D-102) are done.)*

## v1.x
- Notifications (Slack, email, webhook).
- HashiCorp Vault secret provider.
- OpenTelemetry tracing.
- Candidate step types (D-046, D-111): worker-local commands, HTTP request steps (`job`, `sync`, and `refresh` server-side action steps shipped in D-111).
- CLI named contexts for multiple servers, and `apply --prune` (D-053).
- Typed cloud credential types (D-049).

## v2
- DAG workflows: fan-out and join, success and failure edges, workflow-level options (D-009).
- Custom dynamic inventory scripts. (Ansible inventory plugins moved into v1, D-029.)
- Approvals and pause steps (a manual gate step).
- Windows targets (D-035): `shell: powershell` steps over OpenSSH, and a native WinRM executor (NTLM/Kerberos/certificate auth) behind the executor interface.
- Possibly an agent executor behind the same interface.
- Organizations / multi-tenancy above projects (D-032 keeps v1 to projects only).
