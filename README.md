# command-control

An open-source automation and job runner: run ad-hoc and scheduled commands, scripts and
Ansible playbooks across your servers over SSH, and follow their output live in a web UI.

> **Status:** early development. Milestones 1–4 are done: users, RBAC, encrypted credentials,
> static inventories, and **running jobs over SSH**: a forms + YAML job editor, ad-hoc
> commands, live output in the browser, and per-node/per-step results. `standalone` mode
> runs jobs with its embedded worker; remote workers are next. See [`sdd/roadmap.md`](sdd/roadmap.md).

The full spec lives in [`sdd/`](sdd/main.md).

## Quick start

```sh
make build
./bin/command-control standalone --log-format text
```

With no configuration, `standalone` stores everything under `./data` (SQLite). On first start it
creates an `admin` user and logs its generated password once, and generates `./data/master.key`,
which encrypts credentials: **back it up**. Sign in at http://localhost:8080.

The REST API lives under `/api/v1` (spec: [`api/openapi.yaml`](api/openapi.yaml), also served at
`/api/v1/openapi.yaml`). Create a token, then use it:

```sh
curl -c cookies -d 'username=admin&password=...' localhost:8080/login        # sign in
curl -b cookies -H 'Content-Type: application/json' -d '{"name":"cli"}' \
  localhost:8080/api/v1/me/tokens                                           # returns "secret"
curl -H "Authorization: Bearer cmdctl_..." localhost:8080/api/v1/projects
```

Headless setup: set `COMMAND_CONTROL_AUTH_BOOTSTRAP_ADMIN_PASSWORD(_FILE)`, or create users offline
with `command-control admin user create <name> --admin`.

## Run modes

| Command | Purpose |
|---------|---------|
| `command-control server` | API/UI server (SQLite or Postgres) |
| `command-control worker` | Worker that executes jobs leased from a server |
| `command-control standalone` | Server plus embedded worker in one process |
| `command-control migrate [status]` | Apply or inspect database migrations |
| `command-control admin user create\|set-password\|list` | Offline user management (direct DB access) |
| `command-control admin secrets generate-key\|rewrap` | Create a master key; re-encrypt after rotating it |
| `command-control config show [worker]` | Print effective config and where each value came from |
| `command-control version` | Print build information |

## Remote workers

Workers in other networks connect out to the server's worker gateway (`:8443`, mTLS), so
they need no inbound access. Create a join token on the **Workers** page (admins) or with
the CLI on the server, then start the worker with it; it enrolls on first start:

```sh
command-control worker token create --labels zone=dmz > token     # on the server
COMMAND_CONTROL_JOIN_TOKEN_FILE=./token \
  command-control worker --server server.example.com:8443 --name dmz-1  # on the worker
```

Jobs pick workers with `worker_selector` labels, and steps need matching capabilities
(`ssh`, `ansible-host`, `ansible-container`). A worker that loses its connection keeps
running and buffers its reports on disk until it reconnects.

## Ansible

Jobs can have `ansible` steps that run `ansible-playbook` on the worker against the job's
nodes. For now the playbook is a path on the worker (Git repositories come later):

```yaml
- name: Deploy
  ansible:
    playbook: /srv/ansible/site.yml   # its directory's ansible.cfg, roles/, group_vars/ apply
    extra_vars: { version: "${option.version}" }
```

The worker uses `ansible-playbook` from its PATH, or else runs the playbook in a container
(podman or docker) from the default execution environment image. `make ee` builds that
image locally from [`ee/`](ee/Dockerfile). Node attributes become host variables and tags
become groups. `set_stats` data becomes step outputs.

## Git repositories

Add a repository to a project (project admins, **Add repository** on the project page) and
command-control syncs it on an interval, on **Sync now**, or on a push webhook. Jobs and
inventories in `*.yaml` files under `.command-control/` are created, updated and deleted to
match, all or nothing, and are read-only in the UI (detach one to edit it there):

```yaml
apiVersion: command-control/v1
kind: Job
metadata: {name: deploy}
spec:
  targets: {inventory: prod}
  steps:
    - ansible: {playbook: playbooks/site.yml}   # from this repository
---
apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  kind: ansible-file              # nodes read by ansible-inventory on a worker
  repository: infra
  path: inventory/hosts.ini
```

Runs pin the synced commit, and workers fetch exactly that commit from the server, so they
need no access to the Git host.

## Configuration

Built-in defaults < YAML file < `COMMAND_CONTROL_*` env vars < flags. Every setting has all
three forms: `database.dsn` ⇔ `COMMAND_CONTROL_DATABASE_DSN` ⇔ `--database-dsn`. Secret
settings also accept `<NAME>_FILE`. See [`sdd/configuration.md`](sdd/configuration.md).

## Development

```sh
make test            # unit tests; Postgres tests skip without a DSN
make test-postgres   # Postgres store tests, DSN from env or .env.test (see .env.example)
make generate        # regenerate sqlc + OpenAPI code after editing SQL or api/openapi.yaml
make vendor-assets   # re-download vendored browser assets and verify their checksums
make ee              # build the execution environment image (podman or docker)
make test-ansible    # Ansible tests against a real ansible-playbook, plus the EE image if a container CLI exists
make all             # fmt-check, vet, test, build
```

Requires Go 1.27+. No cgo: SQLite uses `modernc.org/sqlite`, and sqlc runs as a pinned `go tool`.

## License

[Apache-2.0](LICENSE). Redistributions must keep the [`NOTICE`](NOTICE) file.
