---
title: Users, projects and roles
weight: 1
description: Create users and projects, and control who can do what.
---

# Users, projects and roles

Access is managed per **project**. A user has a role in a project directly, through a
**group**, or both (the highest one counts), and global **admins** can do everything
everywhere. People can sign in with a password or through [single sign-on](../operations/single-sign-on.md).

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

Global admins manage accounts and groups on **Users & groups** (in the menu at the top right,
under Admin):

![The Users & groups page](../images/users.webp#gh-light-mode-only)
![The Users & groups page](../images/users-dark.webp#gh-dark-mode-only)

- **Users:** who signs in with a password or single sign-on, who is a global admin (their own
  flag, or *through* an admin group), who is disabled, and when they last signed in. **Make
  admin** and **Disable** are on each row; a user's page also sets a new password (password
  accounts), signs them out everywhere, renames them and deletes them. **New user** creates a
  password account.
- **Groups:** local groups and the single sign-on groups sign-ins created, with their members.
  A group's page adds and removes members (local groups; single sign-on groups' members come
  from the provider), shows its project roles, and turns **Admin group** on or off.

Project admins give people and groups roles on each project's **Members** page (see
[below](#project-members)). Creating projects has no screen yet: use the
[REST API](../reference/api.md) with an admin's token. Offline, on the server, the `admin user`
commands manage accounts too.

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

## Project members

![A project's Members page](../images/members.webp#gh-light-mode-only)
![A project's Members page](../images/members-dark.webp#gh-dark-mode-only)

The project's **Members** page (in the project's sidebar) lists its members, the groups with
roles, and their roles. Project admins manage them there:

- **Add a person** by username, with a role. Adding someone who's already a member changes
  their role. People who use single sign-on can be added after their first sign-in, which
  creates their account.
- **Add a group**: choose whether it's a local or a single sign-on group (names are only
  unique within each), then its name and role.
- Change a role with the picker on its row, or **Remove** a person or group.

Global admins also get name suggestions as they type; project admins type names. Every change
is recorded in the [audit log](../operations/audit-log.md).

## Groups

A group's members all get the group's role in each project the group is bound to, and an
admin group makes its members global admins. Groups are either **local** (managed here) or
**SSO** groups, created and filled from the single sign-on provider's groups claim.

```sh
# a local group, its members, and its role in a project
curl -H "$AUTH" -H 'Content-Type: application/json' -d '{"name":"ops","description":"Operations"}' $API/groups
curl -X PUT -H "$AUTH" $API/groups/ops/members/alice
curl -X PUT -H "$AUTH" -H 'Content-Type: application/json' -d '{"role":"operator"}'   $API/projects/web/group-role-bindings/ops

# make it an admin group
curl -X PATCH -H "$AUTH" -H 'Content-Type: application/json' -d '{"is_admin":true}' $API/groups/ops
```

Groups are named by ID or name in the API (`GET /groups` lists both). SSO groups' members
can't be changed here: they follow the provider. `GET /groups/{group}` shows a group's
members and its project roles.

## Signing in and sessions

- Sessions last 12 hours of inactivity and 7 days at most (`auth.session_ttl`,
  `auth.session_max_age`). Changing your password signs you out everywhere.
- After 10 failed sign-ins within 10 minutes, the username and the client address are
  blocked until the window passes.
- The last remaining admin can't be demoted, disabled or deleted.

## Your account and API tokens

![Your account: groups and roles, appearance and API tokens](../images/account.webp#gh-light-mode-only)
![Your account: groups and roles, appearance and API tokens](../images/account-dark.webp#gh-dark-mode-only)

Open the menu at the top right and choose **Account and API tokens**: your groups and roles,
**Appearance** (System, Light or Dark; System follows your browser, and your choice follows you
to every browser you sign in on), **Time zone** (the IANA zone, such as `America/New_York`, that
times such as when executions ran are shown in; UTC until you choose one), API tokens, your password (for password accounts), and
**Sign out everywhere**.

Scripts and other tools use API tokens: `Authorization: Bearer cmdctl_...`. A token acts as the
user who created it, with that user's roles. Create one on the Account page, or with
`POST /api/v1/me/tokens` (`{"name": "ci", "expires_at": "2027-01-01T00:00:00Z"}`; the expiry
is optional). The token is shown once. List them with `GET /api/v1/me/tokens` and delete one
with `DELETE /api/v1/me/tokens/{id}`.

Service accounts are planned but not built yet; use a dedicated user for automation.
