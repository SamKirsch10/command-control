---
title: Installation
weight: 1
description: Build command-control and choose how to run it.
---

# Installation

command-control is a single, statically linked binary, `command-control`. The same binary is
the server, the worker, a combined standalone process and the admin tools.

## Download a release

Each [release](https://github.com/samkirsch10/command-control/releases) has binaries for
Linux and macOS (amd64 and arm64):

```sh
tar -xzf command-control_<version>_linux_amd64.tar.gz
./command-control version
```

## Build from source

You need Go 1.27 or later. There's no cgo: SQLite is built in.

```sh
git clone https://github.com/samkirsch10/command-control.git
cd command-control
make build              # produces bin/command-control
./bin/command-control version
```

A server container image isn't published yet. The Ansible execution environment image is:
`ghcr.io/samkirsch10/command-control-ee` (see [Ansible](../guides/ansible.md)).

## Choose a run mode

| Mode | Command | Use it for |
|------|---------|------------|
| Standalone | `command-control standalone` | One machine: the server with a built-in worker. The easiest way to start, and enough for many teams. |
| Server | `command-control server` | The web UI and API only. Jobs run on remote workers. |
| Worker | `command-control worker` | Runs jobs for a server, from another network or machine. |

Standalone and server can also take remote workers, so you can start standalone and add
workers later. See [Deployment](../operations/deployment.md).

## What runs where

- **Targets** need only SSH. Nothing is installed on them.
- **Workers** (including the one built into standalone mode) connect to targets over SSH. For
  Ansible steps a worker needs either `ansible-playbook` on its PATH, or podman or docker to
  run the execution environment image.
- **The server** needs a database: SQLite (the default, a file in the data directory) or
  Postgres (required for running several servers).

Next: the [quick start](quick-start.md).
