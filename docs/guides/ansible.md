---
title: Ansible
weight: 7
description: Run playbooks against your nodes, on the worker or in an execution environment.
---

# Ansible

An `ansible` step runs `ansible-playbook` once, on the worker, against the job's target nodes.

```yaml
steps:
  - name: Deploy
    ansible:
      repository: infra               # omit in a job defined in that repository
      playbook: playbooks/site.yml
      extra_vars:
        version: "${option.version}"
      tags: [deploy]
      vault_credentials: [vault]
```

## Where the playbook comes from

- **A Git repository** (recommended): `repository` plus a path in it. The run uses the commit
  the repository last synced, so it's reproducible, and the worker fetches that commit from
  the server. See [Git repositories](git-repositories.md).
- **A path on the worker:** an absolute `playbook` path, for checkouts that already live on
  the worker. The worker setting `ansible.playbook_roots` restricts which directories
  playbooks may come from.

Either way the playbook's directory is the Ansible project directory, so `ansible.cfg`,
`roles/`, `group_vars/` and `host_vars/` next to it apply.

## Inventory and variables

The worker generates the inventory from the target nodes:

- node attributes become host variables, and tags become groups;
- `ansible_host`, `ansible_port`, `ansible_user` and the connection secrets come from the
  node's effective connection settings and credential;
- only the matched nodes are in it, which has the effect of `--limit`. To choose a limit
  when the job runs, give it a [`node-filter` option](jobs.md#options).

`extra_vars` values may use `${option.*}`, `${steps.*}` and other templates; they're passed
as a JSON file, never through a shell.

## Step settings

| Field | Meaning |
|-------|---------|
| `playbook`, `repository` | See above. |
| `extra_vars` | Variables passed with `-e`. |
| `tags`, `skip_tags` | Limit the tasks that run. |
| `check`, `diff` | `--check` and `--diff`. |
| `verbosity` | 0–4 (`-v` … `-vvvv`). |
| `vault_credentials` | `ansible-vault` credentials; the first is also `ANSIBLE_VAULT_PASSWORD_FILE`. |
| `runtime`, `image`, `pull`, `registry_credential` | Where it runs; see below. |
| `become` (on the step or job) | `--become --become-user`, with the method and password from the node's credential. |

## Runtimes

`runtime` on the step:

- `auto` (default): the worker's own `ansible-playbook` if it's on its PATH; otherwise a
  container.
- `host`: always the worker's `ansible-playbook`.
- `container`: always a container, using the step's `image`, or else the worker's
  `ansible.default_image` (`ghcr.io/samkirsch10/command-control-ee:latest`).

Containers run through `podman` or `docker` (the worker setting `ansible.container_runtime`:
`auto` tries podman, then docker). `pull` is `missing` (default), `always` or `never`, and
`registry_credential` names a `registry` credential for private images. Workers advertise
what they can run (`ansible-host`, `ansible-container`), and runs only go to workers that can
run them.

## The execution environment image

The default image has `ansible-core`, `requests`, OpenSSH, `sshpass`, git and rsync. Build it
locally with `make ee`, or use the published one.

### Collections

Playbooks and inventory plugins that need collections (`community.general`,
`amazon.aws`, `community.proxmox`, …) need them installed where Ansible runs:

- on a host runtime: `ansible-galaxy collection install …` on the worker;
- in a container: an image built on the default one. Install into the system path, because
  the container runs as the worker's user, so a collection under `/root/.ansible` isn't found:

```dockerfile
FROM ghcr.io/samkirsch10/command-control-ee:latest
RUN ansible-galaxy collection install -p /usr/share/ansible/collections community.proxmox
```

Then set that image on the step or inventory (`image:`), or as the worker's
`ansible.default_image`.

## Results

Each node's status for the step comes from the play recap: a failed or unreachable host
fails that node, and later steps continue only on nodes that succeeded. `on_error: retry`
re-runs the playbook only on the nodes that failed. `set_stats` data becomes step outputs.

The log keeps Ansible's own `ok: [web-01]` labels, and the node filter on the execution page
still works on it.

## Ansible inventories

Inventories can also be read from Ansible inventory files and plugins. See
[Inventories](inventories.md#ansible-inventories).
