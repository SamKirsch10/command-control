# Open Questions

Answered questions move into [decisions.md](decisions.md) as a new `D-` entry, and are struck through here with a link.

## Open

| ID | Area | Question | Notes / candidates |
|----|------|----------|--------------------|
| Q-008 | Dispatch | Execution priorities and per-project quotas? | |
| Q-011 | Logs | Live tailing across multiple server replicas? | Owner routing, PG LISTEN/NOTIFY, polling |
| Q-013 | Targets | Windows targets (WinRM / SSH on Windows) ever in scope? | |
| Q-014 | Ansible | Supported ansible-core version range? | Also affects `ansible-inventory --list` output parsing and the default EE image contents |
| Q-017 | Execution | Should `lost` executions be auto-retried for jobs marked idempotent? | |
| Q-018 | UI | Is there a YAML editor in the UI for local jobs, or forms only? | |
| Q-023 | Project | Go module path and image registry? | For example `github.com/<owner>/command-control`, `ghcr.io/<owner>/command-control-ee`. Needed for the default EE (D-028) |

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
| ~~Q-007~~ | Webhook payload mapping | [D-027](decisions.md#d-027-webhook-mapping-extends--resolves-q-007): `${payload.*}` / `${header.*}` / `${query.*}` |
| ~~Q-012~~ | OpenAPI approach | [D-031](decisions.md#d-031-spec-first-openapi-resolves-q-012): spec-first, oapi-codegen |
| ~~Q-015~~ | Tenancy | [D-032](decisions.md#d-032-projects-are-the-only-tenancy-level-resolves-q-015): projects only, local and OIDC groups |
| ~~Q-016~~ | Configuration | [D-030](decisions.md#d-030-configuration-resolves-q-016): YAML < env < flags |
| ~~Q-019~~ | Shell quoting | [D-025](decisions.md#d-025-automatic-shell-quoting-resolves-q-019): auto-quote, `${raw:}` opt-out |
| ~~Q-020~~ | Chained job data | [D-026](decisions.md#d-026-declared-job-outputs-resolves-q-020): declared job outputs |
| ~~Q-021~~ | Inventory plugins | [D-029](decisions.md#d-029-ansible-inventory-plugins-in-v1-resolves-q-021): opt-in `ansible-plugin` kind |
| ~~Q-022~~ | Ansible source | [D-028](decisions.md#d-028-ansible-runtime-auto-and-a-default-ee-resolves-q-022): `auto`, host then default EE |
