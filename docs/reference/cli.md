---
title: Command line
description: The command-control binary's commands.
---

# Command line

One binary does everything. Every command takes the [configuration](configuration.md)
flags (`--config`, `--data-dir`, `--database-dsn`, …) where they apply.

| Command | What it does |
|---------|--------------|
| `command-control standalone` | Server plus built-in worker in one process. |
| `command-control server` | Web UI, API, scheduler and worker gateway. |
| `command-control worker` | A remote worker. Needs `--server` and, on first start, a join token. |
| `command-control migrate` | Apply pending database migrations. |
| `command-control migrate status` | Show which migrations are applied. |
| `command-control admin user create <name> [--admin] [--display-name …] [--password-stdin]` | Create a user directly in the database. Without `--password-stdin` it asks for the password. |
| `command-control admin user set-password <name> [--password-stdin]` | Set a password and sign the user out everywhere. |
| `command-control admin user list` | List users. |
| `command-control admin secrets generate-key` | Print a new master key. |
| `command-control admin secrets rewrap` | Re-encrypt every secret with the current master key, after [rotating it](../operations/security.md#rotating-it). |
| `command-control worker token create [--labels k=v] [--ttl 1h] [--uses 1] [--description …]` | Create a join token and print it (once). `--uses 0` allows any number of workers. |
| `command-control worker token list` | List join tokens. |
| `command-control worker token revoke <id>` | Revoke a join token. |
| `command-control config show [worker]` | Print the effective configuration, secrets redacted, with each value's source. |
| `command-control version` | Print the version, commit and build date. |

The `admin` and `worker token` commands work directly on the database, so run them where the
server's configuration is (they need its database and master key).

A client CLI for day-to-day work (`job run --follow`, `exec logs`, `apply -f`) is planned;
until then, use the [REST API](api.md).
