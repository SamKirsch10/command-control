# Domain Model

## Entity overview

```
Project ─┬─ Inventory ── Node
         ├─ Credential
         ├─ Repository (Git)
         ├─ Job ── Step[], Option[]
         │    ├─ Schedule
         │    ├─ Webhook
         │    └─ ChainRule ──> Job
         ├─ Execution ── StepResult[], NodeResult[], LogStream
         └─ RoleBinding ──> User | Group

Global: User, Group (local or OIDC), ApiToken, Worker, JoinToken, AuditEvent, Settings
```

## Entities

### Project
The top-level namespace and RBAC boundary, and the only tenancy level in v1 (D-032). Every job, inventory, credential and repository belongs to exactly one project.
- `name` (slug, unique), `description`, `created_at`.

### Inventory
A named collection of nodes inside a project.
- `name` (unique per project ignoring case; may contain spaces, D-104), `kind` (`static` | `ansible-file` | `ansible-plugin`), `description`, `host_key_policy` (`tofu` | `strict` | `insecure`), `default_username`, `default_port` (22), `default_credential_id`, `origin` (`repository_id`, `path`, `commit`), `source`, `last_sync_status`.

### KnownHostKey
An SSH host key the system trusts (D-020).
- `hostname`, `port`, `key_type`, `public_key`, `fingerprint`, `origin` (`tofu` | `preloaded`), `first_seen_at`, `accepted_by`.

### Node
A target host.
- `name` (unique within its inventory), `hostname`, `port` (null means the inventory default), `username` (empty means the inventory or credential default), `tags[]`, `attributes{}` (string to string, D-067), `credential_id` (null means the inventory default), `host_key` (pre-loaded public key for the strict policy).

### Credential
A typed secret. Plaintext is never returned by the API.
- `id`, `project_id`, `name` (unique per project, immutable), `type` (see [security.md](security.md#credential-types-d-049)), `description`, `fields{}` (non-secret, plain JSON), `secret_keys[]` (exposed as `secrets_set` in the API), `secret_data` (sealed JSON of all secrets, D-064/D-065). `provider` (`builtin` | `vault` | …) for external secret references comes later.

### Repository
A Git source that holds job YAML, inventory files, playbooks and scripts.
- `name`, `url`, `branch`/`ref`, `credential_ref`, `sync_interval`, `last_synced_commit`, `last_sync_status`.

### Job
A reusable definition of work. See [jobs.md](jobs.md).
- `name`, `description`, `source`, `options[]`, `outputs{}` (D-026), `targets`, `strategy`, `steps[]`, `timeout`, `worker_selector`, `concurrency_policy`, `version`.

### Step
One unit of work within a job, of type `command` | `script` | `ansible` | `job` | `sync` | `refresh` (D-046, D-111). It has a stable `id` (slug) so its outputs can be referenced (D-022).

### Option
A typed input parameter of a job, which the user is prompted for at run time.

### Schedule
A cron expression with a time zone that triggers a job with a set of option values. See [triggers.md](triggers.md#cron-schedules).
- `name`, `description`, `job_id`, `cron`, `timezone`, `options{}` (fixed values), `enabled`, `misfire` (`skip` | `run-once`), `misfire_grace`, `next_fire_at` (null when disabled; the scheduler claims fire times by moving it, D-090), `last_fire_at`, `origin` (repository, path, commit when defined in Git).

### ScheduleEvent
What happened at one fire time: `fire_at`, `status` (`started` | `skipped` | `missed` | `failed`), `execution_id`, `message`.

### Webhook
An inbound HTTP trigger bound to a job, with auth settings and a payload-to-option mapping. See [triggers.md](triggers.md#webhooks).
- `name`, `description`, `job_id`, `token` (the unguessable part of its URL), `auth_type` (`hmac-sha256` | `token`), `auth_header`, `secret` (sealed) or `secret_credential_id` + `secret_key` (a generic credential), `filters[]`, `options{}` (templates over the request), `enabled`, `origin`.

### WebhookDelivery
One request to a webhook: `received_at`, `status` (`accepted` | `filtered` | `skipped` | `rejected` | `failed`), `http_status`, `execution_id`, `message`. The newest 50 are kept per webhook (D-091).

### ChainRule
"When job A ends with status X, run job B." See [triggers.md](triggers.md#job-chaining).
- `name`, `from_job_id`, `to_job_id`, `on` (`succeeded` | `failed` | `any`, D-092), `options{}` (templates over `${parent.*}`), `enabled`, `origin`. Rules form no cycles (TRG-C3). A rule maps onto a workflow edge in v2 (D-009).

### Execution
One run of a job. It is immutable once finished.
- `id` (ULID), `kind` (`job` | `adhoc` | `system`), `job_id` (null for ad-hoc and system executions), `job_snapshot` (definition at run time), `options` (resolved; secret values redacted), `trigger` (`manual` | `schedule` | `webhook` | `chain` | `retry` | `adhoc` | `step`, plus `interval` and `repository-sync` for inventory syncs), `triggered_by` (the user; null when a trigger started it), `triggered_by_name` (the user's or the trigger's name), `trigger_id` (the schedule, webhook or chain rule), `parent_execution_id`, `parent_step`, and `chain_depth` (for chained and step-action runs), `retry_of` (the lost or failed execution this retries, if any), `outputs{}` (declared job outputs once finished, D-026), `status`, `worker_id`, `queued_at`, `started_at`, `finished_at`, `exit_summary`.

### StepResult / NodeResult
The status, timing, exit code and captured outputs (D-022) for each step on each node. These power the per-node result grid in the UI.

### Worker
A registered worker process.
- `id`, `name`, `labels{}` (for example `zone=dmz`), `capabilities` (`ssh`, `ansible-host`, `ansible-container`, container runtime), `capacity` (max concurrent executions), `version`, `last_heartbeat`, `status` (`online` | `offline` | `draining` | `revoked`), `cert_serial`, `cert_expires_at`, `enrolled_via` (join token id).

### JoinToken
- `id`, hashed `secret`, `uses_remaining`, `expires_at`, `pinned_labels{}`, `created_by`.

### User
- `id`, `username` (lowercase, unique), `display_name`, `password_hash` (argon2id PHC; empty means password login is disabled), `is_admin`, `disabled`, `theme` (D-107), `timezone` (D-116), `session_epoch`, `created_at`, `updated_at`, `last_login_at`, `oidc_issuer` and `oidc_subject` (the single sign-on identity, unique together; D-097).

### ApiToken
- `id` (ULID, embedded in the token string), `user_id`, `name` (unique per user), `secret_hash` (SHA-256), `expires_at`, `last_used_at`, `created_at`. Deleted with its user.

### RoleBinding
- `id`, `project_id`, `user_id`, `role` (`project-admin` | `editor` | `operator` | `viewer`), `created_at`. At most one per user per project. Deleted with its project or user.

### Group
A set of users that can hold project roles (D-098). See [security.md](security.md).
- `id`, `name` (unique per source), `source` (`local` | `oidc`), `description`, `is_admin` (members are global admins). Members are users; `oidc` groups' members follow the groups claim at each sign-in.

### GroupRoleBinding
- `id`, `project_id`, `group_id`, `role`. At most one per group per project.

### AuditEvent
`id`, `at`, `actor_id`, `actor_name`, `actor_type` (`user` | `token` | `system` | `worker` | `trigger`), `action` (such as `job.update`), `resource_type`, `resource_name`, `project_id`, `project_name`, `source_ip`, `details` (never secrets). Append-only; deleted only by retention (D-100).

## Glossary

| Term | Meaning |
|------|---------|
| **Execution** | One run of a job (Rundeck "execution", AWX "job") |
| **Job** | Definition of work (Rundeck "job", AWX "job template") |
| **Node** | A target host (AWX "host") |
| **Execution environment** | An OCI image containing Ansible and its dependencies |
| **Lease** | A time-bound claim by a worker on an execution, kept alive by heartbeats |
| **Node-scoped step** | Runs once per target node over SSH |
| **Local-scoped step** | Runs once on the worker (for example `ansible-playbook`, which handles its own fan-out) |
