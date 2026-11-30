# Command Control

An open-source automation and job scheduler tool for running routine infrastructure tasks.
It lets users run Ansible and any script across remote servers. It has a web UI so you can follow along with jobs as they run and see the output live.

- **Language:** Go
- **Binary:** `command-control`
- **License:** Apache-2.0 (D-082)
- **Module / repo:** `github.com/samkirsch10/command-control`
- **Images:** `ghcr.io/samkirsch10/command-control`, `ghcr.io/samkirsch10/command-control-ee`
- **Inspiration:** [Rundeck](https://www.rundeck.com/) (projects, nodes, multi-step jobs over SSH) and [AWX](https://github.com/ansible/awx) (Ansible-centric job templates, execution environments, Git-backed projects).

## Goals

1. Run ad-hoc and scheduled commands, scripts and Ansible playbooks against a fleet of servers without installing agents.
2. Make every execution observable: live streaming output, per-node results and a permanent history.
3. Be easy to self-host. One binary can run everything on one box, and the same binary scales out to a server plus remote workers.
4. Support both "click-ops" (UI/API) and "jobs-as-code" (YAML in Git) workflows.
5. Be secure by default: encrypted credentials, RBAC, an audit trail, and secrets masked in output.

## Non-goals (for v1)

- Replacing a full configuration-management system. We orchestrate Ansible and scripts; we don't reimplement them.
- Agent-based execution (the executor interface should not rule it out later).
- Enterprise-scale multi-tenancy (organizations, per-object ACLs). See [roadmap](roadmap.md).

## Spec index

This is the design spec: requirements and the reasoning behind them. User-facing documentation (guides, operations and reference) lives in [`docs/`](../docs/README.md) and describes what is built.

| File | Contents |
|------|----------|
| [decisions.md](decisions.md) | Decision log: what was decided, the alternatives, and why |
| [architecture.md](architecture.md) | Topology, run modes, components, data flow |
| [domain-model.md](domain-model.md) | Core entities, relationships, glossary |
| [jobs.md](jobs.md) | Job definitions, steps, options, error handling, YAML format |
| [execution.md](execution.md) | Execution lifecycle, SSH executor, Ansible runner, worker protocol |
| [triggers.md](triggers.md) | Manual runs, cron schedules, webhooks, job chaining |
| [inventory.md](inventory.md) | Nodes, static inventory, Ansible inventory import, node filters |
| [git-sync.md](git-sync.md) | Git repositories as a source of jobs, inventory, playbooks and scripts |
| [security.md](security.md) | Authentication, RBAC, credentials and secrets, audit |
| [storage.md](storage.md) | Database support (SQLite and Postgres), log storage |
| [interfaces.md](interfaces.md) | REST API, CLI, web UI, metrics and health |
| [configuration.md](configuration.md) | Config file, env vars, flags, precedence, examples |
| [non-functional.md](non-functional.md) | Scale targets, performance, reliability, observability |
| [roadmap.md](roadmap.md) | v1 scope and later phases |
| [open-questions.md](open-questions.md) | Unresolved questions, to be answered next |

## Spec conventions

- **Decided:** confirmed by the project owner and recorded in [decisions.md](decisions.md).
- **Proposed:** a default drafted during spec writing that still needs review. It is marked inline as *(proposed)*.
- **Open:** not yet decided. It is tracked in [open-questions.md](open-questions.md) with an ID such as `Q-012`.
- Requirements use RFC 2119 keywords (MUST, SHOULD, MAY).
