# Git Sync

Repositories make "jobs-as-code" possible (D-004), and also supply playbooks, scripts and Ansible inventory files.

## Requirements

- GIT-1: A repository is configured with a URL (HTTPS or SSH), a branch or ref, an optional credential, and a sync interval.
- GIT-2: Sync triggers (D-051): the interval, a manual "sync now", and an inbound **push webhook** at `POST /api/v1/repositories/{id}/sync-hook`.
  - Auth: GitHub (`X-Hub-Signature-256`), Gitea (`X-Gitea-Signature`) HMAC, or GitLab (`X-Gitlab-Token`), using a per-repository secret.
  - A push to a branch other than the configured ref is acknowledged and ignored.
  - Hook-triggered syncs are debounced (pushes in quick succession result in one sync).
- GIT-3: The server keeps a local mirror. Workers receive the repo content for an execution pinned to a commit SHA, so every execution is reproducible.
- GIT-4: Resource discovery (D-051): every `*.yaml`/`*.yml` file under the repository's resource directory (default `.command-control/`, configurable per repository) is parsed as one or more resources in the D-045 envelope (`Job`, `Inventory`, `Schedule`, `Webhook`, `ChainRule`). Files outside that directory are never parsed as resources. Playbooks, scripts and Ansible inventory files can live anywhere in the repo and are referenced by path.

  ```
  repo/
    .command-control/
      jobs/restart.yaml
      inventories/prod.yaml
      schedules.yaml
    playbooks/site.yml
    scripts/healthcheck.sh
    inventory/hosts.ini
  ```
- GIT-5: Reconciliation: resources that are new, changed or removed in the repo are created, updated or deleted in the DB. Resources keep `source: git:<repo>@<sha>`.
- GIT-6: A sync is all-or-nothing per repository. If any file fails validation, nothing is applied, and the error is shown with the file and line.
- GIT-7: Each sync is recorded (commit, author, diff summary, result).

## Editing Git-sourced resources (D-018)

- GIT-8: Resources with `source: git:*` are **read-only** in the UI and API. Mutations return `409 Conflict`.
- GIT-9: The UI shows the rendered YAML, the commit SHA, a link to the file in the repo's web UI (when the URL is recognizable: GitHub, GitLab, Gitea, Bitbucket), and a "sync now" button.
- GIT-10: Running, scheduling (for schedules defined in the DB) and viewing history are unaffected. Only the definition is locked.
- GIT-11: To take ownership of a resource, a user can **detach** it, which converts it to `source: local`. The YAML must then be deleted from the repo, or the next sync fails with a conflict *(proposed)*.
- GIT-12: If two repositories (or a repo and a local resource) define the same name, the sync fails for the newer definition. There are no silent overwrites.

## Post-sync actions

After a successful sync that changes the commit, the server queues inventory sync system executions for any Ansible-file inventories in that repo (D-024).

## Security notes

- Repo credentials use the standard credential store.
- Scripts from repos run with the job's credentials. Whoever can push to a synced repo can effectively run code, which must be stated clearly in the docs and the UI.
