---
title: Users, projects and roles
description: Create users and projects, and control who can do what.
---

# Users, projects and roles

Access is managed per **project**. A user has at most one role in each project, and global
**admins** can do everything everywhere.

## Roles

| Role | Can |
|------|-----|
| `viewer` | See everything in the project, including execution output. |
| `operator` | Also run jobs, cancel executions and retry them. |
| `editor` | Also run ad-hoc commands; create and edit jobs, inventories, schedules, webhooks and chain rules; use credentials in them. |
| `project-admin` | Also manage credentials, repositories, `ansible-plugin` inventories, project members, and accept changed SSH host keys. |
| admin (global) | Everything, including users, projects, workers and join tokens. |

Notes:

- Operators can run jobs that use credentials but can't attach credentials to anything.
- Ad-hoc commands run anything, so they need `editor` or higher.
- Nobody can read a credential's secrets after they're saved, admins included.
- People without access to a project get "not found", so project names don't leak.

## Managing users and projects

There's no admin screen for users, projects and members yet; use the [REST API](../reference/api.md)
with an admin's token, or the offline `admin user` commands on the server.

```sh
API=http://localhost:8080/api/v1
AUTH="Authorization: Bearer $TOKEN"

# a user (passwords are 12-256 characters)
curl -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"username":"alice","display_name":"Alice","password":"a-long-password"}' $API/users

# a project
curl -H "$AUTH" -H 'Content-Type: application/json' -d '{"name":"web"}' $API/projects

# alice becomes an editor in web (set again to change it; DELETE to remove)
curl -X PUT -H "$AUTH" -H 'Content-Type: application/json' \
  -d '{"role":"editor"}' $API/projects/web/role-bindings/alice
```

Offline, directly against the database (for example before the server's first start, or to
recover a lost admin password):

```sh
command-control admin user create alice --admin --password-stdin < password.txt
command-control admin user set-password alice      # also signs them out everywhere
command-control admin user list
```

The project page lists its members and their roles.

## Signing in and sessions

- Sessions last 12 hours of inactivity and 7 days at most (`auth.session_ttl`,
  `auth.session_max_age`). Changing your password signs you out everywhere.
- After 10 failed sign-ins within 10 minutes, the username and the client address are
  blocked until the window passes.
- The last remaining admin can't be demoted, disabled or deleted.

## API tokens

Scripts and other tools use API tokens: `Authorization: Bearer cmdctl_...`. A token acts as the
user who created it, with that user's roles. Create one with `POST /api/v1/me/tokens`
(`{"name": "ci", "expires_at": "2027-01-01T00:00:00Z"}`; the expiry is optional). The token is
shown once. List them with `GET /api/v1/me/tokens` and delete one with
`DELETE /api/v1/me/tokens/{id}`.

Single sign-on (OIDC), groups, and service accounts are planned but not built yet.
