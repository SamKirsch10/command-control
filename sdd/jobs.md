# Jobs

A **job** is a reusable, parameterized definition of work. In v1 it is an ordered list of steps (D-009).

## Requirements

- JOB-1: A job MUST be creatable through the UI, the REST API, or YAML in a synced Git repository (D-004).
- JOB-2: A job MUST define one or more steps executed in order.
- JOB-3: A job MAY declare typed options that are validated before an execution is queued.
- JOB-4: A job MUST define its targets (inventory plus node filter).
- JOB-5: Each execution MUST store a snapshot of the job definition it ran with.
- JOB-6: Job definitions MUST be versioned. Every change increments `version`. *(Prior version history is deferred.)*
- JOB-7: Jobs sourced from Git are read-only through the UI and API. Changes happen only in the repository (D-018).

## Ad-hoc commands (D-021)

An ad-hoc command is a one-off command run against a node filter without a saved job.
- ADH-1: Internally, an ad-hoc run becomes an execution of an ephemeral single-step `command` job. It uses the same dispatch, logging, history and result grid as any other execution, with `kind: adhoc`.
- ADH-2: Inputs: project, inventory, node filter, command, parallelism, timeout, become. No options or templating beyond the `node.*` namespace; per-run credential overrides are deferred (D-078).
- ADH-3: Running ad-hoc commands requires the `adhoc:run` permission, which is separate from `job:run` (see [security.md](security.md)).
- ADH-4: Saving an ad-hoc execution as a new job is deferred *(proposed; "Run again" pre-fills the ad-hoc form)*.
- ADH-5: A finished ad-hoc execution can be **retried** (D-080): on all of its original targets, or only on the nodes that failed (its filter becomes `node-a || node-b`). The retry links back with `retry_of` and has the trigger `retry`. **Run again** opens the Run command form pre-filled from it.

## Implementation status

Implemented: the spec format, validation with path-style errors (`spec.steps[1].command`), `command`, `script` (inline and repo `script.path`), `ansible` (repo or worker path, D-081), and server-side action steps (`job`, `sync`, `refresh`, D-111), options (all D-047/D-115 types), step outputs (D-022), templating (D-017, D-071), become (D-048: `sudo`, plus passwordless `doas`; `su` is rejected at run time), both strategies and failure policies (D-042, D-043), retries and timeouts, the `allow`/`skip`/`queue` concurrency policies and job-level `max_concurrent` (D-033), job versioning (the version increments on every change; history of old versions isn't kept), ad-hoc commands (D-078), job `outputs` and chaining (D-026, [triggers.md](triggers.md#job-chaining)), and the forms + YAML editor (D-038, D-069, D-113). Not yet: project-level `max_concurrent` on `main`.

## Step types (D-046, D-111)

v1 has six step types (`command`, `script`, `ansible`, plus the three server-side action steps `job`, `sync`, and `refresh` added in D-111):

| Type | Scope | Description |
|------|-------|-------------|
| `command` | node | An inline shell command run over SSH on each target node |
| `script` | node | A script (inline, or a path in a repo) uploaded to each node and run with an interpreter |
| `ansible` | local | `ansible-playbook` run on the worker against the target nodes (D-005) |
| `job` | server | Runs another job in the project and waits for it (D-111) |
| `sync` | server | Syncs a repository and updates the execution's commit pins for later steps (D-111) |
| `refresh` | server | Refreshes an Ansible inventory and waits for it (D-111) |

Deferred: worker-local commands, HTTP request steps, and approval or pause steps (see [roadmap.md](roadmap.md)).

### Privilege escalation (D-048)

- BEC-1: The credential carries `become_method` (`sudo` | `su` | `doas`) and an optional `become_password`.
- BEC-2: A job (as a default) or a step (as an override) sets `become: true|false` (default `false`) and `become_user` (default `root`).
- BEC-3: For `command` and `script` steps the worker wraps the command, for example `sudo -S -p '' -u <user> -- sh -c '<cmd>'`, with the password written to stdin and never put on the command line. `su` is rejected at run time (needs a PTY), and `doas` works passwordless only.
- BEC-4: For `ansible` steps, `become` maps to `--become --become-user`. The credential's become method and password become the `ansible_become_method` and `ansible_become_password` host variables in the generated inventory, a 0600 file in the workspace.
- BEC-5: The become password is part of the masked-secret set (SEC-H1).

```yaml
steps:
  - id: restart
    command: systemctl restart nginx
    become: true
    become_user: root
```

## Options

| Field | Notes |
|-------|-------|
| `name` | Identifier used in templates |
| `type` | `string`, `int`, `bool`, `enum`, `multi-enum`, `secret`, `node-list` (D-047), `node-filter` (D-115) |
| `required`, `default` | |
| `choices` | For `enum` and `multi-enum` |
| `pattern` | Regex validation for strings |
| `description` | Shown in the run form |

`secret` options are never persisted in plaintext, are masked in logs, and are redacted from the stored execution options.

**`node-list` options (D-047):**
- The run form shows a multi-select of the nodes matched by the job's `targets` (with a search box).
- The selected nodes **narrow** the execution's targets (the intersection with the target filter). They can never widen them.
- At most one `node-list` option is allowed per job. An empty selection with `required: false` means "all matched nodes".
- Non-UI triggers (API, CLI, schedule, webhook, chain) pass node names as a list or a comma-separated string. Unknown names are a validation error.
- In templates, `${option.<name>}` gives the comma-joined node names.

**`node-filter` options (D-115):**
- The value is a node filter expression, ANDed with `targets.filter` (and with any other `node-filter` options): it narrows the targets and never widens them. A `node-list` then narrows what's left.
- Empty means "all matched nodes". It may have a `default`, and a job may have several.
- Invalid expressions, and values that leave the run without nodes, are validation errors on the option.
- The run form previews the nodes the run would target as the filter is typed.
- For Ansible steps this acts as a run-time `--limit`: the generated inventory only has the narrowed nodes.

## Targeting and strategy

- `targets.inventory`: the inventory name in the same project.
- `targets.filter`: a node filter expression (see [inventory.md](inventory.md#node-filters)).
- `strategy.parallelism`: the maximum number of nodes running a node-scoped step at once (1 means sequential).
- `strategy.order` (D-042): `step-first` (default) or `node-first`.
  - `step-first`: step 1 runs on all target nodes (up to `parallelism` at a time). Once it has finished everywhere, step 2 starts. This is how Ansible's `linear` strategy behaves.
  - `node-first`: each node runs the whole step list on its own, with up to `parallelism` nodes in flight at once. This suits rolling restarts (`parallelism: 1`).
  - An `ansible` step in a `node-first` job runs once per node, with an inventory of just that node. In `step-first` it runs once for all remaining nodes, and Ansible's own forks (`-f`, from `parallelism`) parallelize it. Per-node results come from the play recap, so later steps continue only on the nodes that succeeded, as with command steps.
- `strategy.node_failure` (D-043): `stop` (default) or `continue`.
  - `stop`: on the first node failure no new node work starts, in-flight node work finishes, and the execution is `failed`.
  - `continue`: failed nodes are excluded from later steps (in step-first) or skip their remaining steps (in node-first). The remaining nodes carry on, and the execution ends `failed` if any node failed.
  - There is no percentage threshold in v1.

## Error handling per step

- `on_error`: `fail` (default) | `continue` | `retry`.
- `retry.attempts`, `retry.delay`.
- `timeout` for each step, plus an overall job `timeout`.

## Concurrency policy

What happens when a job is triggered while a previous execution is still running:
`allow` (default) | `skip` | `queue`.

- `max_concurrent` (job-level, optional): the maximum number of executions of this job running at once, with any extra waiting in the queue. (`concurrency: queue` is equivalent to `max_concurrent: 1`, and `skip` drops the new trigger instead of queueing it. Project-level `max_concurrent` from D-033 is not yet implemented on `main`.)

## Lost-execution retry (D-037)

```yaml
spec:
  idempotent: true
  retry_lost:
    attempts: 2       # re-queue up to 2 times if the worker dies mid-run
```

- RTY-1: Default: no automatic retry. A `lost` execution stays `lost`, and the UI offers a manual "retry" button (`trigger: retry`).
- RTY-2: `retry_lost` is only accepted when `idempotent: true` is also set, as an explicit acknowledgement.
- RTY-3: The retry is a **new** execution with `retry_of: <lost-id>`, trigger `retry_lost`, the same options (secret values re-sealed for it) and the same job snapshot. For its first 30s it goes to the worker that lost it only if no other connected worker could run it.
- RTY-4: `retry_lost.attempts` is 1 to 5 and counts the chain of automatic retries.

## Templating (D-017)

Commands, script arguments, Ansible extra-vars and chained-job option mappings can reference values using Rundeck-style `${namespace.path}` substitution. It is plain substitution with no logic, loops or functions.

| Reference | Value |
|-----------|-------|
| `${option.<name>}` | Option value (`multi-enum` values are joined with `,`) |
| `${job.name}`, `${job.project}` | Job metadata |
| `${execution.id}`, `${execution.trigger}`, `${execution.user}` | Execution metadata |
| `${node.name}`, `${node.hostname}`, `${node.port}`, `${node.username}` | Current node (node-scoped steps only) |
| `${node.tags}` | Comma-joined tags |
| `${node.attr.<key>}` | Node attribute |
| `${steps.<step-id>.outputs.<key>}` | Captured step output (see [Step outputs](#step-outputs-d-022)) |
| `${parent.option.<name>}`, `${parent.execution.*}`, `${parent.outputs.<key>}` | In chained jobs: the parent's options, metadata and **declared** job outputs (D-026) |
| `${payload.<path>}`, `${header.<Name>}`, `${query.<name>}` | In webhook option mappings only (D-027) |
| `${raw:<ref>}` | Any of the above, inserted **without** shell quoting (D-025) |

Rules:
- TPL-1: Only the known namespaces above are substituted. Any other `${...}`, such as shell `${HOME}`, passes through untouched, so ordinary shell syntax keeps working.
- TPL-2: `$${option.x}` escapes to the literal text `${option.x}`.
- TPL-3: A reference to an undefined option or step is a validation error at save or sync time. A reference that can't be resolved at run time (for example a missing node attribute) **fails the step** (D-025).
- TPL-4: There is no clash with Ansible: Jinja `{{ }}` in playbooks and extra-vars is never touched.

### Shell quoting (D-025)

- TPL-5: In every field a shell interprets (`command` steps, ad-hoc commands), substituted values are **quoted for where they appear** (D-071): outside quotes as one POSIX single-quoted word; inside `"…"` with `\` `"` `$` and backtick escaped; inside `'…'` with each `'` closed and reopened. So `echo ${option.x}`, `echo "hi ${option.x}"` and `echo 'hi ${option.x}'` are all safe and print the value. Script `args` are separate words: each argument is expanded unquoted and then quoted as a whole.
- TPL-6: *(Superseded by D-071.)* Wrapping a reference in quotes is fine; there is no quoting gotcha to lint for.
- TPL-7: `${raw:option.flags}` inserts the value verbatim, for cases such as passing a set of CLI flags. *(Save/sync warnings and a "uses raw substitution" UI badge are planned; not yet implemented.)*
- TPL-8: Fields that no shell interprets are never quoted: Ansible `extra_vars` (passed as a JSON file through `-e @file`), chained-job option mappings, job `outputs`, and webhook mappings. Values that end up in options are quoted again later, wherever they're used in a command.
- TPL-9: The `COMMAND_CONTROL_OPTION_*` env var export (below) is also generated with proper quoting.

Options are also exported to node-scoped command and script steps as environment variables `COMMAND_CONTROL_OPTION_<NAME>`. They are set by prefixing the remote command, not through SSH `SetEnv`, because servers usually reject that. Scripts can then use `"$COMMAND_CONTROL_OPTION_SERVICE"` without any substitution.

## Step outputs (D-022)

Steps can publish key/value outputs for later steps and for chained jobs.

- OUT-1: A step publishes an output by printing a marker line to stdout:
  ```
  ::set-output version=1.4.2
  ```
  Multi-line values use a heredoc form:
  ```
  ::set-output changelog<<EOF
  line one
  line two
  EOF
  ```
- OUT-2: Marker lines are parsed by the worker and removed from the displayed log. Captured values are shown in the execution's outputs panel.
- OUT-3: Steps that are referenced need a stable `id` (a slug). It defaults to the slugified `name`, and an explicit `id` is recommended.
- OUT-4: Node-scoped steps capture outputs per node:
  - In a later node-scoped step, `${steps.X.outputs.k}` resolves to the value from the **same node**.
  - In an `ansible` step (`extra_vars`) or in job `outputs`, it resolves when step X ran on one node or when every node produced the same value (used by `job`/`sync`/`refresh` steps, D-111). Otherwise the explicit form `${steps.X.nodes.<node>.outputs.k}` is required.
- OUT-5: In Ansible steps, `set_stats` data (from the callback plugin) becomes that step's outputs: aggregated data for every node, and `per_host` data for its own node. Non-string values are JSON-encoded.
- OUT-6: Limits: keys match `[A-Za-z_][A-Za-z0-9_]*`, values are at most 64 KiB, and there are at most 100 keys per step per node. Secret masking applies to outputs too.
- OUT-7: Outputs are stored with the execution, so they are visible in history.

### Job outputs (D-026)

Step outputs are internal to a job. A job exposes values to chained jobs only through declared **job outputs**, its public interface.

```yaml
spec:
  outputs:
    version: ${steps.version.outputs.version}
    deployed_to: ${option.env}
```

- OUT-8: Job outputs are evaluated when the execution finishes (whatever its status), from the steps that actually ran.
- OUT-9: An output that can't be resolved (for example because its step was skipped) is **absent** and recorded as a warning on the execution. A chain mapping that references an absent output fails to trigger, and the failure is shown on the parent execution.
- OUT-10: Chained jobs use `${parent.outputs.<key>}`. `parent.steps.*` is **not** available, so step ids can be renamed without breaking downstream jobs.
- OUT-11: Job outputs appear in the execution view and the API (`GET /executions/{id}` → `outputs`).
- OUT-12: Output names are letters, digits and `_`, not starting with a digit; at most 50. Templates may use `${option.*}`, `${job.*}`, `${execution.*}` and `${steps.*}`, but not `${node.*}` (there is no node when the job finishes). A `${steps.X.outputs.k}` of a step that produced differing values across nodes is absent, with a warning naming them; use `${steps.X.nodes.<node>.outputs.k}`.

## YAML format (D-045)

All resources (Job, Inventory, Schedule, Webhook, ChainRule) use a Kubernetes-style envelope: `apiVersion: command-control/v1`, `kind`, `metadata` (`name`, `project`, optional `description`, `labels`), and `spec`. A file may contain multiple resources separated by `---`. The same format is used by Git sync and by `command-control apply`. `metadata.project` may be omitted in Git if the repository is bound to a single project, or in `apply` if `-p` is given.

```yaml
apiVersion: command-control/v1
kind: Job
metadata:
  name: restart-service
  project: web
  description: Restart a systemd service on web nodes
spec:
  options:
    - name: service
      type: enum
      choices: [nginx, php-fpm]
      default: nginx
      required: true
  targets:
    inventory: production
    filter: "tags:web && env=prod"
  strategy:
    parallelism: 5
    order: step-first
    node_failure: stop
  timeout: 30m
  concurrency: skip
  worker_selector:
    zone: dc1
  steps:
    - id: restart
      name: Restart service
      command: sudo systemctl restart ${option.service}
      timeout: 2m
    - id: version
      name: Report version
      command: echo "::set-output version=$(nginx -v 2>&1 | cut -d/ -f2)"
    - id: health
      name: Health check
      script:
        path: scripts/healthcheck.sh   # relative to the repo root
        interpreter: /bin/bash
        args: ["${node.hostname}", "${steps.version.outputs.version}"]
      on_error: retry
      retry: { attempts: 3, delay: 10s }
    - id: deploy
      name: Deploy config
      ansible:
        repository: infra-playbooks      # omit in a job defined in that repository
        playbook: playbooks/nginx.yml    # in the repository, pinned to the synced commit (or /abs/path on the worker, D-081)
        runtime: container               # auto (default) | host | container
        image: ghcr.io/example/ee-base:1.2
        pull: missing                    # always | missing | never
        extra_vars:
          service: "${option.service}"
        tags: [config]                   # also skip_tags, check, diff, verbosity (0-4)
        vault_credentials: [vault-pass]  # ansible-vault credentials
        registry_credential: ghcr        # for pulling the image
```
