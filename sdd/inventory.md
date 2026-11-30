# Inventory

Inventories are project-scoped collections of nodes (D-011).

## Sources in v1

*Implemented in milestone 3:* static inventories and nodes, managed through the API and UI. Static inventories defined in Git YAML arrive with Git sync (milestone 7). Effective connection settings follow D-067.

### Static
- INV-S1: Nodes can be created, edited and deleted in the UI and API.
- INV-S2: Nodes can be declared in Git YAML:

```yaml
apiVersion: command-control/v1
kind: Inventory
metadata:
  name: production
  project: web
spec:
  default_username: deploy
  default_port: 22
  default_credential: prod-ssh
  nodes:
    - name: web-01
      hostname: 10.0.1.11
      tags: [web, nginx]
      attributes: { env: prod, region: us-east-1 }
    - name: db-01
      hostname: 10.0.2.21
      tags: [db]
      attributes: { env: prod }
```

### Ansible inventory files
- INV-A1: An inventory may point at an INI or YAML Ansible inventory file (or directory) in a synced repository.
- INV-A2: Parsing is delegated to Ansible itself (D-024). After each repo sync that changes the commit, or on a manual "refresh", the server dispatches a **system execution** to an Ansible-capable worker. It runs `ansible-inventory -i <path> --list` and returns the JSON. Nodes from this source are read-only in the UI and API (D-018).
- INV-A2a: Semantics exactly match Ansible, including `group_vars`/`host_vars` directories, ranges such as `web[01:10]`, and vaulted vars (given an `ansible-vault` credential on the inventory).
- INV-A2b: If the sync fails, the last good node set is kept, and the inventory shows the error and the last successful commit.
- INV-A2c: The inventory's `worker_selector` and `runtime` (`auto` | `host` | `container` with an image) control where and how parsing runs, using the same `auto` rules as Ansible steps (D-028). At least one Ansible-capable worker is required.
- INV-A2d: This kind is restricted to static sources. The sync runs with `ANSIBLE_INVENTORY_ENABLED=ini,yaml`, so a file in a repo can never trigger a plugin, script or cloud API call (D-029).
- INV-A3: Mapping:
  - host becomes a node (`ansible_host` becomes `hostname`, `ansible_port` becomes `port`, `ansible_user` becomes `username`)
  - group membership becomes `tags` (with parent groups flattened)
  - host vars and group vars become `attributes`
- INV-A4: Ansible steps targeting this inventory SHOULD receive the original file (plus `--limit` from the node filter), so group vars and structure are preserved exactly. *Not yet: steps get the generated inventory, where group variables are already merged into each node's attributes and groups are tags.*
- INV-A5 (as built): values Ansible marks unsafe (everything an inventory plugin gets from an API, output as `{"__ansible_unsafe": …}`) are unwrapped, also inside lists and maps. Connection settings that aren't plain values are ignored. Hosts whose names or connection settings aren't valid node names or host names are skipped with a note in the sync's output. Vaulted variables (still encrypted in `ansible-inventory` output) are left out, as are values over 1024 characters and attributes beyond 100 per host; non-string values are JSON-encoded.
- INV-A6 (as built): Ansible inventories can be defined in the UI and API too (`kind`, `source`), and synced with **Refresh now**. Paths may be a file or a directory (written `inventory/prod`, `./inventory/prod/` or similar). A sync explains two common problems in its output: plugin config files an `ansible-file` inventory skips (naming the plugin, and suggesting an `ansible-plugin` inventory), and plugins whose collection isn't installed where the sync ran. Collections go in the worker's Ansible install, or in an image built on the default one (`ansible-galaxy collection install -p /usr/share/ansible/collections …`; the default image includes `requests`). Syncs are `kind: system` executions named `inventory/<name>`, shown in the project's history with their output.

### Ansible inventory plugins (D-029)

A separate, opt-in inventory kind, `ansible-plugin`, runs a real Ansible inventory plugin (for example `amazon.aws.aws_ec2`, `google.cloud.gcp_compute` or `netbox.netbox.nb_inventory`).

- INV-P1: The plugin config comes from a file in a synced repo (`path`), or is inline YAML stored with the inventory.
- INV-P2: `refresh_interval` (default `15m` *(proposed)*), plus manual "refresh now". The same system-execution mechanism as `ansible-file`.
- INV-P3: `credentials`: one or more credentials injected as **environment variables** for the plugin (for example `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, `NETBOX_TOKEN`). They use the `generic` credential type (D-049).
- INV-P4: Only the plugin named in `plugin` is enabled (through `ANSIBLE_INVENTORY_ENABLED`), plus `ini,yaml` for constructed groups *(proposed)*.
- INV-P5: The required collection must exist in the chosen runtime: on the host, or in the EE image. If it's missing, the sync fails with a clear error naming the collection.
- INV-P6: Mapping to nodes is identical to `ansible-file` (INV-A3). Nodes are read-only.
- INV-P7: Creating an `ansible-plugin` inventory requires `project-admin` *(proposed)*, because it executes code and calls external APIs with stored credentials.

```yaml
apiVersion: command-control/v1
kind: Inventory
metadata:
  name: aws-prod
  project: web
spec:
  kind: ansible-plugin
  plugin: amazon.aws.aws_ec2
  config:
    regions: [us-east-1]
    filters: { "tag:env": prod }
    keyed_groups: [{ key: tags.role, prefix: role }]
  refresh_interval: 15m
  credentials: [aws-readonly]
  runtime: container
  image: ghcr.io/example/ee-aws:1.0
```

## Host key policy (D-020)

Each inventory sets `host_key_policy: tofu | strict | insecure` (default `tofu`). Nodes may carry a pre-loaded `host_key`. See [execution.md](execution.md#ssh-executor).

```yaml
spec:
  host_key_policy: strict
  nodes:
    - name: web-01
      hostname: 10.0.1.11
      host_key: "ssh-ed25519 AAAAC3Nza..."
```

## Deferred
- Custom dynamic inventory *scripts* (an arbitrary executable that outputs JSON). Ansible's plugins now cover most of this need.
- Native (non-Ansible) cloud discovery in Go.

## Node filters

A small boolean expression language for picking target nodes (D-044):

| Expression | Meaning |
|------------|---------|
| `web-01` | Node with that exact name, or with that exact tag (like an Ansible host or group, D-089) |
| `name:web-*` | Glob on name (`*`, `?`) |
| `hostname:10.0.1.*` | Glob on hostname |
| `tags:web` | Has tag `web` |
| `env=prod` | Attribute equals (globs allowed: `region=us-*`) |
| `env!=prod` | Attribute not equal, or attribute missing |
| `a && b`, `a \|\| b`, `!a`, `( … )` | Boolean composition |
| `*` | All nodes in the inventory |

Grammar:

```
expr    := or
or      := and ( "||" and )*
and     := unary ( "&&" unary )*
unary   := "!" unary | "(" expr ")" | term
term    := NAME | field ":" glob | key ( "=" | "!=" ) glob | "*"
field   := "name" | "hostname" | "tags"
glob    := bare-word | '"' quoted string '"'
```

- INV-F0a: A bare word matches a node's name or one of its tags, exactly (not as a glob). Use `name:` or `tags:` to mean only one. Filters the server builds from node names (retrying failed nodes) use `name:`.
- INV-F0: Precedence is `!` > `&&` > `||`. Matching is case-sensitive. Values containing spaces or operators must be double-quoted (`owner="team a"`).
- INV-F1: The UI MUST preview the matched nodes for a filter before running. A parse error is shown inline with the column position.
- INV-F2: Ansible steps receive the matched set as `--limit`. Large sets are passed through a limit file (`--limit @file`).
- INV-F3: The parser is hand-written in Go (`internal/inventory/filter`), with fuzz tests.
