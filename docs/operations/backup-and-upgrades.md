---
title: Backups, retention and upgrades
weight: 5
description: What to back up, how long history is kept, and how upgrades and migrations work.
---

# Backups, retention and upgrades

## What to back up

| What | Why |
|------|-----|
| The database (SQLite file or Postgres) | Everything: projects, jobs, inventories, credentials (encrypted), history. |
| The master key | Without it, the credentials in the database can't be decrypted. Store it apart from the database backups. |
| `data_dir/logs/` | Execution output with `logs.store: filesystem`. Without it history remains but logs are empty. With `db` it is in the database; with `s3` or `gcs`, back up (or version) the bucket too. |

`data_dir/git/` is a cache and can be rebuilt by syncing. Workers can be re-enrolled with a
new join token, so their data directories don't need backups.

For SQLite, back up with SQLite's own online backup (for example `sqlite3 command-control.db
".backup backup.db"`) rather than copying the file while the server runs.

## Retention

By default command-control keeps every run forever. To limit history, set **Settings →
Execution history** (or `PUT /api/v1/settings/retention`):

- **Delete runs older than N days**
- **Keep the newest N runs per job**: this also limits each inventory's syncs, which add up
  quickly for plugin inventories that refresh every 15 minutes.

Finished runs past either limit are deleted, with their per-node results and output, within
the hour. Running and queued runs are never deleted; ad-hoc commands follow only the age
limit. The audit log has its own retention ([Audit log](audit-log.md#retention)).

## Upgrades

1. Back up (above).
2. Replace the binary and restart. Pending database migrations run on startup.

To control when migrations run, set `database.auto_migrate: false`; the server then refuses
to start while migrations are pending, and you run:

```sh
command-control migrate status
command-control migrate
```

Upgrade the server before its workers. command-control is in early development; read the
release notes for breaking changes until 1.0.
