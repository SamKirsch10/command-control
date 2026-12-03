---
title: Node filters
weight: 4
description: The expression language for choosing target nodes.
---

# Node filters

Jobs, ad-hoc commands and the inventory page choose nodes with a filter expression.

| Expression | Matches |
|------------|---------|
| `web-01` | The node named `web-01`, or nodes tagged `web-01` (like an Ansible host or group) |
| `name:web-*` | Names matching a glob (`*`, `?`) |
| `hostname:10.0.1.*` | Hostnames matching a glob |
| `tags:web` | Nodes with the tag `web` (globs allowed) |
| `env=prod` | Attribute `env` equals `prod` (globs allowed: `region=us-*`) |
| `env!=prod` | Attribute `env` isn't `prod`, or isn't set |
| `a && b`, `a \|\| b`, `!a`, `( … )` | And, or, not, grouping |
| `*` | Every node |

- `!` binds tighter than `&&`, which binds tighter than `||`.
- Matching is case-sensitive.
- Quote values with spaces or operators: `owner="team a"`.
- An empty filter matches every node.

Examples:

```text
tags:web && env=prod
(tags:web || tags:api) && !name:*-canary
region=us-* && hostname:10.0.*
os_linux                       # an Ansible group name works as a bare word
```

The inventory page and the Run command form preview the matching nodes as you type, and point
at the column of a syntax error. A job's [`node-filter` option](jobs.md#options) takes a filter
when the job runs, to narrow its targets. For Ansible steps, the generated inventory holds only
the matched nodes, which has the effect of `--limit`.
