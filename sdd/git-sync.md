# Git Sync

Repositories make "jobs-as-code" possible (D-004), and also supply playbooks, scripts and Ansible inventory files.

*Implemented in milestone 7* (D-087): a repository belongs to one project and is managed by project admins (`repository:manage`); editors can sync it. The server mirrors it with go-git under `<data_dir>/git/` and checks the configured branch or tag. URLs are `https://`, `ssh://` or `git@host:path`; paths on the server are refused. SSH access uses a `git` credential's key, with the Git host's key trusted on first use and recorded with the project's host keys (D-020); HTTPS uses its token.

## Requirements

- GIT-1: A repository is configured with a URL (HTTPS or SSH), a branch or ref, an optional credential, and a sync interval.
- GIT-2: Sync triggers (D-051): the interval (default 5m; 0 turns it off), a manual "sync now", and an inbound **push webhook** at `POST /api/v1/repositories/{id}/sync-hook`. Interval syncs that find no new commit aren't recorded.
  - Auth: GitHub (`X-Hub-Signature-256`), Gitea (`X-Gitea-Signature`) HMAC, or GitLab (`X-Gitlab-Token`), using a per-repository secret. The secret is generated, shown once (on creation or rotation), and stored sealed with the master key. The endpoint is a plain HTTP route outside the generated API: it authenticates with the signature, not a user.
  - A push to a branch other than the configured ref is acknowledged and ignored.
  - Hook-triggered syncs are debounced: pushes within 3s of each other result in one sync.
- GIT-3: The server keeps a local mirror. Executions pin the commits of the repositories they use when they are queued (the last successfully synced commit). Workers fetch a snapshot of exactly those commits from the server, through the worker gateway or in-process, and cache it per commit; they need no Git access (D-087). A worker gets only commits its own executions pinned.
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
- GIT-5: Reconciliation: resources that are new, changed or removed in the repo are created, updated or deleted in the DB. Resources record their origin (repository, file, commit of their last change). `metadata.project` may be omitted; if set, it must be the repository's project. Jobs may target inventories defined in the same commit.
- GIT-6: A sync is all-or-nothing per repository. If any file fails validation, nothing is applied, and the errors are shown with file and line (up to 25). The repository keeps its last good commit, which new executions keep using. Validation is the same as in the UI, plus: playbook and script paths in the repository must exist at the commit.
- GIT-7: Each sync is recorded (commit, author, diff summary, result).

## Editing Git-sourced resources (D-018)

- GIT-8: Resources with `source: git:*` are **read-only** in the UI and API. Mutations return `409 Conflict` (`POST /projects/{p}/apply` rejects them with `400`). Git-defined jobs can still be opened in the editor to validate and download a patched repository YAML file (D-113), and local resources can be attached via `sync --adopt` (D-112).
- GIT-9: The UI shows the rendered YAML, the commit SHA, a link to the repository page inside `command-control`, and a Detach action.
- GIT-10: Running, scheduling (for schedules defined in the DB) and viewing history are unaffected. Only the definition is locked.
- GIT-11: To take ownership of a resource, a user can **detach** it, which makes it local. The YAML must then be deleted from the repo, or the next sync fails with a conflict.
- GIT-12: If two repositories (or a repo and a local resource) define the same name, the sync fails for the newer definition. There are no silent overwrites.
- GIT-13: Schedules, webhooks and chain rules can target jobs from the same commit or from elsewhere in the project. Webhooks defined in Git read their secret from a generic credential (`auth.credential`); their URL is generated on the first sync and kept afterwards. Chain rules are checked for cycles together with the project's other rules. A schedule whose timing didn't change keeps its next fire time across syncs.

## Post-sync actions

After a successful sync that changes the commit, the server queues inventory sync system executions for the Ansible inventories that read files from that repository, and for Ansible inventories whose definition the sync created or changed (D-024).

Deleting a repository deletes the jobs, inventories, schedules, webhooks and chain rules it defines (executions are kept). It is refused while other jobs or inventories use it by name.

## Security notes

- Repo credentials use the standard credential store.
- Scripts from repos run with the job's credentials. Whoever can push to a synced repo can effectively run code, which must be stated clearly in the docs and the UI.
