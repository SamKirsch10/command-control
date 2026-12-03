---
title: Running jobs and ad-hoc commands
weight: 6
description: Start runs, follow their output, cancel and retry them.
---

# Running jobs and ad-hoc commands

## Running a job

![The run form, generated from the job's options](../images/job-run.webp#gh-light-mode-only)
![The run form, generated from the job's options](../images/job-run-dark.webp#gh-dark-mode-only)

From the job page (or the project's **Jobs** page), **Run…** opens a form generated from the job's
options; a job without options runs immediately from **Run**. Through the API:

```sh
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"options": {"service": "nginx"}}' \
  $API/projects/web/jobs/restart-service/run
```

Option values are validated before anything is queued: types, `choices`, `pattern`,
`node-list` names against the job's targets, and `node-filter` expressions (which must match
at least one of the job's targets). Multi-valued options take comma-separated values
in the API.

Jobs also start from [schedules](schedules.md), [webhooks](webhooks.md) and
[chain rules](job-chaining.md).

## Following a run

![A run where one node failed: the status of each node and step, and the output, labelled by node](../images/execution-failed.webp#gh-light-mode-only)
![A run where one node failed: the status of each node and step, and the output, labelled by node](../images/execution-failed-dark.webp#gh-dark-mode-only)

The execution page shows:

- the status, who or what started it, the worker, timing and the options it ran with;
- a **grid** of every node against every step, with each cell's status, exit code and retry
  count;
- the **log**, streaming live. Lines from command and script steps are prefixed with the
  node name; Ansible output keeps its own host labels. The node box filters the log to one
  node or to names containing some text. **Follow** keeps it scrolled to the end.
- **Step outputs** and **job outputs**, and the runs a chain rule started from it.

Lines marked `[command-control]` come from command-control itself: why a node failed to
connect, a cancel, notes from chain rules, and so on.

For the whole log as text, use **Raw** (`…/output.txt`, one line per output line with its
timestamp) or **Plain** (`?timestamps=0`, the output exactly as the commands printed it).

If a run sits in `queued`, the page says why, for example "no connected worker can run it:
no label zone=dmz".

## Cancel, run again, retry

- **Cancel** stops a queued or running execution. Running commands get SIGTERM, then are
  closed after a few seconds.
- **Run again** opens the run form pre-filled with the same options (secret options must be
  typed again).
- A `lost` execution of a job with `retry_lost` is retried automatically; see
  [Writing jobs](jobs.md#workers).

## Ad-hoc commands

**Run command** on the project's **Jobs** page runs a one-off command without saving a job: pick an
inventory, a node filter (the matching nodes are previewed), a command, parallelism and a
timeout, and optionally `become`. Commands can use `${node.*}` values such as
`${node.hostname}`.

![The Run command form](../images/run-command.webp#gh-light-mode-only)
![The Run command form](../images/run-command-dark.webp#gh-dark-mode-only)

Ad-hoc runs are executions like any other, with the same live view and history. When one
finishes you can **Retry failed nodes** (the same command, only on the nodes that failed) or
**Run again** with the form pre-filled. Running ad-hoc commands needs the `editor` role.

## History

**Executions** in the project's sidebar lists runs, newest first, and filters by job and
status. Through the API: `GET /api/v1/projects/{project}/executions?job=deploy&status=failed`.

![A project's Executions page](../images/executions.webp#gh-light-mode-only)
![A project's Executions page](../images/executions-dark.webp#gh-dark-mode-only)
