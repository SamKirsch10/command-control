# Git Sync

Repositories make "jobs-as-code" possible (D-004), and also supply playbooks, scripts and Ansible inventory files.

## Requirements

- GIT-1: A repository is configured with a URL (HTTPS or SSH), a branch or ref, an optional credential, and a sync interval.
- GIT-2: Sync triggers: the interval, a manual "sync now", and an inbound push webhook *(proposed)*.
- GIT-3: The server keeps a local mirror. Workers receive the repo content for an execution pinned to a commit SHA, so every execution is reproducible.
- GIT-4: Resource discovery: YAML files under a configurable directory (default `.command-control/`) with `apiVersion: command-control/v1` are parsed as resources (`Job`, `Inventory`, `Schedule`, `Webhook` *(proposed)*).
- GIT-5: Reconciliation: resources that are new, changed or removed in the repo are created, updated or deleted in the DB. Resources keep `source: git:<repo>@<sha>`.
- GIT-6: A sync is all-or-nothing per repository. If any file fails validation, nothing is applied, and the error is shown with the file and line.
- GIT-7: Each sync is recorded (commit, author, diff summary, result).

## Editing Git-sourced resources

Open (Q-003). Options:
1. Read-only in the UI, so all edits go through Git (simplest, and Git stays the single source of truth).
2. Editable, with the change overriding until the next sync.
3. Editable, with the UI committing back to the repo.

## Security notes

- Repo credentials use the standard credential store.
- Scripts from repos run with the job's credentials. Whoever can push to a synced repo can effectively run code, which must be stated clearly in the docs and the UI.
