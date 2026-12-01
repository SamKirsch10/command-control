---
title: command-control documentation
description: Run commands, scripts and Ansible playbooks across your servers, on demand or on triggers, and follow them live.
---

# command-control documentation

command-control runs commands, scripts and Ansible playbooks across your servers over SSH.
You define **jobs** once, run them from the web UI, the API, a schedule, a webhook or after
another job, and follow every run live, node by node.

![A job's run: per-node status for each step, the job's outputs, a chained run and the live output](images/execution.webp#gh-light-mode-only)
![A job's run: per-node status for each step, the job's outputs, a chained run and the live output](images/execution-dark.webp#gh-dark-mode-only)

> These docs describe how to use and run command-control. The design spec, with the
> reasoning behind each decision, lives in [`sdd/`](../sdd/main.md).

## Getting started

- [Installation](getting-started/installation.md): build the binary and pick a run mode.
- [Quick start](getting-started/quick-start.md): from first start to a job running on your servers.
- [Concepts](concepts.md): projects, inventories, credentials, jobs, executions, workers and triggers.

## Guides

- [Users, projects and roles](guides/users-and-projects.md)
- [Credentials](guides/credentials.md)
- [Inventories and nodes](guides/inventories.md)
- [Node filters](guides/node-filters.md)
- [Writing jobs](guides/jobs.md)
- [Running jobs and ad-hoc commands](guides/running-jobs.md)
- [Ansible](guides/ansible.md)
- [Git repositories](guides/git-repositories.md)
- [Schedules](guides/schedules.md)
- [Webhooks](guides/webhooks.md)
- [Job chaining and outputs](guides/job-chaining.md)
- [Remote workers](guides/remote-workers.md)

## Operations

- [Deployment](operations/deployment.md): standalone, server plus workers, Postgres, several servers, log storage, TLS.
- [Single sign-on](operations/single-sign-on.md): OIDC providers, accounts and group roles.
- [Security](operations/security.md): the master key, secrets, network exposure.
- [Audit log](operations/audit-log.md): who did what, and how long it's kept.
- [Backups, retention and upgrades](operations/backup-and-upgrades.md)
- [Monitoring](operations/monitoring.md): health checks, metrics and logs.

## Reference

- [Configuration](reference/configuration.md)
- [Command line](reference/cli.md): the client CLI, run modes and admin commands.
- [REST API](reference/api.md)
- [Resource YAML](reference/resources.md): `Job`, `Inventory`, `Schedule`, `Webhook`, `ChainRule`.
- [Templating](reference/templating.md): `${option.x}` and friends.

## Status

command-control is in early development. Everything described here works today; features
that are planned but not built yet are called out where they matter. See the [roadmap](../sdd/roadmap.md).
