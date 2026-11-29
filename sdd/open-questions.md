# Open Questions

Answered questions move into [decisions.md](decisions.md) as a new `D-` entry, and are struck through here with a link.

| ID | Area | Question | Notes / candidates |
|----|------|----------|--------------------|
| Q-001 | Jobs | Templating syntax for options and context in commands? | Go templates `{{ .Options.x }}` vs Rundeck-style `${option.x}`. Go templates are powerful but clash with Ansible's Jinja `{{ }}` in extra-vars |
| Q-002 | Storage | DB access library and migration tool? | sqlc, ent, bun, plain `database/sql`; goose vs golang-migrate |
| Q-003 | Git sync | Can Git-sourced resources be edited in the UI? | Read-only, override until next sync, or commit back |
| Q-004 | Execution | Ad-hoc commands (one-off command against a filter, no job) in v1? | Rundeck "Commands" tab, AWX ad-hoc |
| Q-005 | SSH | Host key verification policy? | Strict known_hosts, TOFU stored in the DB, or a per-inventory setting |
| Q-006 | Ansible | Which container runtimes? | Docker API, Podman API, or shelling out to the `docker`/`podman` CLI |
| Q-007 | Webhooks | Payload-to-option mapping syntax? | JSONPath, gjson paths, Go templates, CEL |
| Q-008 | Dispatch | Execution priorities and per-project quotas? | |
| Q-009 | Chaining | Capture step outputs (key/value) to pass to later steps and chained jobs? | Rundeck "log filters / data capture", AWX `set_stats` |
| Q-010 | Inventory | Parse Ansible inventory natively in Go or via `ansible-inventory --list`? | Native avoids an Ansible dependency on the server but won't support plugins or vars plugins |
| Q-011 | Logs | Live tailing across multiple server replicas? | Owner routing, PG LISTEN/NOTIFY, polling |
| Q-012 | API | OpenAPI spec-first (oapi-codegen) or code-first (generate the spec from handlers)? | |
| Q-013 | Targets | Windows targets (WinRM / SSH on Windows) ever in scope? | |
| Q-014 | Ansible | Supported ansible-core version range? | |
| Q-015 | Tenancy | Is "project" the only tenancy level for v1, or do we need organizations/teams? | Currently: projects only, plus OIDC groups |
| Q-016 | Config | Config file format and precedence? | YAML file < env vars < flags (proposed) |
| Q-017 | Execution | Should `lost` executions be auto-retried for jobs marked idempotent? | |
| Q-018 | UI | Is there a YAML editor in the UI for local jobs, or forms only? | |
