# External Interfaces (D-015)

## REST API

- API-1: Base path `/api/v1`. JSON in and out. Breaking changes require `/api/v2`.
- API-2: The API is **spec-first** (D-031). `api/openapi.yaml` (OpenAPI 3.0.x, hand-written) is the source of truth.
  - `oapi-codegen` generates the server interfaces (strict server, `net/http` with Go 1.22+ `ServeMux` routing), the request and response types, and a Go **client** that the CLI uses.
  - Generated code is committed. CI fails if regenerating produces a diff.
  - The spec is served at `/api/v1/openapi.yaml` and `/api/v1/openapi.json`, plus an interactive API reference at `/api/docs` (D-053): Scalar, vendored as a pre-built static bundle with no build step (D-096).
  - The web UI does **not** call the REST API over HTTP. UI handlers and API handlers share the same internal service layer.
- API-3: Auth uses a bearer API token or the session cookie (for the UI).
- API-4: Resources are project-scoped: `/api/v1/projects/{project}/jobs/{job}` and so on.
- API-5: Large top-level/history lists (`users`, `projects`, `executions`, `audit`) use cursor pagination (`cursor`, `limit`, `next_cursor`); project-scoped definition lists return `{items}`. Filtering is supported on nodes (`?filter=`), executions (`?job=&status=`), and audit events (`?actor=&action=&project=&resource=`). Sorting is server-defined per resource.
- API-6: Errors use one simple JSON envelope (D-053), with the HTTP status carrying the class:
  ```json
  {"error": {"code": "validation_failed", "message": "job spec is invalid",
             "details": [{"field": "spec.steps[0].command", "message": "required"}]}}
  ```
  `code` is a stable, documented machine-readable string. The envelope is defined once in the OpenAPI spec.
- API-7: Live output is available at `GET /api/v1/projects/{project}/executions/{id}/output/stream` (SSE, project-scoped like everything else, D-079). It sends `output` events (with the `seq` as the event ID, so `Last-Event-ID` resumes), `progress` and `status` events, and ends when the execution finishes.
- API-8: Ad-hoc commands: `POST /api/v1/projects/{project}/adhoc` with `{inventory, filter, command, parallelism, timeout, become}` returns an execution (D-021; per-run credential override is deferred per D-078).
- API-9: Git-sourced resources reject `PUT`/`PATCH`/`DELETE` with `409 Conflict` (`read_only`), naming the source repo and file in the error message (D-018); `POST /projects/{project}/apply` rejects Git-sourced resources with `400 Bad Request` (`validation_failed`).

Implemented through milestones 2–10: `/projects/{p}/jobs[/{j}]`, `…/jobs/{j}/run`, `/projects/{p}/adhoc`, `/projects/{p}/executions[/{id}]` with `/cancel`, `/retry` (ad-hoc), `/output` and `/output/stream`, `/projects/{p}/host-keys`, `/workers` (list, `/{w}/revoke`, delete) and `/worker-tokens` (list, create, revoke), `/projects/{p}/repositories[/{r}]` (CRUD, `/sync`, `/syncs`, `/webhook-secret`), `/jobs/{j}/detach`, `/inventories/{i}/detach` and `/refresh`, the push webhook `/repositories/{id}/sync-hook` (signature-authenticated, outside the generated API), `/projects/{p}/schedules[/{s}]` (CRUD, `/events`, `/detach`), `/projects/{p}/webhooks[/{w}]` (CRUD, `/deliveries`, `/secret`, `/detach`), `/projects/{p}/chain-rules[/{r}]` (CRUD, `/detach`), job webhooks at `/hooks/{token}` (secret-authenticated, outside the generated API), `/projects/{p}/apply` (D-095), `/projects/{p}/export` (D-112), the API reference at `/api/docs`, plus `/credential-types`, `/projects/{p}/credentials[/{c}]`, `/projects/{p}/inventories[/{i}]`, `/projects/{p}/inventories/{i}/nodes[/{n}]` (with `?filter=`), plus `/me` (`PATCH` for preferences such as `theme`, D-107, and `timezone`, D-116; plus `/me/password`, `/me/revoke-sessions`, `/me/tokens`), `/users` (CRUD, `/password`, `/revoke-sessions`), `/projects` (CRUD), `/projects/{project}/role-bindings[/{username}]` and `/projects/{project}/group-role-bindings[/{group}]`, `/groups[/{group}]` (CRUD, `/members/{username}`), `/settings/sso` (and `/settings/sso/test`), `/settings/audit`, `/settings/retention`, `/audit`, and `/me` with groups and the effective admin role. Paginated lists (`users`, `projects`, `executions`, `audit`) return `{items, next_cursor}`; project definition lists return `{items}`. The error envelope (API-6) is implemented. The UI has login, sign-out, the home page, the project pages (a sidebar on every page inside a project: Jobs with recent executions, Executions, Inventories, Repositories, Credentials, Host keys, Members), the inventory page with a live node filter, CRUD forms for inventories, nodes and credentials, the job editor (forms + YAML tab, including **Download** for Git-defined jobs, D-113, and `job`/`sync`/`refresh` steps, D-111), the run form, the live execution view (status grid, outputs, streaming log with node filter (UI-4, UI-5), cancel, run again, raw and plain downloads (UI-6)), the executions list, the ad-hoc "Run command" form, Admin → Workers (workers with status, labels, capabilities and load; join tokens; revoke and delete), repository pages (settings, webhook, sync now, sync history with changes and errors), read-only banners with detach on Git-defined jobs and inventories, and Ansible inventories (source, last sync, refresh now) in the inventory form and page. Milestone 8 added a Triggers section on the job page (schedules with next runs, webhooks, chains before and after the job, with pause and resume), schedule pages (upcoming runs, history) and forms with a live preview of fire times, webhook pages (URL, secret shown once, filters, mapping, recent requests, a curl example) and forms, chain rule forms with the parent's outputs and options listed, and on the execution page the trigger that started it, job outputs and chained runs. Milestone 10 added single sign-on on the sign-in page (`/auth/oidc/login`, `/auth/oidc/callback`), the Account page (`/account`: profile, groups, appearance (System, Light or Dark, D-107), time zone (D-116), API tokens, password, sign out everywhere), Admin → Users & groups (`/admin/users`, `/admin/users/{id}`, `/admin/groups/{id}`: accounts, global admins, disabling, passwords, local and single sign-on groups, admin groups, D-110), Admin → Settings (`/admin/settings`: single sign-on with a connection test, execution and audit retention), Admin → Audit log (`/admin/audit`, filterable) and the project's Members page, where project admins add people and groups, change their roles and remove them (D-103).

Main resource groups: `projects`, `inventories`, `nodes`, `host-keys`, `credentials`, `repositories`, `jobs`, `executions`, `schedules`, `webhooks`, `workers`, `users`, `groups`, `tokens`, `role-bindings`, `audit`.

## CLI

The same binary acts as a client. It targets one server at a time (D-053): `command-control login <url>` stores the server URL and token in `~/.config/command-control/cli.yaml`. `COMMAND_CONTROL_SERVER` / `COMMAND_CONTROL_TOKEN` and the `--server` / `--token` flags override it. Named multi-server contexts are not in v1.

```
command-control login https://command-control.example.com
command-control job list -p web
command-control job run -p web restart-service --opt service=nginx --follow
command-control exec list -p web --status failed
command-control exec logs <id> --follow
command-control exec cancel <id>
command-control run -p web -i production --filter 'tags:web' -- uptime   # ad-hoc (D-021)
command-control node list -p web -i production --filter 'tags:web'
command-control repo sync -p web infra-playbooks
command-control export -p web > backup.yaml
command-control apply -f ./resources/ --dry-run --diff   # kubectl-style apply (D-053)
command-control worker token create|list|revoke   # join tokens for new workers (direct database access, D-084)
```

*Implemented in milestone 9+ (D-094):* the commands above plus `logout`, `whoami`, `project list|use`, `job get`, `exec get|retry`, `inventory list`, `repo list`, `repo sync --adopt`, `schedule list`, `webhook list`, `chain-rule list` and `audit list` (admins). `login` asks for a username and password and creates an API token for the machine (`--token-stdin` stores one you made). A default project (`project use`) saves typing `-p`. `exec logs <id>` needs the project too (`-p` or the default). Creating and editing single resources is done with `apply` or the API.

- CLI-1: Every listing has `-o json|yaml|table` output.
- CLI-2: `run --follow` exits with a non-zero code if the execution failed, so it is usable in CI: 0 when it succeeded, 2 when it finished any other way, 130 when following was interrupted (the execution goes on), 1 for errors of the command itself.
- CLI-3: `apply -f <file|dir>` creates or updates **local** resources from D-045 YAML. `--dry-run` validates only, and `--diff` shows what would change. Applying a resource whose existing copy is Git-sourced fails (D-018). `apply` never deletes. Pruning is deferred. It runs on the server, all or nothing (D-095); unchanged resources aren't rewritten.

## Web UI (D-006)

Go `html/template` plus htmx, with SSE for live updates and assets embedded through `go:embed`.

Core screens for v1:
1. **Home / Projects:** the Projects list with the user's role in each project. *(A global dashboard with running executions, recent failures and worker health is deferred.)*
2. **Project home:** the Jobs list and recent executions, with sidebar navigation to Executions, Inventories, Repositories, Credentials, Host keys and Members (D-103).
3. **Jobs:** list, detail, run form (generated from options), and the editor for local jobs: **forms plus a YAML tab** (D-038). Both tabs edit the same definition and pass through the same validation. Switching tabs round-trips the data, and unknown YAML fields are a validation error, never silently dropped. The YAML tab uses CodeMirror 5 (vendored as a pre-built static asset under `internal/ui/static/` with no Node build step, D-069) with syntax highlighting and inline validation errors. Git-sourced jobs are read-only in the DB with a banner linking to the repository and a Detach button, and open in the editor with **Download** (D-113).
4. **Execution view:** live log with node filter, a per-node by per-step status grid, a captured-outputs panel (D-022), cancel and re-run buttons, metadata.
4a. **Run command (ad-hoc):** pick an inventory, filter (with live node preview), command, parallelism, timeout and become. ("Run again" and "Retry failed nodes" are on the execution page, D-080.)
5. **Executions history:** filterable by `job` and `status`.
6. **Inventory:** nodes with tags and attributes, a filter preview, inventory sync status (for Ansible inventories), and host key management on the project's **Host keys** page with a **Forget** action (D-076).
7. **Credentials:** metadata only, with write-only secret fields.
8. **Repositories:** sync status and history.
9. **Schedules and webhooks:** on the job page, with their own pages (implemented in milestone 8).
10. **Admin:** Users & groups (`/admin/users`, D-110), Workers, Settings (single sign-on, execution and audit retention; D-099, D-101) and the Audit log (D-100).

- UI-1: Pages MUST work at reasonable mobile widths (read-only usage at least).
- UI-2: Dark, light, and system themes (D-107).
- UI-3: Log view provides **Raw** and **Plain** text downloads (`UI-6`) for large outputs; virtualized/paginated live DOM rendering is not yet implemented.
- UI-4: The execution view's **node filter** is a combo box: a text box with its own list of the execution's nodes, as wide as the box. Typing narrows the list and the log to nodes whose names contain the text, and picking a node shows only that node. Lines that belong to no node (headers, system messages) always show. Nodes are added as their output arrives, because the page can open before the worker has resolved the targets.
- UI-5: Log lines from command and script steps carry a node-name prefix, since several nodes' output interleaves. Lines from Ansible steps don't, because Ansible names the host itself (`ok: [web-01]`). They are still tagged for the node filter (see the Ansible runner in [execution.md](execution.md#ansible-runner-d-005)).
- UI-6: Raw output is `…/executions/{id}/output.txt`, one line per output line: `<RFC 3339 time> <text>`. It never includes node names (use the execution view's node filter to separate nodes). Blank lines carry only the time, and messages from command-control itself are marked `[command-control]`. `?timestamps=0` drops the times (`0`, `false`, `no` and `off` all work). The execution view links **Raw** (with times) and **Plain** (`?timestamps=0`, the output exactly as the commands printed it).

## Metrics and health

- OBS-1: Prometheus `/metrics` on server and worker, including `command_control_build_info`, `command_control_executions_started_total`, `command_control_executions_total{status}`, `command_control_execution_duration_seconds`, and `command_control_queue_depth` *(additional metrics such as `workers_connected`, `step_duration_seconds`, and `git_sync_failures_total` are planned/implemented separately)*.
- OBS-2: `/healthz` (liveness) and `/readyz` (DB reachable, migrations applied).
- OBS-3: Structured JSON logs via `log/slog`.
- OpenTelemetry tracing is not committed for v1 *(proposed: v1.x)*.

## Deferred
- Notifications (Slack, email, generic webhook on start, success or failure). Planned for v1.x or v2.
