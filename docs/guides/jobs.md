---
title: Writing jobs
weight: 5
description: Steps, options, targets, strategy, error handling and outputs.
---

# Writing jobs

A job is a named definition: **options** people (or triggers) fill in, **targets** (which
nodes), and ordered **steps**. Create one with **New job**: the editor has a forms tab and a
YAML tab that edit the same definition, and **Validate** checks it without saving. Every save
increases the job's version, and each execution keeps a copy of the definition it ran.

![A job's page: targets, strategy, steps and options](../images/job.webp#gh-light-mode-only)
![A job's page: targets, strategy, steps and options](../images/job-dark.webp#gh-dark-mode-only)

The full field list is in the [resource reference](../reference/resources.md#job). A
complete example:

```yaml
apiVersion: command-control/v1
kind: Job
metadata:
  name: restart-service
  description: Restart a service on the web nodes
spec:
  options:
    - name: service
      type: enum
      choices: [nginx, php-fpm]
      default: nginx
  targets:
    inventory: production
    filter: "tags:web && env=prod"
  strategy:
    parallelism: 5
    order: step-first
    node_failure: stop
  timeout: 30m
  concurrency: skip
  steps:
    - id: restart
      name: Restart
      command: systemctl restart ${option.service}
      become: true
      timeout: 2m
    - id: check
      name: Health check
      script:
        inline: |
          curl -fsS http://localhost/health
      on_error: retry
      retry: { attempts: 3, delay: 10s }
```

## Steps

| Type | Runs | Notes |
|------|------|-------|
| `command` | On each node, over SSH | A shell command (run with `sh -c`, whatever the login shell). |
| `script` | On each node, over SSH | `inline` text, or `path` to a file in a [repository](git-repositories.md); uploaded, run with `interpreter` (default `/bin/sh`) and `args`, then removed. |
| `ansible` | Once, on the worker | `ansible-playbook` against the target nodes. See [Ansible](ansible.md). |
| `job` | Once, by the server | Runs another job of the project and waits for it. See [Steps that run, sync or refresh](#steps-that-run-sync-or-refresh). |
| `sync` | Once, by the server | Syncs a [repository](git-repositories.md) now; later steps use the new commit. |
| `refresh` | Once, by the server | Refreshes an Ansible [inventory](inventories.md) and waits for it. |

![The job editor's form, with a YAML tab next to it](../images/job-editor.webp#gh-light-mode-only)
![The job editor's form, with a YAML tab next to it](../images/job-editor-dark.webp#gh-dark-mode-only)

Give steps a stable `id` (lowercase letters, digits, `-`, `_`) when other steps or outputs
refer to them; it defaults to a slug of the name.

Commands see these environment variables: `COMMAND_CONTROL_EXECUTION_ID`,
`COMMAND_CONTROL_JOB`, `COMMAND_CONTROL_PROJECT`, `COMMAND_CONTROL_NODE`, and
`COMMAND_CONTROL_OPTION_<NAME>` for each option (upper-cased, other characters as `_`).

## Steps that run, sync or refresh

Three step types ask the server to do something, once for the whole job, and wait for it:

```yaml
steps:
  - id: pull
    sync: {repository: infra}          # fetch the newest commit now
  - id: deploy
    job:
      name: Deploy web app             # another job in the project
      options: {version: "${option.version}", commit: "${steps.pull.outputs.commit}"}
  - id: inventory
    refresh: {inventory: AWS (EU)}     # re-run the inventory plugin
  - command: curl -fsS https://${node.hostname}/healthz   # on each node, as usual
```

- **`sync`** syncs the repository and moves the rest of the run to the commit it got, so a
  script or playbook from that repository in a later step is the new version. Its output
  `commit` is the commit. Leave `repository` out in a job defined in that repository.
- **`job`** runs the job and waits. The step fails unless that run succeeds, and the job's
  [outputs](job-chaining.md#job-outputs) become the step's outputs. The run shows "step" as
  its trigger and links back to this one, and canceling this run cancels it.
- **`refresh`** re-reads an `ansible-file` inventory or re-runs an `ansible-plugin` one, so
  later runs (and a `job` step after it) see the new nodes. The current run's own nodes
  don't change.

These steps count for every node still in the run: if one fails (and `on_error` isn't
`continue`), the run stops as it would for a failed command. They need the default
`step-first` order and can't use `on_error: retry`; a step `timeout` bounds the wait. While
a step waits, its worker can run other work, including the job it waits for. `job` steps
and [chains](job-chaining.md) can nest runs at most 10 levels deep.

## Options

| Type | Value |
|------|-------|
| `string` | Any text; `pattern` (a regular expression) can restrict it. |
| `int` | A whole number. |
| `bool` | `true` or `false`. |
| `enum` | One of `choices`. |
| `multi-enum` | Several of `choices`, comma-joined in templates. |
| `secret` | Text that is encrypted, masked in output and shown as `****` in history. |
| `node-list` | Some of the job's target nodes; narrows the targets (never widens them). One per job. |
| `node-filter` | A [node filter](node-filters.md) ANDed with `targets.filter`; narrows the targets (never widens them). |

Each option can be `required` and have a `default` and a `description` (shown on the run
form). A job without options runs straight away from **Run**, without a form.

A `node-filter` option lets whoever runs the job narrow it further, for example to one region or a
canary group, without a separate job for each. The run form shows the matching nodes as you
type, and a filter that matches none of the job's targets is refused before anything runs:

```yaml
options:
  - name: limit
    type: node-filter
    description: Narrow the run, e.g. region=us-* or name:web-0*
targets:
  inventory: prod
  filter: tags:web
```

## Templating

Steps refer to values with `${...}`: `${option.service}`, `${node.hostname}`,
`${node.attr.region}`, `${steps.<id>.outputs.<key>}` and more (the full list is in the
[templating reference](../reference/templating.md)). In commands, values are **quoted for
the shell automatically**, wherever they appear:

```sh
echo ${option.message}               # one word, however many spaces or quotes it has
echo "Deploying ${option.version}"   # fine inside double quotes too
```

Use `${raw:option.flags}` to insert a value unquoted (for example a set of command-line
flags), and only with options you trust. Other `${...}`, such as `${HOME}`, are left for the
shell. A reference to an option or step that doesn't exist is an error when you save.

## Step outputs

A step publishes values by printing marker lines, which are removed from the log:

```sh
echo "::set-output version=1.4.2"
# multi-line values:
echo "::set-output notes<<EOF"
cat CHANGELOG
echo "EOF"
```

Later steps read them as `${steps.<id>.outputs.version}`. On node-scoped steps outputs are
per node: `${steps.build.outputs.version}` is the value from the same node, and
`${steps.build.nodes.web-01.outputs.version}` names a node. Values are at most 64 KiB and
masked like any secret they contain. Ansible `set_stats` data becomes outputs too. The
execution page lists every output.

To hand values to jobs chained after this one, declare **job outputs**; see
[Job chaining and outputs](job-chaining.md#job-outputs).

## Targets and strategy

- `targets.inventory` and `targets.filter` (a [node filter](node-filters.md)) pick the nodes.
- `strategy.parallelism` (default 1): how many nodes run a step at once.
- `strategy.order`:
  - `step-first` (default): each step runs on every node before the next step starts.
  - `node-first`: each node runs all its steps in turn, `parallelism` nodes at a time. Good
    for rolling restarts with `parallelism: 1`.
- `strategy.node_failure`:
  - `stop` (default): after a node fails, no new work starts; the execution fails.
  - `continue`: the failed node drops out of later steps, the others carry on; the
    execution still ends `failed`.

## Errors, retries and timeouts

- `on_error`: `fail` (default), `continue` (record the failure, go on) or `retry` (with
  `retry: {attempts, delay}`).
- `timeout` on a step, and on the whole job (at most 7 days).

## Concurrency

What happens when a job starts while it's already running:

- `concurrency: allow` (default): runs side by side.
- `concurrency: queue`: waits for the running one to finish.
- `concurrency: skip`: the new run is refused (schedules record it as skipped).
- `max_concurrent: N`: at most N at once; more wait in the queue.

## Workers

- `worker_selector: {zone: dmz}`: only workers with all these labels run the job.
  `worker: <name>` picks one worker. See [Remote workers](remote-workers.md).
- `idempotent: true` with `retry_lost: {attempts: 1-5}`: if the worker running it is lost,
  run it again automatically (preferring another worker).

## Limits

At most 100 steps, 50 options and 1000 for `parallelism`.
