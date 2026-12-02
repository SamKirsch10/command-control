---
title: Inventories and nodes
weight: 3
description: Define the servers jobs run on, by hand or from Ansible inventories.
---

# Inventories and nodes

An inventory is a named set of nodes in a project. There are three kinds:

| Kind | Nodes come from | Editable in the UI |
|------|-----------------|--------------------|
| `static` | Typed in the UI or API, or listed in YAML | Yes (unless defined in Git) |
| `ansible-file` | An Ansible inventory file or directory in a Git repository | No: change the file |
| `ansible-plugin` | An Ansible inventory plugin (AWS, Proxmox, NetBox, …) | No: nodes are refreshed |

## Nodes

A node has a **name** (unique in the inventory, used in filters and logs), a **hostname or
IP**, and optionally an SSH port, user and credential (otherwise the inventory defaults
apply, see [Credentials](credentials.md#which-credential-connects-to-a-node)), **tags** (`web`,
`nginx`) and **attributes** (`env=prod`, `region=us-east-1`). Tags and attributes are what
[node filters](node-filters.md) select on, and attributes are available in commands as
`${node.attr.env}`.

![An inventory's page with its nodes and a live node filter](../images/inventory.webp#gh-light-mode-only)
![An inventory's page with its nodes and a live node filter](../images/inventory-dark.webp#gh-dark-mode-only)

## Static inventories

Create one with **New inventory**, set defaults (username, port, credential, host key
policy), then **Add node**. The inventory page has a live filter box that shows which nodes an
expression matches. Choose a node's name for its page: its effective connection settings,
its tags (each links to the nodes that share it), all its attributes with a filter box and JSON
values indented, and its trusted SSH host keys. As YAML (in a [repository](git-repositories.md)):

```yaml
apiVersion: command-control/v1
kind: Inventory
metadata:
  name: production
spec:
  default_username: deploy
  default_port: 22
  default_credential: prod-ssh
  host_key_policy: tofu
  nodes:
    - name: web-01
      hostname: 10.0.1.11
      tags: [web, nginx]
      attributes: { env: prod, region: us-east-1 }
    - name: db-01
      hostname: 10.0.2.21
      tags: [db]
```

### Ports and Ansible

The inventory's default port is for **command and script steps**, which connect with SSH.
Ansible steps don't get it: Ansible chooses the port from its own settings, such as
`group_vars` next to the playbook, `ansible.cfg`, or the connection's default (22 for SSH,
5985 or 5986 for WinRM). A port set on a node itself, including `ansible_port` from an
Ansible inventory, is passed to Ansible as that host's `ansible_port`. So a mixed inventory
with Windows hosts (`ansible_connection: winrm`) works without per-node ports.

## SSH host keys

Each inventory has a `host_key_policy`:

- `tofu` (default): the first key a host presents is trusted and stored; a different key
  later fails that node with "host key changed". The project's **Host keys** page lists trusted keys; a
  project admin can **Forget** one after a legitimate change.
- `strict`: only keys loaded ahead of time (a node's `host_key`) are accepted.
- `insecure`: no checking. Every run logs a warning.

## Ansible inventories

Both Ansible kinds are read by running `ansible-inventory --list` on a worker, as a system
execution named `inventory/<name>` that shows in the project's history with its output. The
mapping:

- each host becomes a node; `ansible_host`, `ansible_port` and `ansible_user` become its
  hostname, port and username;
- the groups it's in (including parent groups) become its tags;
- its host and group variables become attributes (non-string values JSON-encoded). Vaulted
  values, values over 1024 characters, and attributes beyond 100 per host are left out.

If a sync fails, the previous nodes are kept and the inventory page shows the error. Use
**Refresh now** to sync on demand.

### `ansible-file`

Reads an INI or YAML inventory file, or a directory of them (with `group_vars/` and
`host_vars/`), from a [Git repository](git-repositories.md). It syncs again whenever the
repository gets a new commit. Only the `ini` and `yaml` inventory parsers are enabled, so a
file can never run a plugin or script.

```yaml
apiVersion: command-control/v1
kind: Inventory
metadata: {name: prod}
spec:
  kind: ansible-file
  repository: infra
  path: inventory/prod          # a file or a directory
  vault_credentials: [vault]    # to decrypt vaulted group_vars
```

### `ansible-plugin`

Runs an inventory plugin that asks an external system for hosts. It refreshes every
`refresh_interval` (default 15m, between 1m and 24h). Only project admins can create these,
because they run code and use stored credentials.

```yaml
apiVersion: command-control/v1
kind: Inventory
metadata: {name: aws-prod}
spec:
  kind: ansible-plugin
  plugin: amazon.aws.aws_ec2
  config:                         # or repository + path to a config file
    regions: [us-east-1]
    filters: { "tag:env": prod }
    keyed_groups: [{ key: tags.role, prefix: role }]
  refresh_interval: 15m
  credentials: [aws-readonly]     # generic credentials, exported as env vars
  runtime: container
  image: registry.example.com/ee-aws:1.0
```

The plugin's collection must be installed where the sync runs: in the worker's Ansible, or in
the execution environment image (see [Ansible](ansible.md#collections)). The sync's output
says when a collection is missing.

An `ansible-file` inventory that points at a plugin config file (a YAML file with a
`plugin:` line) skips it, and the sync output explains that it should be an `ansible-plugin`
inventory instead.

### Where syncs run

`runtime` (`auto`, `host` or `container`), `image`, `pull` and `worker_selector` work as
for [Ansible steps](ansible.md#runtimes). At least one worker that can run Ansible is needed.

## Limitation

Ansible steps run against a generated inventory built from the nodes (group variables are
already merged into each node's attributes, and groups are tags), not the original
inventory file.
