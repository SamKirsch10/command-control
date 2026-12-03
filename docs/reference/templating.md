---
title: Templating
weight: 5
description: The ${...} references available in jobs, webhooks and chain rules.
---

# Templating

Jobs, webhooks and chain rules refer to values with `${namespace.path}`. It's plain
substitution: no expressions, loops or functions.

## References

| Reference | Value | Where |
|-----------|-------|-------|
| `${option.<name>}` | An option's value (`multi-enum` and `node-list`: comma-joined; `node-filter`: the expression) | Steps, job outputs |
| `${job.name}`, `${job.project}` | The job and its project | Steps, job outputs |
| `${execution.id}`, `${execution.trigger}`, `${execution.user}` | The run (`user` is the person, or the trigger's name) | Steps, job outputs |
| `${node.name}`, `${node.hostname}`, `${node.port}`, `${node.username}` | The node being worked on | `command` and `script` steps, ad-hoc commands |
| `${node.tags}` | Its tags, comma-joined | Same |
| `${node.attr.<key>}` | One of its attributes | Same |
| `${steps.<id>.outputs.<key>}` | An earlier step's output (from the same node in node-scoped steps) | Steps, job outputs |
| `${steps.<id>.nodes.<node>.outputs.<key>}` | An earlier step's output from a given node | Steps, job outputs |
| `${parent.option.<name>}`, `${parent.outputs.<key>}`, `${parent.execution.<field>}` | The run that triggered this one | Chain rule options |
| `${payload.<path>}`, `${header.<Name>}`, `${query.<name>}` | The incoming request | Webhook options and filters |
| `${raw:<reference>}` | Any of the above, without shell quoting | Steps |

## Rules

- Only the namespaces above are substituted. Anything else, such as `${HOME}` or
  `${PATH}`, is left for the shell.
- `$${option.x}` produces the literal text `${option.x}`.
- References to options or steps that don't exist are errors when the job is saved or synced.
  A reference that can't be resolved when it runs (a missing node attribute, say) fails the
  step.
- Jinja `{{ }}` in playbooks and `extra_vars` is never touched.

## Shell quoting

In commands (and script `args`), substituted values are quoted for where they appear, so a
value can never break out into shell syntax:

```sh
echo ${option.msg}            # → echo 'it'\''s; rm -rf /'   (one word)
echo "msg: ${option.msg}"     # escaped for double quotes
echo 'msg: ${option.msg}'     # closed and reopened around the value
```

`${raw:option.flags}` inserts the value as is, for things like a set of command-line flags.
Use it only with options you control, ideally restricted with `choices` or a `pattern`.

Values that no shell reads are never quoted: Ansible `extra_vars` (passed as JSON), job
outputs, and chain rule and webhook option mappings (the values are quoted later, wherever
a command uses them).

## Environment variables

`command` and `script` steps also get `COMMAND_CONTROL_EXECUTION_ID`, `COMMAND_CONTROL_JOB`,
`COMMAND_CONTROL_PROJECT`, `COMMAND_CONTROL_NODE` and `COMMAND_CONTROL_OPTION_<NAME>` for each
option, so scripts can use `"$COMMAND_CONTROL_OPTION_SERVICE"` without templating.
