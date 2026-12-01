---
title: Concepts
weight: 20
description: The building blocks of command-control and how they fit together.
---

# Concepts

| Concept | What it is |
|---------|------------|
| **Project** | A container for everything below, and the unit of access control. People and groups get a role per project, on its **Members** page. |
| **Inventory** | A named set of **nodes** (target servers): typed in, or read from Ansible inventory files or plugins. |
| **Node** | One target: a name, a hostname, and optional port, username, credential, tags and attributes. |
| **Credential** | An encrypted secret: an SSH key or password, an Ansible Vault password, a Git or registry login, or generic secrets. Its secrets are never shown again after saving. |
| **Job** | A reusable definition: options (typed inputs), targets (an inventory and a node filter) and ordered steps. |
| **Step** | One unit of work in a job: a `command` or `script` run on each node over SSH, or an `ansible` playbook run on the worker. |
| **Execution** | One run of a job (or of an ad-hoc command): its options, status, per-node and per-step results, outputs and full log. Kept as history, for as long as the [retention settings](operations/backup-and-upgrades.md#retention) say. |
| **Worker** | The process that runs executions. Standalone mode has one built in; remote workers connect from other networks. |
| **Repository** | A Git repository synced into a project. It supplies playbooks and scripts, and can define jobs, inventories and triggers as YAML. |
| **Triggers** | What starts a job besides a person: **schedules** (cron), **webhooks** (HTTP requests) and **chain rules** (another job finishing). |

## How a run happens

1. A job is started, by a person (UI or API), a schedule, a webhook or a chain rule. Its
   options are validated, and the execution is **queued**.
2. A worker that can run it (right labels, the right capabilities, free capacity) claims it.
   The server resolves the target nodes, decrypts the credentials the run needs and sends
   the worker a complete plan.
3. The worker runs the steps, by default each step on every node before the next step
   (`step-first`), and streams output and results back. You watch it live.
4. The execution ends **succeeded**, **failed**, **timed out**, **canceled** or **lost** (the
   worker disappeared). Declared job outputs are worked out, and chain rules may start the
   next job.

## Execution statuses

| Status | Meaning |
|--------|---------|
| `queued` | Waiting for a worker. The execution page says why if no connected worker can run it. |
| `dispatched` | A worker has claimed it and is starting. |
| `running` | Steps are running. |
| `succeeded` | Every step succeeded on every node. |
| `failed` | A step failed on at least one node (or the run couldn't start). |
| `timed_out` | The job's timeout passed. |
| `canceled` | Someone canceled it. |
| `lost` | Its worker disconnected and didn't come back in time. Jobs can opt in to an automatic retry. |

## Where things are defined

Jobs, inventories, schedules, webhooks and chain rules can be created in the UI and API,
or defined as YAML in a Git repository. Ones defined in Git are read-only in the UI: you
change them in the repository. **Detach** makes one local, so you can edit it here.

## Glossary

| Term | Meaning |
|------|---------|
| Ad-hoc command | A one-off command run against a node filter, without saving a job. |
| Execution environment (EE) | A container image with Ansible and its dependencies, used when a worker has no Ansible of its own. |
| Node filter | An expression choosing nodes, such as `tags:web && env=prod`. See [Node filters](guides/node-filters.md). |
| TOFU | Trust on first use: the SSH host key seen on first contact is remembered and enforced afterwards. |
| Step output | A `key=value` a step publishes with `::set-output`, readable by later steps. |
| Job output | A value a job declares for chained jobs to read. |
