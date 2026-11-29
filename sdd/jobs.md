# Jobs

A **job** is a reusable, parameterized definition of work. In v1 it is an ordered list of steps (D-009).

## Requirements

- JOB-1: A job MUST be creatable through the UI, the REST API, or YAML in a synced Git repository (D-004).
- JOB-2: A job MUST define one or more steps executed in order.
- JOB-3: A job MAY declare typed options that are validated before an execution is queued.
- JOB-4: A job MUST define its targets (inventory plus node filter), unless all its steps are local-scoped.
- JOB-5: Each execution MUST store a snapshot of the job definition it ran with.
- JOB-6: Job definitions MUST be versioned. Every change increments `version`, and history is kept *(proposed)*.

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

## Templating

Commands, script arguments and Ansible extra-vars can reference options and context.
The syntax is open (Q-001). Candidates: Go templates `{{ .Options.service }}`, or Rundeck-style `${option.service}`.

Context available *(proposed)*: `options`, `job` (name, project), `execution` (id, trigger, user), `node` (in node-scoped steps: name, hostname, tags, attributes).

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
    - name: restart
      command: sudo systemctl restart {{ .Options.service }}
      timeout: 2m
    - name: health check
      script:
        path: scripts/healthcheck.sh   # relative to the repo root
        interpreter: /bin/bash
      on_error: retry
      retry: { attempts: 3, delay: 10s }
    - name: deploy config
      ansible:
        repository: infra-playbooks
        playbook: playbooks/nginx.yml
        runtime: container               # or: host
        image: ghcr.io/example/ee-base:1.2
        extra_vars:
          service: "{{ .Options.service }}"
        credentials: [prod-ssh, vault-pass]
```
