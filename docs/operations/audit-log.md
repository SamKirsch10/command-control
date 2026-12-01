---
title: Audit log
weight: 4
description: What command-control records about who did what, and how to read it.
---

# Audit log

command-control records security-relevant actions in an append-only audit log. Global admins
read it on **Audit log** (in the menu at the top right, under Admin), with `command-control audit list`, or through
`GET /api/v1/audit`.

## What's recorded

| Area | Actions |
|------|---------|
| Sign-in | `user.login` (password or single sign-on, with the client IP) |
| Accounts | `user.create`, `user.update` (admin, disabled), `user.delete`, `user.password_set`, `user.password_change`, `user.sessions_revoke`, `token.create`, `token.delete` |
| Access | `project.create/update/delete`, `role_binding.set/delete`, `group.create/update/delete`, `group.member_add/remove`, `group_role_binding.set/delete` |
| Credentials | `credential.create/update/delete`, and `credential.use` each time a run decrypts one |
| Definitions | `inventory.*`, `node.*`, `job.*`, `schedule.*`, `webhook.*`, `chain_rule.*`, `repository.*` (create, update, delete, detach, secret rotation), `host_key.forget`, `apply` |
| Git | `repository.sync` when a sync changed something or failed, and every manual sync |
| Runs | `execution.start` (by a user, or by a schedule, webhook or chain rule), `execution.cancel` |
| Server | `settings.sso.update`, `settings.audit.update`, `settings.retention.update`, `executions.prune` (each retention pass that deleted runs), `worker.enroll/revoke/delete`, `join_token.create/revoke` |

Each event has the time, the **actor** (a user, a user's API token, a trigger such as
`schedule nightly`, a worker, or `command-control` itself), the action, the resource and
project, the client IP, and details such as a job's new version or a role. Details never
contain secrets: credential events name the credential, not its contents. Names are copied
into the event, so it stays readable after the user, project or job is deleted.

Failed sign-ins aren't recorded in the audit log; the server logs them.

## Reading it

The page filters by actor, action, project and resource; clicking a value in the table
filters by it. An action filter also matches actions that start with it: `job` finds
`job.create`, `job.update` and `job.delete`.

![The Audit log page](../images/audit-log.webp#gh-light-mode-only)
![The Audit log page](../images/audit-log-dark.webp#gh-dark-mode-only)

```sh
command-control audit list --action credential.use
command-control audit list --actor alice --limit 200 -o json
command-control audit list -p web --action job
```

```sh
curl -H "Authorization: Bearer $TOKEN" \
  "https://cc.example.com/api/v1/audit?project=web&action=job&limit=100"
# the next page: add &cursor=<next_cursor>
```

## Retention

Events are kept for 365 days by default. Change it under **Settings → Audit log** (0 keeps
events forever), or with `PUT /api/v1/settings/audit` (`{"retention_days": 730}`). Servers
delete older events once an hour.

Nothing can change or delete events otherwise, not even an admin. For tamper-evident,
long-term storage, also ship the server's JSON logs to your log system.
