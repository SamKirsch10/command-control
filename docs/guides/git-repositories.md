---
title: Git repositories
weight: 8
description: Keep playbooks, scripts, jobs, inventories and triggers in Git.
---

# Git repositories

A project can sync Git repositories. A repository does two things:

1. **Supplies files** that jobs and inventories use: playbooks, scripts and Ansible inventory
   files, anywhere in the repository.
2. **Defines resources** as code: YAML files under `.command-control/` (by default) become
   jobs, inventories, schedules, webhooks and chain rules in the project.

## Adding a repository

Project admins choose **Add repository** on the project's **Repositories** page:

| Setting | Notes |
|---------|-------|
| Name | How jobs refer to it (`repository: infra`). |
| URL | `https://…`, `ssh://…` or `git@host:path`. Paths on the server's own disk are refused. |
| Branch or tag | Default `main`. |
| Credential | A `git` credential: an HTTPS token, or an SSH key. Public repositories need none. |
| Resource directory | Default `.command-control`. Only `*.yaml`/`*.yml` files under it are read as resources. |
| Sync every | Default 5m; `0` syncs only manually or by webhook. |

SSH host keys of the Git server are trusted on first use, like nodes'.

## When it syncs

- on its interval (an interval sync that finds no new commit isn't recorded),
- with **Sync now** (editors and up),
- on a **push webhook**: the repository page shows its URL
  (`/api/v1/repositories/<id>/sync-hook`) and its secret (shown once; **New webhook secret**
  replaces it). Add it in GitHub or Gitea as a webhook with that secret and content type
  JSON, or in GitLab with the secret as its token. Pushes to other branches are ignored, and
  pushes within 3 seconds are synced once.

The repository page shows each sync: the commit, author, message, and what was created,
updated and deleted, or why it failed.

## Resources in Git

Every YAML document under the resource directory is a resource in the standard envelope (see
the [resource reference](../reference/resources.md)). A file can hold several, separated by
`---`. A layout that works well:

```text
.command-control/
  jobs/
    deploy.yaml
    restart.yaml
  inventories.yaml
  triggers.yaml
playbooks/
  site.yml
scripts/
  check.sh
inventory/
  prod/hosts.ini
```

```yaml
apiVersion: command-control/v1
kind: Job
metadata:
  name: deploy
spec:
  targets: {inventory: prod}
  steps:
    - ansible: {playbook: playbooks/site.yml}      # this repository: no "repository:" needed
    - script: {path: scripts/check.sh}
```

A sync is **all or nothing**: every resource is validated first (with file and line numbers
in the errors), and if anything is wrong nothing changes. Otherwise resources are created,
updated, and deleted when their YAML is removed.

Rules:

- Resources from Git are **read-only** in the UI and API; their pages say which file they
  come from. **Detach** makes one local and editable; then delete its file from the
  repository, or the next sync fails.
- A job from Git still opens in the **job editor**: change it with the form or YAML tab and
  **Validate** as usual, then **Download** gets its file, from the repository's last sync,
  with your changes. Other resources in the file and the comments above the job are kept.
  Commit it in place of the old one; the next sync applies it.
- Names must be unique, ignoring case: a sync fails if a resource already exists locally or
  comes from another repository. Local ones can be adopted; see
  [Moving existing jobs into a repository](#moving-existing-jobs-into-a-repository). Changing only the case of a name renames the resource and
  keeps its history. See [Names](../reference/resources.md#names).
- `metadata.project` may be left out; if set, it must be this project.
- Webhooks defined in Git must take their secret from a credential (`auth.credential`),
  because the repository can't hold secrets. Their URL is generated on the first sync and
  kept.

## Moving existing jobs into a repository

Jobs, inventories and triggers made in the UI or with `apply` can move into a repository
without losing their run history:

1. **Export them** as YAML: **Export YAML** on the project's Jobs page (everything) or on a
   job's page (that job), or with the CLI:

   ```sh
   command-control export -p web "job/Deploy web app" job/Backup schedules > .command-control/web.yaml
   ```

   Name resources as `kind/name`, or a kind alone (`jobs`, `schedules`) for all of it; leave
   them out for everything. Credentials are referred to by name, and no secrets are written. A
   webhook whose secret was generated needs `auth.credential` before it can live in Git (a
   comment at the top of the file says which); its secret then changes to the credential's.
2. **Commit** the file under `.command-control/`.
3. **Sync with adopt.** A plain sync fails, because the resources already exist locally. On
   the repository's page, **Adopt them and sync** (project admins) lets the repository take
   them over; with the CLI, `command-control repo sync infra --adopt`. They keep their IDs,
   history, schedules and webhooks, and from then on the repository manages them (they're
   read-only in the UI). Resources from another repository are never adopted, and local
   resources the repository doesn't define are left alone.

## Pinned commits

Every run uses the commit its repositories last synced, recorded with the execution, so a
push in the middle of a run changes nothing. Workers get exactly that commit's files from the
server (only regular files; no submodules or Git LFS), so they need no access to the Git host
and no Git credentials.

## Security

Anyone who can push to a synced branch can change what its jobs run and which hosts its
inventories contain. Protect the branch like you would production access.

## Deleting a repository

Deleting it deletes the resources it defines (their execution history is kept). It's refused
while local jobs or inventories still use it by name.
