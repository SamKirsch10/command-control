# command-control

An open-source automation and job runner: run ad-hoc and scheduled commands, scripts and
Ansible playbooks across your servers over SSH, and follow their output live in a web UI.

**Documentation: <https://samkirsch10.github.io/command-control/>** (source in
[`docs/`](docs/README.md)). The design spec is in [`sdd/`](sdd/main.md).

> **Status:** early development. See the [roadmap](sdd/roadmap.md).

## Features

- [Jobs](docs/guides/jobs.md) of `command`, `script` and [Ansible](docs/guides/ansible.md)
  steps, run over SSH against [inventories](docs/guides/inventories.md), with live output
- [Remote workers](docs/guides/remote-workers.md) that connect out to the server, so other
  networks need no inbound access
- Jobs and inventories defined in [Git repositories](docs/guides/git-repositories.md)
- [Schedules](docs/guides/schedules.md), [webhooks](docs/guides/webhooks.md) and
  [job chaining](docs/guides/job-chaining.md)
- [Projects and roles](docs/guides/users-and-projects.md),
  [single sign-on](docs/operations/single-sign-on.md) and an
  [audit log](docs/operations/audit-log.md)
- A [client CLI](docs/reference/cli.md) and [REST API](docs/reference/api.md)
- [Several servers](docs/operations/deployment.md#several-servers) sharing Postgres

## Quick start

Download a binary from [Releases](https://github.com/samkirsch10/command-control/releases),
or build one with `make build`, then:

```sh
command-control standalone --log-format text
```

Sign in at http://localhost:8080 as `admin` with the password logged on first start. See the
[quick start](docs/getting-started/quick-start.md) for what to do next.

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

### Releasing

Push a `v*` tag from main. [`release.yml`](.github/workflows/release.yml) builds the binaries
with GoReleaser and creates the GitHub release, and [`ee.yml`](.github/workflows/ee.yml)
publishes the execution environment image as `:<tag>` and `:latest`. Every push to main
publishes the image as `:dev`.

## License

[Apache-2.0](LICENSE). Redistributions must keep the [`NOTICE`](NOTICE) file.
