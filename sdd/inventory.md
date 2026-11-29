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
- INV-A1: An inventory may point at an INI or YAML Ansible inventory file in a synced repository.
- INV-A2: It is re-parsed on every repo sync. Nodes from this source are read-only in the UI.
- INV-A3: Mapping:
  - host becomes a node (`ansible_host` becomes `hostname`, `ansible_port` becomes `port`, `ansible_user` becomes `username`)
  - group membership becomes `tags` (with parent groups flattened)
  - host vars and group vars become `attributes`
- INV-A4: Ansible steps targeting this inventory SHOULD receive the original file (plus `--limit` from the node filter), so group vars and structure are preserved exactly.
- Parsing approach is open (Q-010): a native Go parser, or calling `ansible-inventory --list` on a worker.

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
