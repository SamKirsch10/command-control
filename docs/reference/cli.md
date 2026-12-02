---
title: Command line
weight: 2
description: The command-control binary's commands, from run modes to the client CLI.
---

# Command line

One binary does everything: it runs the server and workers, administers the database, and is
a client for a server's API.

## Client commands

Client commands talk to a server over its REST API, as you.

### Logging in

```sh
command-control login https://cc.example.com          # asks for username and password
command-control login https://cc.example.com -p web   # and sets a default project
command-control whoami
command-control logout                                # deletes the token, on the server too
```

`login` signs in with a password and creates an API token named after this machine. If you
sign in through single sign-on, create a token on the web UI's **Account** page and use
`--token-stdin` instead. It stores the server URL,
the token and the default project in `~/.config/command-control/cli.yaml` (mode 0600; set
`COMMAND_CONTROL_CLI_CONFIG` or `XDG_CONFIG_HOME` to move it). To use a token you created
yourself: `command-control login <url> --token-stdin < token.txt`. For scripts,
`--password-stdin` reads the password from stdin.

Every client command also takes `--server`, `--token` and `-p/--project`, or reads
`COMMAND_CONTROL_SERVER`, `COMMAND_CONTROL_TOKEN` and `COMMAND_CONTROL_PROJECT`, which beat
the stored login. That's convenient in CI:

```sh
export COMMAND_CONTROL_SERVER=https://cc.example.com COMMAND_CONTROL_TOKEN=cmdctl_...
command-control job run -p web deploy --opt version=1.4.2 --follow
```

### Commands

| Command | What it does |
|---------|--------------|
| `project list` | Projects you can see (the default is marked `*`). |
| `project use <project>` | Set the default project. |
| `job list` | A project's jobs. |
| `job get <job>` | A job's targets, options and steps. |
| `job run <job> [--opt name=value …] [-f]` | Run a job. Repeat `--opt`; repeat a name for several values. `-f` follows. |
| `exec list [--job j] [--status s] [--limit n]` | Recent executions, newest first. |
| `exec get <id>` | Status, options, outputs, per-node results and chained runs. |
| `exec logs <id> [-f]` | The output; `-f` keeps streaming until it finishes. |
| `exec cancel <id>` | Cancel a queued or running execution. |
| `exec retry <id> [--failed-only] [-f]` | Run a finished ad-hoc command again. |
| `run -i <inventory> [--filter expr] -- <command>` | An ad-hoc command; follows by default (`--detach` doesn't). Also `--parallelism`, `--timeout`, `--become`. |
| `inventory list` | A project's inventories. |
| `node list -i <inventory> [--filter expr]` | Nodes, filtered with a [node filter](../guides/node-filters.md). |
| `repo list` | Repositories and their last sync. |
| `repo sync <repository> [--adopt]` | Sync now and show what changed (exits 1 if the sync failed). `--adopt` takes over local resources the repository defines ([details](../guides/git-repositories.md#moving-existing-jobs-into-a-repository)). |
| `schedule list`, `webhook list`, `chain-rule list` | Triggers. |
| `apply -f <file\|dir> [--dry-run] [--diff]` | Create or update resources from YAML; see below. |
| `export [kind/name ...]` | Write resources as YAML for `apply` or a repository: all, kinds (`jobs`) or named ones (`job/Deploy`). |
| `audit list [--actor a] [--action a] [--resource r] [-p project]` | The [audit log](../operations/audit-log.md), for admins. |

Listings print a table; add `-o json` or `-o yaml` for the API's data.

### Following runs

`job run -f`, `run` and `exec logs -f` stream the output as it happens. Lines from command and
script steps start with the node name (`web-01 | …`); Ansible names hosts itself; messages from
command-control itself start with `[command-control]`. If the connection drops, it reconnects
and resumes where it left off.

Exit codes, for CI:

| Code | Meaning |
|------|---------|
| 0 | The execution succeeded. |
| 1 | The command itself failed (bad arguments, not logged in, an API error). |
| 2 | The execution finished, but not successfully (failed, canceled, timed out or lost). |
| 130 | You pressed Ctrl-C. Only following stops; the execution goes on. |

### apply

`apply` creates or updates jobs, inventories, schedules, webhooks and chain rules from the
same YAML as [Git repositories](../guides/git-repositories.md):

```sh
command-control apply -f ./resources/ --dry-run --diff   # show what would change
command-control apply -f ./resources/
command-control apply -p web -f job.yaml
cat job.yaml | command-control apply -p web -f -
```

- Directories are read recursively for `*.yaml` and `*.yml` files.
- It's **all or nothing**: everything is validated first, with problems pointing at file and
  line, and nothing changes unless all of it is valid.
- It never deletes, and refuses resources defined in a repository.
- Resources that wouldn't change are reported `unchanged` and left alone.
- The project comes from `-p`, else from the files' `metadata.project`, else the default.
- Files a job uses (playbooks, scripts) must name their `repository:`, since an applied job
  isn't defined in one.
- A webhook applied without `auth.credential` gets a generated secret, printed once.

## Run modes

| Command | What it does |
|---------|--------------|
| `command-control standalone` | Server plus built-in worker in one process. |
| `command-control server` | Web UI, API, scheduler and worker gateway. |
| `command-control worker` | A remote worker. Needs `--server` (the gateway, `host:8443`) and, on first start, a join token. |

These take the [configuration](configuration.md) flags (`--config`, `--data-dir`, …).

## Administration

These work directly on the database, so run them where the server's configuration is.

| Command | What it does |
|---------|--------------|
| `command-control migrate` | Apply pending database migrations. |
| `command-control migrate status` | Show which migrations are applied. |
| `command-control admin user create <name> [--admin] [--display-name …] [--password-stdin]` | Create a user. Without `--password-stdin` it asks for the password. |
| `command-control admin user set-password <name> [--password-stdin]` | Set a password and sign the user out everywhere. |
| `command-control admin user list` | List users. |
| `command-control admin secrets generate-key` | Print a new master key. |
| `command-control admin secrets rewrap` | Re-encrypt every secret with the current master key, after [rotating it](../operations/security.md#rotating-it). |
| `command-control worker token create [--labels k=v] [--ttl 1h] [--uses 1] [--description …]` | Create a join token and print it (once). `--uses 0` allows any number of workers. |
| `command-control worker token list` | List join tokens. |
| `command-control worker token revoke <id>` | Revoke a join token. |
| `command-control config show [worker]` | Print the effective configuration, secrets redacted, with each value's source. |
| `command-control version` | Print the version, commit and build date. |

`command-control completion bash|zsh|fish|powershell` prints shell completion.
