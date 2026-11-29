# Open Questions

Answered questions move into [decisions.md](decisions.md) as a new `D-` entry, and are struck through here with a link.

## Open

All questions raised so far have been answered. New questions get the next ID (`Q-024` onward).

## Review backlog: proposed defaults

R-01 to R-11 have been reviewed and are recorded as D-041 to D-055. Smaller defaults that are still marked *(proposed)* inline are intentionally left to be settled during implementation. They include ULID ids, argon2id, the token TTL and certificate lifetime, the EE image contents, the inventory plugin refresh interval, the `su` PTY handling, and the late-result annotation. Anything that turns out to matter gets a `Q-` entry.

| ID | Theme | Resolution |
|----|-------|------------|
| ~~R-01~~ | RBAC | [D-041](decisions.md#d-041-five-fixed-rbac-roles-review-r-01) |
| ~~R-02~~ | Execution model | [D-042](decisions.md#d-042-step-first-by-default-node-first-optional-review-r-02), [D-043](decisions.md#d-043-node-failure-stop-or-continue-review-r-02) |
| ~~R-03~~ | Job format | [D-045](decisions.md#d-045-kubernetes-style-resource-envelope-review-r-03), [D-046](decisions.md#d-046-three-step-types-in-v1-review-r-03), [D-047](decisions.md#d-047-option-types-review-r-03) |
| ~~R-04~~ | Node filters | [D-044](decisions.md#d-044-boolean-node-filter-dsl-review-r-04) |
| ~~R-05~~ | Credentials | [D-048](decisions.md#d-048-become-on-the-credential-with-job-and-step-overrides-review-r-05), [D-049](decisions.md#d-049-credential-types-review-r-05) |
| ~~R-06~~ | Scheduling | [D-050](decisions.md#d-050-schedule-misfire-policy-review-r-06) |
| ~~R-07~~ | Git sync | [D-051](decisions.md#d-051-git-resource-directory-and-push-webhook-sync-review-r-07) |
| ~~R-08~~ | Worker resilience | [D-052](decisions.md#d-052-workers-keep-running-when-disconnected-review-r-08) |
| ~~R-09~~ | CLI and API | [D-053](decisions.md#d-053-cli-and-api-conventions-review-r-09) |
| ~~R-10~~ | Performance | [D-054](decisions.md#d-054-performance-targets-are-release-gates-review-r-10) |
| ~~R-11~~ | Layout | [D-055](decisions.md#d-055-package-layout-review-r-11) |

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
| ~~Q-008~~ | Priorities and quotas | [D-033](decisions.md#d-033-concurrency-limits-no-priorities-resolves-q-008): `max_concurrent` per project and per job |
| ~~Q-011~~ | HA live tailing | [D-034](decisions.md#d-034-postgres-listennotify-for-ha-live-tailing-resolves-q-011): LISTEN/NOTIFY |
| ~~Q-013~~ | Windows targets | [D-035](decisions.md#d-035-windows-targets-in-v2-both-openssh-and-winrm-resolves-q-013): v2, OpenSSH and WinRM |
| ~~Q-014~~ | Ansible versions | [D-036](decisions.md#d-036-support-upstream-maintained-ansible-core-versions-resolves-q-014): upstream-maintained |
| ~~Q-017~~ | Lost retry | [D-037](decisions.md#d-037-opt-in-retry-for-lost-executions-resolves-q-017): opt-in per job |
| ~~Q-018~~ | Job editor | [D-038](decisions.md#d-038-forms-plus-a-yaml-tab-resolves-q-018): forms plus YAML tab |
| ~~Q-023~~ | Hosting | [D-039](decisions.md#d-039-hosting-resolves-q-023): GitHub + GHCR under `samkirsch10` |
