# Configuration (D-030)

## Sources and precedence

Lowest to highest priority:

1. Built-in defaults
2. Config file (YAML)
3. Environment variables `COMMAND_CONTROL_*`
4. Command-line flags

- CFG-1: The config file is located from `--config <path>`, then `$COMMAND_CONTROL_CONFIG`, then `./command-control.yaml`, then `/etc/command-control/config.yaml`. The first one found wins. Running without a file is valid (zero-config standalone).
- CFG-2: Env var names are derived from the YAML path: uppercase, with `.` replaced by `_` and a `COMMAND_CONTROL_` prefix. For example, `database.dsn` becomes `COMMAND_CONTROL_DATABASE_DSN`.
- CFG-3: Any secret-bearing setting also accepts a `_FILE` variant whose value is read from a file (for Docker and Kubernetes secrets). For example, `COMMAND_CONTROL_SECRETS_MASTER_KEY_FILE=/run/secrets/master_key`. Setting both forms is an error.
- CFG-4: Unknown keys in the config file are a startup error (to catch typos).
- CFG-5: `command-control config show` (server and standalone) and `command-control config show worker` print the effective configuration with secrets redacted and the source of each value (`default`, `file`, `env:<NAME>`, `flag:--<name>`).
- CFG-7: Every config key also has a flag derived from its path: `.` and `_` become `-`, so `database.auto_migrate` becomes `--database-auto-migrate`.
- CFG-8: With no config, `data_dir` defaults to `./data` in every mode, and the SQLite database defaults to `<data_dir>/command-control.db`.
- CFG-6: Settings that operators change at runtime (retention, default EE image, etc.) live in the **database** and are edited in the Admin UI. The config file covers bootstrap and infrastructure only *(proposed split)*. The OIDC provider is in the config file (D-097).

## Implementation status

Keys join the config schema as their milestone lands, and unknown keys are rejected (CFG-4). Implemented so far (milestones 1–10):
- **Server and standalone:** `data_dir`, `http.listen`, `http.public_url`, `http.tls.cert_file`, `http.tls.key_file`, `grpc.listen`, `grpc.ca.cert_file`, `grpc.ca.key_file`, `grpc.worker_cert_ttl` (720h), `grpc.heartbeat_grace` (5m), `grpc.lease_timeout` (1m), `database.dsn`, `database.auto_migrate`, `auth.session_key`, `auth.session_ttl` (12h), `auth.session_max_age` (168h), `auth.bootstrap_admin_password`, `auth.local_login` (true), `auth.oidc.issuer`, `auth.oidc.client_id`, `auth.oidc.client_secret`, `auth.oidc.display_name`, `auth.oidc.scopes` (`openid,profile,email`), `auth.oidc.username_claim` (`preferred_username`), `auth.oidc.groups_claim` (`groups`), `secrets.master_key`, `secrets.master_key_file`, `secrets.previous_master_key_files`, `ansible.*` (for the embedded worker), `webhooks.rate_limit` (60 a minute per webhook; 0 turns it off, D-093), `webhooks.burst` (20), `log.level`, `log.format`, `metrics.listen`.
- **Worker:** `data_dir`, `server`, `join_token` or `join_token_file`, `name`, `labels`, `capacity`, `drain_timeout` (30s), `ansible.container_runtime`, `ansible.default_image`, `ansible.container_network`, `ansible.playbook_roots`, `log.*`, `metrics.listen` (default `:9091`, serving `/metrics`, `/healthz` and `/readyz`).

The examples below show the target schema, including keys for later milestones (`logs`).

## Example: server

```yaml
# /etc/command-control/config.yaml
data_dir: /var/lib/command-control

http:
  listen: ":8080"
  public_url: https://command-control.example.com
  tls:                       # omit when terminating TLS at a proxy
    cert_file: /etc/command-control/tls.crt
    key_file:  /etc/command-control/tls.key

grpc:
  listen: ":8443"            # worker gateway, mTLS; "" turns remote workers off (standalone)
  worker_cert_ttl: 720h      # worker certificates; renewed at 2/3
  heartbeat_grace: 5m        # a disconnected worker's executions become lost after this
  lease_timeout: 1m          # a lease the worker doesn't confirm is queued again
  ca:                        # default: the built-in CA, stored in the database (D-084)
    cert_file: /etc/command-control/ca.crt
    key_file:  /etc/command-control/ca.key

database:
  dsn: postgres://command_control:secret@db:5432/command_control?sslmode=require
  # dsn: sqlite:///var/lib/command-control/command-control.db
  auto_migrate: true

secrets:
  master_key_file: /run/secrets/master_key

auth:
  local_login: true          # false: passwords only for global admins (break-glass)
  oidc:                      # single sign-on (D-097); needs http.public_url
    issuer: https://idp.example.com/realms/main
    client_id: command-control
    client_secret: ...       # or COMMAND_CONTROL_AUTH_OIDC_CLIENT_SECRET_FILE
    display_name: Example SSO
    scopes: [openid, profile, email, groups]
    username_claim: preferred_username
    groups_claim: groups

logs:
  store: s3                  # db | filesystem | s3
  s3:
    endpoint: https://s3.us-east-1.amazonaws.com
    bucket: command-control-logs
    prefix: executions/

webhooks:
  rate_limit: 60             # authenticated requests a minute per job webhook; 0 = no limit
  burst: 20                  # requests accepted at once before the limit applies

log:
  level: info                # debug | info | warn | error
  format: json               # json | text

metrics:
  listen: ":9090"            # empty = serve /metrics on the http listener
```

## Example: worker

```yaml
server: command-control.example.com:8443
join_token_file: /run/secrets/join_token   # only used for first enrollment (or join_token / COMMAND_CONTROL_JOIN_TOKEN)
data_dir: /var/lib/command-control-worker
name: worker-dmz-1
labels:
  zone: dmz
capacity: 4
ansible:
  container_runtime: auto     # auto (podman, then docker) | podman | docker | nerdctl
  default_image: ghcr.io/samkirsch10/command-control-ee:latest  # the default EE (D-028)
  container_network: ""       # e.g. host; empty uses the runtime's default
  playbook_roots: []          # directories playbooks must be in (D-081); empty allows any path
```

The server keeps Git mirrors and commit snapshots under `<data_dir>/git/`. Workers keep run workspaces in `<data_dir>/runs/`, unpacked repository commits in `<data_dir>/repos/`, and undelivered reports in `<data_dir>/buffer/`.
