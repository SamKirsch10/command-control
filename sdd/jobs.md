# Jobs

A **job** is a reusable, parameterized definition of work. In v1 it is an ordered list of steps (D-009).

## Requirements

- JOB-1: A job MUST be creatable through the UI, the REST API, or YAML in a synced Git repository (D-004).
- JOB-2: A job MUST define one or more steps executed in order.
- JOB-3: A job MAY declare typed options that are validated before an execution is queued.
- JOB-4: A job MUST define its targets (inventory plus node filter), unless all its steps are local-scoped.
- JOB-5: Each execution MUST store a snapshot of the job definition it ran with.
- JOB-6: Job definitions MUST be versioned. Every change increments `version`, and history is kept *(proposed)*.
- JOB-7: Jobs sourced from Git are read-only through the UI and API. Changes happen only in the repository (D-018).

## Ad-hoc commands (D-021)

An ad-hoc command is a one-off command run against a node filter without a saved job.
- ADH-1: Internally, an ad-hoc run becomes an execution of an ephemeral single-step `command` job. It uses the same dispatch, logging, history and result grid as any other execution, with `kind: adhoc`.
- ADH-2: Inputs: project, inventory, node filter, command, credential, parallelism, timeout. No options or templating beyond the `node.*` namespace *(proposed)*.
- ADH-3: Running ad-hoc commands requires the `adhoc:run` permission, which is separate from `job:run` (see [security.md](security.md)).
- ADH-4: An ad-hoc execution can be saved as a new job *(proposed)*.

## Step types

| Type | Scope | Description |
|------|-------|-------------|
| `command` | node | An inline shell command run over SSH on each target node |
| `script` | node | A script (inline, or a path in a repo) uploaded to each node and run with an interpreter |
| `ansible` | local | `ansible-playbook` run once on the worker against the target nodes (D-005) |
| `job` | either | Runs another job as a sub-step, passing options *(proposed)* |
| `local-command` | local | A command run on the worker itself, for example calling an API *(proposed)* |

## Options

| Field | Notes |
|-------|-------|
| `name` | Identifier used in templates |
| `type` | `string`, `int`, `bool`, `enum`, `multi-enum`, `secret` *(proposed set)* |
| `required`, `default` | |
| `choices` | For `enum` and `multi-enum` |
| `pattern` | Regex validation for strings |
| `description` | Shown in the run form |

`secret` options are never persisted in plaintext, are masked in logs, and are redacted from the stored execution options.

## Targeting and strategy

- `targets.inventory`: the inventory name in the same project.
- `targets.filter`: a node filter expression (see [inventory.md](inventory.md#node-filters)).
- `strategy.parallelism`: the maximum number of nodes running a node-scoped step at once (1 means sequential).
- `strategy.order` *(proposed)*: `step-first` runs step 1 on all nodes, then step 2. `node-first` runs every step on node A, then node B. Rundeck offers both.
- `strategy.node_failure`: `stop` (default) or `continue`, which keeps going on the remaining nodes and marks the execution `failed` at the end.

## Error handling per step

- `on_error`: `fail` (default) | `continue` | `retry`.
- `retry.attempts`, `retry.delay`.
- `timeout` for each step, plus an overall job `timeout`.

## Concurrency policy

What happens when a job is triggered while a previous execution is still running:
`allow` (default) | `skip` | `queue` *(proposed)*.

## Templating (D-017)

Commands, script arguments, Ansible extra-vars and chained-job option mappings can reference values using Rundeck-style `${namespace.path}` substitution. It is plain substitution with no logic, loops or functions.

| Reference | Value |
|-----------|-------|
| `${option.<name>}` | Option value (`multi-enum` values are joined with `,` *(proposed)*) |
| `${job.name}`, `${job.project}` | Job metadata |
| `${execution.id}`, `${execution.trigger}`, `${execution.user}` | Execution metadata |
| `${node.name}`, `${node.hostname}`, `${node.port}`, `${node.username}` | Current node (node-scoped steps only) |
| `${node.tags}` | Comma-joined tags |
| `${node.attr.<key>}` | Node attribute *(proposed)* |
| `${steps.<step-id>.outputs.<key>}` | Captured step output (see [Step outputs](#step-outputs-d-022)) |
| `${parent.…}` | In chained jobs: the parent execution's `option`, `execution` and `steps` namespaces |

Rules:
- TPL-1: Only the known namespaces above are substituted. Any other `${...}`, such as shell `${HOME}`, passes through untouched, so ordinary shell syntax keeps working.
- TPL-2: `$${option.x}` escapes to the literal text `${option.x}`.
- TPL-3: A reference to an undefined option or step is a validation error at save or sync time. An unresolvable value at run time (for example a missing node attribute) fails the step *(proposed: or empty string, see Q-019)*.
- TPL-4: There is no clash with Ansible: Jinja `{{ }}` in playbooks and extra-vars is never touched.
- TPL-5: Values are substituted as-is. Whether they are automatically shell-quoted is open (Q-019).

Options are also exported to node-scoped command and script steps as environment variables `COMMAND_CONTROL_OPTION_<NAME>` *(proposed)*. They are set by prefixing the remote command, not through SSH `SetEnv`, because servers usually reject that. Scripts can then use `"$COMMAND_CONTROL_OPTION_SERVICE"` without any substitution.

## Step outputs (D-022)

Steps can publish key/value outputs for later steps and for chained jobs.

- OUT-1: A step publishes an output by printing a marker line to stdout:
  ```
  ::set-output version=1.4.2
  ```
  Multi-line values use a heredoc form *(proposed)*:
  ```
  ::set-output changelog<<EOF
  line one
  line two
  EOF
  ```
- OUT-2: Marker lines are parsed by the worker and removed from the displayed log. Captured values are shown in the execution's outputs panel.
- OUT-3: Steps that are referenced need a stable `id` (a slug). It defaults to the slugified `name`, and an explicit `id` is recommended.
- OUT-4: Node-scoped steps capture outputs per node. *(proposed)* resolution:
  - In a later node-scoped step, `${steps.X.outputs.k}` resolves to the value from the **same node**.
  - In a local-scoped step or a chained job, it resolves only if step X ran on exactly one node. Otherwise the explicit form `${steps.X.nodes.<node>.outputs.k}` is required.
- OUT-5: In Ansible steps, `set_stats` data (from the callback plugin) becomes that step's outputs.
- OUT-6: Limits: keys match `[A-Za-z_][A-Za-z0-9_]*`, values are at most 64 KiB, and there are at most 100 keys per step per node *(proposed)*. Secret masking applies to outputs too.
- OUT-7: Outputs are stored with the execution, so they are visible in history and available to chained jobs.

## YAML format *(proposed)*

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
        repository: infra-playbooks
        playbook: playbooks/nginx.yml
        runtime: container               # or: host
        image: ghcr.io/example/ee-base:1.2
        pull: missing                    # always | missing | never
        extra_vars:
          service: "${option.service}"
        credentials: [prod-ssh, vault-pass]
```
