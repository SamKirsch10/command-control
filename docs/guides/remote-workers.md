---
title: Remote workers
weight: 12
description: Run jobs from other networks with workers that connect out to the server.
---

# Remote workers

A worker runs executions for a server. Standalone mode has one built in; remote workers let
jobs run from other networks, such as a DMZ or another data center, close to the nodes they
manage.

Workers **connect out** to the server's worker gateway (port 8443, mutual TLS), so they need
no inbound access, and the server needs none into their network.

## Adding a worker

![The Workers page, with the form for join tokens](../images/workers.webp#gh-light-mode-only)
![The Workers page, with the form for join tokens](../images/workers-dark.webp#gh-dark-mode-only)

1. Create a **join token**, on the **Workers** page (admins; in the menu at the top right) or on the server:

   ```sh
   command-control worker token create --labels zone=dmz --ttl 1h --uses 1 > token
   ```

   Tokens are shown once, valid for 1 hour and one worker by default (`--uses 0` for any
   number, for autoscaling). Labels set here are pinned on the workers that use it.

2. Start the worker with it:

   ```sh
   COMMAND_CONTROL_JOIN_TOKEN_FILE=./token \
     command-control worker --server cc.example.com:8443 --name dmz-1 \
       --labels zone=dmz --capacity 4
   ```

On first start the worker creates a private key, enrolls with the token and stores its
certificate in its data directory (`worker.pem`). The token carries the server's CA
fingerprint, so the worker verifies the server from the start. After that the token isn't
needed. Certificates last 30 days and renew themselves.

## Choosing workers

- **Labels:** a job's `worker_selector` (`zone: dmz`) only matches workers with all those
  labels. Every worker also has the label `worker=<name>`, so `worker_selector: {worker: dmz-1}`
  pins a job to one worker.
- **Capabilities:** command and script steps need `ssh`; Ansible steps need `ansible-host`
  (Ansible installed) or `ansible-container` (podman or docker); `job`, `sync` and `refresh`
  steps need `actions`, which every worker of this version or later has. Workers detect theirs
  at start.
- **Capacity:** how many executions a worker runs at once (default 4). A `job` step that waits
  for its run lets the worker take one more meanwhile.

A run that no connected worker can take stays queued, and its page says why.

## Disconnects

If a worker loses its connection mid-run, it **keeps running** and stores its output and
results on disk (up to 512 MiB of output per execution), delivering them when it reconnects.
The run shows "worker disconnected". If the worker doesn't return within
`grpc.heartbeat_grace` (5 minutes), the run becomes `lost`; jobs with `idempotent: true` and
`retry_lost` are then retried on another worker.

## Stopping and removing workers

- On shutdown, a worker stops taking work and gives running executions 30 seconds
  (`drain_timeout`) to finish.
- **Revoke** (Workers page) stops a worker from connecting; its running executions become
  lost. **Delete** also removes it, so the name can enroll again.

## Running a worker in Docker

The execution environment image includes no command-control binary, so mount one:

```sh
docker run -d --name cc-worker \
  -v $PWD/bin/command-control:/usr/local/bin/command-control:ro \
  -v cc-worker:/data -v $PWD/token:/token:ro \
  -e COMMAND_CONTROL_JOIN_TOKEN_FILE=/token \
  ghcr.io/samkirsch10/command-control-ee:latest \
  command-control worker --server host.docker.internal:8443 --name docker-1 --data-dir /data
```

The binary must be built for Linux (`GOOS=linux make build`). `host.docker.internal` reaches
the host from Docker Desktop; elsewhere use the server's address. Ansible is in the image, so
such a worker runs Ansible steps with its own Ansible (the `ansible-host` capability).
