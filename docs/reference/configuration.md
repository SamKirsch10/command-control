---
title: Configuration reference
weight: 1
description: Every setting, its default, and how to set it.
---

# Configuration reference

## Where settings come from

Later sources win: **built-in defaults < config file < environment variables < flags**.

- **Config file:** YAML, from `--config` (or `COMMAND_CONTROL_CONFIG`), else
  `./command-control.yaml`, else `/etc/command-control/config.yaml`. Unknown keys are an error,
  to catch typos.
- **Environment:** `COMMAND_CONTROL_` plus the key in upper case with `.` as `_`:
  `database.dsn` is `COMMAND_CONTROL_DATABASE_DSN`.
- **Flags:** the key with `.` and `_` as `-`: `--database-dsn`.
- **Secrets** (`database.dsn`, `auth.session_key`, `auth.bootstrap_admin_password`,
  `secrets.master_key`, the worker's `join_token`) can also be read from a file named by the
  variable with `_FILE` appended: `COMMAND_CONTROL_DATABASE_DSN_FILE=/run/secrets/dsn`.

`command-control config show` (or `config show worker`) prints the effective settings, with
secrets redacted and where each value came from.

Durations are written like `30s`, `5m`, `12h`.

## Server and standalone

Some settings live in the database instead, because they change at run time and every server
shares them. Admins set them on **Settings** (in the menu at the top right) or through the API:
[single sign-on](../operations/single-sign-on.md), [audit log retention](../operations/audit-log.md#retention)
and [execution retention](../operations/backup-and-upgrades.md#retention).

| Key | Default | Meaning |
|-----|---------|---------|
| `data_dir` | `./data` | Local state: SQLite database, master key, logs, Git mirrors. |
| `http.listen` | `:8080` | UI, API and webhooks. |
| `http.public_url` | | The URL people use, such as `https://cc.example.com`. Used for secure cookies, cross-origin checks and URLs shown in the UI. |
| `http.tls.cert_file`, `http.tls.key_file` | | Serve HTTPS directly. Omit when a proxy terminates TLS. |
| `grpc.listen` | `:8443` | Worker gateway (mutual TLS). `""` turns remote workers off. |
| `grpc.ca.cert_file`, `grpc.ca.key_file` | | Use your own worker CA instead of the built-in one. |
| `grpc.worker_cert_ttl` | `720h` | Worker certificate lifetime; workers renew at two thirds. At least 1h. |
| `grpc.heartbeat_grace` | `5m` | How long a disconnected worker's runs keep going before they're marked lost. At least 30s. |
| `grpc.lease_timeout` | `1m` | How long a worker has to start a run it claimed before it's queued again. At least 10s. |
| `database.dsn` | SQLite in `data_dir` | `sqlite:///path/to.db` or `postgres://…`. Secret. |
| `database.auto_migrate` | `true` | Apply migrations on startup. If `false`, the server won't start with pending migrations. |
| `auth.session_key` | generated, stored in the DB | Base64 key (32+ bytes) that signs session cookies. Secret. |
| `auth.session_ttl` | `12h` | Idle session lifetime; sessions in use are renewed. |
| `auth.session_max_age` | `168h` | Absolute session lifetime. |
| `auth.bootstrap_admin_password` | generated, logged once | Password for the `admin` user created on first start. Secret. |
| `secrets.master_key` | | Base64 32-byte master key. Prefer `master_key_file`. Secret. |
| `secrets.master_key_file` | `data_dir/master.key` (SQLite, generated) | File with the master key. Required with Postgres. |
| `secrets.previous_master_key_files` | | Retired keys still needed during [rotation](../operations/security.md#rotating-it). |
| `ansible.*` | | The built-in worker's Ansible settings; see the worker table. |
| `logs.store` | `filesystem` | Where run output is kept: `filesystem` (in `data_dir`, one server), `db`, `s3` or `gcs`. See [Several servers](../operations/deployment.md#several-servers). |
| `logs.s3.endpoint`, `logs.s3.bucket` | | The S3 or S3-compatible service and bucket, such as `https://s3.us-east-1.amazonaws.com`. |
| `logs.s3.region`, `logs.s3.prefix` | | Bucket region, and a key prefix such as `executions/`. |
| `logs.s3.access_key_id`, `logs.s3.secret_access_key` | | Static keys (the secret is Secret; prefer `_FILE`). Without them: AWS environment variables, the shared credentials file, then the instance or container role. |
| `logs.s3.path_style` | `false` | Put the bucket in the URL path, as MinIO and most S3-compatible services want. |
| `logs.gcs.bucket`, `logs.gcs.prefix` | | Google Cloud Storage bucket and object name prefix. |
| `logs.gcs.credentials_file` | | A service account key file. Without one, Application Default Credentials (`GOOGLE_APPLICATION_CREDENTIALS`, workload identity, the VM's service account). |
| `webhooks.rate_limit` | `60` | Authenticated requests a minute each webhook accepts. `0` turns the limit off. |
| `webhooks.burst` | `20` | Requests accepted at once before the rate applies. |
| `log.level` | `info` | `debug`, `info`, `warn` or `error`. |
| `log.format` | `json` | `json` or `text`. |
| `metrics.listen` | | A separate address for `/metrics`. Empty: serve it on `http.listen`. |

## Worker

| Key | Default | Meaning |
|-----|---------|---------|
| `server` | | The server's worker gateway, `host:port`. |
| `join_token`, `join_token_file` | | Join token for the first start (enrollment). Prefer the file. Secret. |
| `name` | the hostname | Worker name, unique per server. |
| `labels` | | Labels for `worker_selector`, as `k=v,k2=v2` (a map in YAML). |
| `capacity` | `4` | Executions it runs at once. |
| `drain_timeout` | `30s` | On shutdown, how long running executions get to finish. |
| `data_dir` | `./data/worker` | Certificate, run workspaces, buffered reports. |
| `ansible.container_runtime` | `auto` | `auto` (podman, then docker), `podman`, `docker` or `nerdctl`. |
| `ansible.default_image` | `ghcr.io/samkirsch10/command-control-ee:latest` | Image for container runs that name none. |
| `ansible.container_network` | | Container network, such as `host`. Empty: the runtime's default. |
| `ansible.playbook_roots` | | Directories playbooks given as worker paths must be in. Empty: any. |
| `log.level`, `log.format` | `info`, `json` | As for the server. |
| `metrics.listen` | `:9091` | `/metrics`, `/healthz` and `/readyz`. |

## Examples

```yaml
# server
data_dir: /var/lib/command-control
http:
  listen: ":8080"
  public_url: https://cc.example.com
grpc:
  listen: ":8443"
database:
  dsn: postgres://command_control@db:5432/command_control?sslmode=require
secrets:
  master_key_file: /run/secrets/master_key
webhooks:
  rate_limit: 120
log:
  level: info
```

```yaml
# worker
server: cc.example.com:8443
join_token_file: /run/secrets/join_token
name: dmz-1
labels:
  zone: dmz
capacity: 4
data_dir: /var/lib/command-control-worker
ansible:
  container_runtime: podman
```
