# command-control

An open-source automation and job runner: run ad-hoc and scheduled commands, scripts and
Ansible playbooks across your servers over SSH, and follow their output live in a web UI.

> **Status:** early development, but milestones 1–10 of the [roadmap](sdd/roadmap.md) are done:
> users, projects and roles, encrypted credentials, inventories (static and Ansible),
> **jobs over SSH and Ansible** with live output, remote workers, jobs and inventories from
> Git, **triggers** (cron schedules, webhooks, job chaining), a **client CLI** with `apply`,
> **single sign-on** (OIDC) with groups, an **audit log**, history retention, and
> **several servers** sharing Postgres with output in the database, S3 or GCS.

User documentation lives in [`docs/`](docs/README.md) and is published at
<https://samkirsch10.github.io/command-control/>. The design spec is in [`sdd/`](sdd/main.md).

## Quick start

```sh
make build
./bin/command-control standalone --log-format text
```

With no configuration, `standalone` stores everything under `./data` (SQLite). On first start it
creates an `admin` user and logs its generated password once, and generates `./data/master.key`,
which encrypts credentials: **back it up**. Sign in at http://localhost:8080.

The same binary is a client for the server's API:

```sh
./bin/command-control login http://localhost:8080        # asks for username and password
./bin/command-control project use web
./bin/command-control job run restart-service --opt service=nginx --follow
./bin/command-control run -i production --filter 'tags:web' -- uptime
./bin/command-control apply -f .command-control/ --dry-run --diff
```

The REST API lives under `/api/v1`; browse it interactively at `/api/docs` (spec:
[`api/openapi.yaml`](api/openapi.yaml)). Tools use API tokens: `Authorization: Bearer cmdctl_...`.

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
| `command-control worker token create\|list\|revoke` | Join tokens for enrolling remote workers (direct DB access) |
| `command-control config show [worker]` | Print effective config and where each value came from |
| `command-control login\|job\|exec\|run\|apply\|…` | Client commands for a server's API (see [the CLI reference](docs/reference/cli.md)) |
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
nodes. The playbook comes from a [Git repository](#git-repositories), or is a path on the worker:

```yaml
- name: Deploy
  ansible:
    repository: infra                 # omit in a job defined in that repository
    playbook: playbooks/site.yml      # its directory's ansible.cfg, roles/, group_vars/ apply
    extra_vars: { version: "${option.version}" }
```

The worker uses `ansible-playbook` from its PATH, or else runs the playbook in a container
(podman or docker) from the default execution environment image. `make ee` builds that
image locally from [`ee/`](ee/Dockerfile). Node attributes become host variables and tags
become groups. `set_stats` data becomes step outputs.

Inventories can also come from Ansible: an `ansible-file` inventory reads a file or directory
in a repository, and an `ansible-plugin` inventory runs an inventory plugin (such as
`amazon.aws.aws_ec2` or `community.proxmox.proxmox`) and refreshes on an interval. Either way
`ansible-inventory` runs on a worker; hosts become nodes, groups become tags and host
variables become attributes. A plugin from a collection needs an image that has it (see the
comment at the top of [`ee/Dockerfile`](ee/Dockerfile)).

## Git repositories

Add a repository to a project (project admins, **Add repository** on the project's
**Repositories** page) and
command-control syncs it on an interval, on **Sync now**, or on a push webhook. Jobs,
inventories, schedules, webhooks and chain rules in `*.yaml` files under `.command-control/`
are created, updated and deleted to match, all or nothing, and are read-only in the UI
(detach one to edit it there):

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

## Triggers

Besides running jobs by hand, a job's page has a **Triggers** section:

- **Schedules:** cron expressions (`0 2 * * *`, `@hourly`) in a time zone, with fixed option
  values. The form previews the next runs. Fire times missed while the server was down are
  recorded, and skipped or (with `misfire: run-once`) caught up once.
- **Webhooks:** each gets a URL, `POST /api/v1/hooks/<token>`, authenticated with an HMAC-SHA256
  signature of the body (GitHub, Gitea) or the secret in a header (GitLab, `Bearer`). Filters
  decide which requests run the job, and options can come from the request:
  `${payload.after}`, `${header.X-GitHub-Event}`, `${query.env}`. Each webhook accepts 60
  requests a minute by default (`webhooks.rate_limit`); its page shows recent requests and why
  each one did or didn't run.
- **Chains:** run job B after job A succeeds, fails or either. B's options can use A's options
  and its declared outputs:

```yaml
apiVersion: command-control/v1
kind: Job
metadata: {name: build}
spec:
  targets: {inventory: build-hosts}
  steps:
    - id: version
      command: echo "::set-output version=$(git describe)"
  outputs:                          # what chained jobs can read
    version: ${steps.version.outputs.version}
---
apiVersion: command-control/v1
kind: ChainRule
metadata: {name: build-then-deploy}
spec:
  from: build
  to: deploy
  on: succeeded
  options: {version: "${parent.outputs.version}"}
```

Runs started by a trigger name it, and chained runs link to the run that started them.

## Access and administration

- **Projects and roles:** everything lives in a project, and people get a role in it
  (`viewer`, `operator`, `editor`, `project-admin`) directly or through a group. Project
  admins add people and groups on the project's **Members** page. Global admins can do
  everything, and manage accounts, groups and who else is a global admin on **Users & groups**. See [Users, projects and roles](docs/guides/users-and-projects.md).
- **Single sign-on:** OIDC (Okta, Entra ID, Google, Keycloak, Authentik, …), set up by an
  admin on **Settings**, with groups synced from the provider. See
  [Single sign-on](docs/operations/single-sign-on.md).
- **Audit log:** every change, sign-in and credential use, filterable on **Audit log** and
  with `command-control audit list`. See [Audit log](docs/operations/audit-log.md).
- **Retention:** keep runs for N days and/or the newest N per job (off by default), on
  **Settings**. See [Backups, retention and upgrades](docs/operations/backup-and-upgrades.md).

Admin pages (Users & groups, Workers, Settings, Audit log) and your account and API tokens are in the menu at
the top right.

## Several servers

With Postgres you can run several `command-control server` replicas behind a load balancer.
Schedules fire once, workers connect to any replica, and live output, cancels and
concurrency limits work across replicas. Run output must then be readable by every replica:

```yaml
database:
  dsn: postgres://command_control@db:5432/command_control?sslmode=require
secrets:
  master_key_file: /run/secrets/master_key   # the same key on every replica
logs:
  store: s3            # or gcs, or db to keep output in the database
  s3:
    endpoint: https://s3.eu-west-1.amazonaws.com
    bucket: acme-command-control
    prefix: executions/
```

See [Deployment](docs/operations/deployment.md#several-servers).

## Configuration

Built-in defaults < YAML file < `COMMAND_CONTROL_*` env vars < flags. Every setting has all
three forms: `database.dsn` ⇔ `COMMAND_CONTROL_DATABASE_DSN` ⇔ `--database-dsn`. Secret
settings also accept `<NAME>_FILE`. Settings that change at run time (single sign-on,
retention) live in the database and are set on **Settings**. See the
[configuration reference](docs/reference/configuration.md).

## Development

```sh
make test            # unit tests; Postgres tests skip without a DSN
make test-postgres   # Postgres store tests, DSN from env or .env.test (see .env.example)
make test-s3         # S3 log store tests against a throwaway SeaweedFS container (needs Docker)
make generate        # regenerate sqlc, OpenAPI and protobuf code after editing SQL, api/openapi.yaml or api/proto
make check-generated # fail if generated code is stale
make vendor-assets   # re-download vendored browser assets and verify their checksums
make ee              # build the execution environment image (podman or docker)
make test-ansible    # Ansible tests against a real ansible-playbook, plus the EE image if a container CLI exists
make docs-serve      # the documentation site at http://localhost:1313/command-control/ (installs Hugo into bin/)
make docs            # build it into site/public; broken links fail the build
make screenshots     # retake the docs' screenshots (docs/images, light and dark) with demo data; needs Chrome, Chromium, Brave or Edge
make demo            # run standalone with that demo data until Ctrl-C (sign in as admin / demo-admin-password)
make all             # fmt-check, vet, test, build
```

Requires Go 1.27+. No cgo: SQLite uses `modernc.org/sqlite`, and sqlc runs as a pinned `go tool`.

## License

[Apache-2.0](LICENSE). Redistributions must keep the [`NOTICE`](NOTICE) file.
