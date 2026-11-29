# Open Questions

Answered questions move into [decisions.md](decisions.md) as a new `D-` entry, and are struck through here with a link.

## Open

| ID | Area | Question | Notes / candidates |
|----|------|----------|--------------------|
| Q-007 | Webhooks | Payload-to-option mapping syntax? | Extend `${...}` with a `${payload.<json.path>}` / `${header.X}` namespace (consistent with D-017), gjson paths, CEL |
| Q-008 | Dispatch | Execution priorities and per-project quotas? | |
| Q-011 | Logs | Live tailing across multiple server replicas? | Owner routing, PG LISTEN/NOTIFY, polling |
| Q-012 | API | OpenAPI spec-first (oapi-codegen) or code-first (generate the spec from handlers)? | |
| Q-013 | Targets | Windows targets (WinRM / SSH on Windows) ever in scope? | |
| Q-014 | Ansible | Supported ansible-core version range? | Also affects `ansible-inventory --list` output parsing |
| Q-015 | Tenancy | Is "project" the only tenancy level for v1, or do we need organizations/teams? | Currently: projects only, plus OIDC groups |
| Q-016 | Config | Config file format and precedence? | YAML file < env vars < flags (proposed) |
| Q-017 | Execution | Should `lost` executions be auto-retried for jobs marked idempotent? | |
| Q-018 | UI | Is there a YAML editor in the UI for local jobs, or forms only? | |
| Q-019 | Templating | Should `${option.x}` values be automatically shell-quoted when substituted into `command` steps? What happens to unresolvable references at run time (fail or empty)? | Auto-quoting prevents injection from option values, but breaks intentional uses such as passing flags. Possible approach: quote by default, with an opt-out `${raw:option.x}` |
| Q-020 | Execution | Should a job also be able to declare job-level `outputs:` (a public interface for chaining), or can chained jobs reach into any `parent.steps.*`? | Declared outputs decouple jobs from each other's internal step ids |
| Q-021 | Inventory | Since `ansible-inventory` runs for real (D-024), should v1 officially allow inventory *plugin* configs (aws_ec2, etc.)? | Nearly free to support. It would pull part of "dynamic inventory" forward from v2. Needs a refresh schedule and cloud credentials |
| Q-022 | Workers | In standalone mode, should Ansible-file inventories and Ansible steps require Ansible on the host, or default to a bundled/default execution environment image? | Affects the out-of-box experience |

## Resolved

| ID | Question | Resolution |
|----|----------|------------|
| ~~Q-001~~ | Templating syntax | [D-017](decisions.md#d-017--templating-resolves-q-001): `${namespace.key}` |
| ~~Q-002~~ | DB library and migrations | [D-019](decisions.md#d-019-sqlc--goose-resolves-q-002): sqlc + goose |
| ~~Q-003~~ | Editing Git-sourced resources | [D-018](decisions.md#d-018-git-sourced-resources-are-read-only-resolves-q-003): read-only |
| ~~Q-004~~ | Ad-hoc commands in v1 | [D-021](decisions.md#d-021-ad-hoc-commands-in-v1-resolves-q-004): yes |
| ~~Q-005~~ | SSH host key policy | [D-020](decisions.md#d-020-tofu-host-keys-with-per-inventory-policy-resolves-q-005): TOFU + per-inventory |
| ~~Q-006~~ | Container runtime integration | [D-023](decisions.md#d-023-container-cli-shell-out-resolves-q-006): shell out to CLI |
| ~~Q-009~~ | Step output capture | [D-022](decisions.md#d-022-step-outputs-through-marker-lines-resolves-q-009): `::set-output` marker lines |
| ~~Q-010~~ | Ansible inventory parsing | [D-024](decisions.md#d-024-ansible-inventory-on-a-worker-resolves-q-010): `ansible-inventory --list` on a worker |
