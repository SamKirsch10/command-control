# Inventory

Inventories are project-scoped collections of nodes (D-011).

## Sources in v1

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
  defaults:
    username: deploy
    port: 22
    credential: prod-ssh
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
- INV-A2c: The inventory's `worker_selector` and `runtime` (`host` or `container` with an image) control where and how parsing runs. At least one Ansible-capable worker is required. In standalone mode the embedded worker needs Ansible or a container runtime available.
- INV-A2d: Because real `ansible-inventory` is used, inventory *plugin* configs (for example `aws_ec2.yml`) would technically work too. Whether to officially allow that in v1 is open (Q-021).
- INV-A3: Mapping:
  - host becomes a node (`ansible_host` becomes `hostname`, `ansible_port` becomes `port`, `ansible_user` becomes `username`)
  - group membership becomes `tags` (with parent groups flattened)
  - host vars and group vars become `attributes`
- INV-A4: Ansible steps targeting this inventory SHOULD receive the original file (plus `--limit` from the node filter), so group vars and structure are preserved exactly.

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
- Dynamic inventory scripts and plugins (an executable that outputs JSON).
- Native cloud discovery (AWS, GCP, Azure).

## Node filters

A small expression language for picking target nodes *(proposed syntax)*:

| Expression | Meaning |
|------------|---------|
| `web-01` | Node by name |
| `name:web-*` | Glob on name |
| `tags:web` | Has tag `web` |
| `env=prod` | Attribute equals |
| `env!=prod` | Attribute not equal |
| `a && b`, `a \|\| b`, `!a`, `( … )` | Boolean composition |

- INV-F1: The UI MUST preview the matched nodes for a filter before running.
- INV-F2: Ansible steps translate the matched set into `--limit`.
