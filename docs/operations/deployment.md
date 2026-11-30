---
title: Deployment
description: Run command-control on one machine, or as a server with remote workers.
---

# Deployment

## Standalone

One process: the web UI, the API, the scheduler and a built-in worker, with SQLite.

```sh
command-control standalone --config /etc/command-control/config.yaml
```

```yaml
# /etc/command-control/config.yaml
data_dir: /var/lib/command-control
http:
  listen: ":8080"
  public_url: https://cc.example.com
secrets:
  master_key_file: /etc/command-control/master.key
```

The built-in worker runs jobs as the user command-control runs as. Install `ansible-core`,
or podman or docker, on the machine for Ansible steps. Standalone mode also accepts remote
workers on the worker gateway (`grpc.listen`, default `:8443`); set `grpc.listen: ""` to
turn that off.

## Server with remote workers

`command-control server` runs everything except the built-in worker, so jobs run only on
[remote workers](../guides/remote-workers.md). Open the worker gateway port (8443) to the
workers; they connect out to it, and the server needs no access to their networks.

## Postgres

SQLite suits a single server. For several server replicas use Postgres:

```yaml
database:
  dsn: postgres://command_control:<password>@db:5432/command_control?sslmode=require
secrets:
  master_key_file: /run/secrets/master_key    # required with Postgres, shared by all replicas
```

Prefer `COMMAND_CONTROL_DATABASE_DSN_FILE` (or the environment variable) to keep the password
out of the config file. Migrations run on startup unless `database.auto_migrate: false`;
then run `command-control migrate` yourself.

Running several replicas is not fully supported yet: concurrency limits and live output
across replicas arrive with the high-availability work.

## TLS and reverse proxies

Either terminate TLS at a reverse proxy, or let command-control serve it:

```yaml
http:
  tls:
    cert_file: /etc/command-control/tls.crt
    key_file: /etc/command-control/tls.key
```

Set `http.public_url` to the address people use. It makes session cookies `Secure` when it's
`https`, it's trusted for the browser's cross-origin checks, and it's used in the URLs the
UI shows (webhooks, for example). Live output uses server-sent events, which a proxy must not
buffer. The server sends `X-Accel-Buffering: no`, which nginx honors; configure other proxies
to pass streams through.

The worker gateway does its own mutual TLS with a built-in certificate authority; don't
terminate it at a proxy. Pass TCP through instead.

## Files on disk

| Path (under `data_dir`) | Holds |
|-------------------------|-------|
| `command-control.db` | The SQLite database (when not using Postgres) |
| `master.key` | The generated master key (SQLite only, when none is configured) |
| `logs/` | Execution output (gzipped when finished) |
| `git/` | Repository mirrors and commit snapshots |
| Worker: `worker.pem`, `ca.crt` | The worker's certificate and key, and the server CA |
| Worker: `runs/`, `repos/`, `buffer/` | Run workspaces (removed after each run), unpacked commits, undelivered reports |

## Ports

| Port | What |
|------|------|
| 8080 (`http.listen`) | Web UI, REST API, webhooks, `/healthz`, `/readyz`, `/metrics` |
| 8443 (`grpc.listen`) | Worker gateway (mTLS) |
| `metrics.listen` | Optional separate listener for `/metrics` |
| 9091 (worker `metrics.listen`) | A worker's `/metrics`, `/healthz`, `/readyz` |
