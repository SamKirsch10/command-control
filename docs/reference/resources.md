---
title: Resource YAML
weight: 4
description: Field reference for Job, Inventory, Schedule, Webhook and ChainRule documents.
---

# Resource YAML

Resources in [Git repositories](../guides/git-repositories.md) (and the job editor's YAML
tab) use one envelope:

```yaml
apiVersion: command-control/v1
kind: Job                     # Job | Inventory | Schedule | Webhook | ChainRule
metadata:
  name: Deploy web            # see "Names" below; unique per kind in the project, ignoring case
  project: web                # optional; must be the repository's project if set
  description: Deploy the app # optional
spec: {}                      # the fields for the kind, below
```

Several documents can share a file, separated by `---`. Unknown fields are errors.

### Names

Jobs, inventories, schedules, webhooks and chain rules (and, outside YAML, credentials and
repositories) have names people read: up to 100 letters, digits, spaces and
`. _ - ( ) [ ] : , ' + & @`, starting with a letter or digit, with no space at the end or two
in a row. `Deploy web (prod)` and `nightly-backup` are both fine. `new`, `preview` and
`options` are reserved.

Names are unique per kind in a project **ignoring case**, and found ignoring case too: a
reference to `deploy web (prod)` finds `Deploy web (prod)`. Changing only the case of a name in
a repository (or with `apply`) renames the resource and keeps its history and webhook URL.
Names elsewhere in YAML refer to these names exactly as written, such as
`targets: {inventory: Lab (EU)}` or `from: Deploy web (prod)`. YAML needs quotes around a
name that contains `: `, and, inside `{…}`, one that contains `,`, `[` or `]`:
`metadata: {name: "Backup: db, nightly"}`.

Projects, users, groups, nodes, step IDs and option names stay short identifiers (lowercase
letters, digits and a little punctuation), because they're typed in node filters, templates
such as `${option.version}`, and the CLI's `-p`.

## Job

| Field | Type | Default | Notes |
|-------|------|---------|-------|
| `options` | list of options | | See below. At most 50. |
| `targets.inventory` | string | | Required. An inventory in the project. |
| `targets.filter` | string | all nodes | A [node filter](../guides/node-filters.md). |
| `strategy.parallelism` | int | 1 | Nodes at once (1–1000). |
| `strategy.order` | `step-first` \| `node-first` | `step-first` | |
| `strategy.node_failure` | `stop` \| `continue` | `stop` | |
| `timeout` | duration | none | Whole job; at most 168h. |
| `concurrency` | `allow` \| `skip` \| `queue` | `allow` | When it's already running. |
| `max_concurrent` | int | unlimited | Runs at once. |
| `become`, `become_user` | bool, string | `false`, `root` | Default for steps. |
| `worker_selector` | map | | Worker labels required; `worker: <name>` picks one. |
| `idempotent` | bool | `false` | Required for `retry_lost`. |
| `retry_lost.attempts` | int | | 1–5 automatic retries when the worker is lost. |
| `steps` | list of steps | | Required. At most 100. |
| `outputs` | map of templates | | [Job outputs](../guides/job-chaining.md#job-outputs) for chained jobs. |

**Option:** `name` (required), `type` (`string` \| `int` \| `bool` \| `enum` \| `multi-enum` \|
`secret` \| `node-list` \| `node-filter`, default `string`), `description`, `required`, `default`, `choices`
(enum types), `pattern` (regular expression for `string` and `secret`).

**Step:** exactly one of `command`, `script`, `ansible`, `job`, `sync` or `refresh`, plus:

| Field | Notes |
|-------|-------|
| `id` | Stable id for `${steps.<id>…}`; defaults to a slug of `name`. |
| `name` | Shown in the UI. |
| `timeout` | Duration. |
| `on_error` | `fail` (default), `continue` or `retry`. |
| `retry` | `{attempts, delay}` for `on_error: retry`. |
| `become`, `become_user` | Override the job's. |

| Step type | Fields |
|-----------|--------|
| `command` | A string. |
| `script` | `inline` or `path` (+ `repository`), `interpreter` (default `/bin/sh`), `args` (list). |
| `ansible` | `playbook` (+ `repository`), `runtime` (`auto` \| `host` \| `container`), `image`, `pull` (`missing` \| `always` \| `never`), `extra_vars` (map), `tags`, `skip_tags`, `check`, `diff`, `verbosity` (0–4), `vault_credentials` (list), `registry_credential`. |
| `job` | `name` (a job in the project), `options` (map of values or templates; no `${node.…}`). Outputs: the job's outputs. |
| `sync` | `repository` (leave out for the job's own repository). Output: `commit`. |
| `refresh` | `inventory` (an Ansible inventory). |

`repository` may be left out in a job defined in that repository.

## Inventory

| Field | Default | Notes |
|-------|---------|-------|
| `kind` | `static` | `static`, `ansible-file` or `ansible-plugin`. |
| `host_key_policy` | `tofu` | `tofu`, `strict` or `insecure`. |
| `default_username`, `default_port`, `default_credential` | `22` for the port | Defaults for nodes. The default port is for command and script steps; Ansible steps use Ansible's own port settings unless a node sets its own port. |
| `nodes` | | Static only: `name`, `hostname`, `port`, `username`, `tags`, `attributes`, `credential`, `host_key`. |
| `repository`, `path` | | `ansible-file`: the inventory file or directory. `ansible-plugin`: a plugin config file (instead of `config`). |
| `plugin` | | `ansible-plugin`: the fully qualified plugin name. |
| `config` | | `ansible-plugin`: the plugin's settings, inline. |
| `refresh_interval` | `15m` | `ansible-plugin`: 1m–24h. |
| `credentials` | | `ansible-plugin`: generic credentials exported as environment variables. |
| `vault_credentials` | | `ansible-vault` credentials for vaulted variables. |
| `runtime`, `image`, `pull`, `worker_selector` | `auto`, `missing` | Where the sync runs, as for Ansible steps. |

## Schedule

| Field | Default | Notes |
|-------|---------|-------|
| `job` | | Required. |
| `cron` | | Required. Five fields or `@hourly`-style; see [Schedules](../guides/schedules.md). |
| `timezone` | `UTC` | IANA time zone. |
| `options` | | Fixed values (no templates, no secret options). |
| `enabled` | `true` | |
| `misfire` | `skip` | `skip` or `run-once`. |
| `misfire_grace` | `1h` | 1m–168h. |

## Webhook

| Field | Default | Notes |
|-------|---------|-------|
| `job` | | Required. |
| `auth.type` | `hmac-sha256` | `hmac-sha256` or `token`. |
| `auth.header` | `X-Hub-Signature-256` / `Authorization` | Header carrying the signature or token. |
| `auth.credential` | | A generic credential with the secret. **Required in Git.** |
| `auth.key` | | Which of the credential's secrets, if it has several. |
| `filters` | | List of `{value, equals \| not_equals \| matches \| exists}`; at most 20. |
| `options` | | Values or templates over `${payload.…}`, `${header.…}`, `${query.…}`. |
| `enabled` | `true` | |

## ChainRule

| Field | Default | Notes |
|-------|---------|-------|
| `from` | | Required. The job whose finish fires the rule. |
| `to` | | Required. The job it runs. |
| `on` | `succeeded` | `succeeded`, `failed` or `any`. |
| `options` | | Values or templates over `${parent.…}`. |
| `enabled` | `true` | |
