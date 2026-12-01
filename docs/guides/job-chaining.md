---
title: Job chaining and outputs
weight: 11
description: Run one job after another, passing values along.
---

# Job chaining and outputs

A **chain rule** runs job B when job A finishes. Add one from A's page:
**Triggers → Run another job after this one**. Both jobs' pages list the rule.

```yaml
apiVersion: command-control/v1
kind: ChainRule
metadata:
  name: build-then-deploy
spec:
  from: build
  to: deploy
  on: succeeded           # succeeded (default) | failed | any
  options:
    version: "${parent.outputs.version}"
    env: "${parent.option.env}"
```

## When it fires

| `on` | Fires when A |
|------|--------------|
| `succeeded` | succeeded |
| `failed` | failed or was lost |
| `any` | succeeded, failed or was lost |

A canceled run starts nothing.

## Job outputs

Step outputs are internal to a job. To hand values on, a job **declares outputs**, its public
interface, as templates over its steps and options:

```yaml
apiVersion: command-control/v1
kind: Job
metadata:
  name: build
spec:
  targets: {inventory: build-hosts}
  options: [{name: env, default: staging}]
  steps:
    - id: build
      command: |
        make release
        echo "::set-output version=$(cat VERSION)"
  outputs:
    version: ${steps.build.outputs.version}
    deployed_to: ${option.env}
```

Outputs are worked out when the run finishes, whatever its status, and shown on its page and
in the API. If a step ran on several nodes, name the node:
`${steps.build.nodes.build-01.outputs.version}`. An output that can't be resolved (say its
step didn't run) is left out, with a note in the run's output.

In the job editor, outputs are under **Outputs** (one `name=template` per line).

## Options for the next job

The rule's options can be fixed values or use:

| Reference | Value |
|-----------|-------|
| `${parent.outputs.<key>}` | A declared output of A |
| `${parent.option.<name>}` | An option of A (secret options aren't passed on) |
| `${parent.execution.id}`, `.job`, `.status`, `.trigger`, `.user` | Facts about A's run |

Rules are checked when saved: B must accept the options, A must declare the outputs, and B's
required options must be set.

## What you see

- A's output ends with a line per rule: `chain build-then-deploy started deploy (execution …)`,
  or `chain trigger failed: …` with the reason (an output that's missing, an option B
  rejects, B's `concurrency: skip`).
- A's page lists the runs it started; B's run names the rule and links back to A's.

## Limits

- Rules can't form a loop (`deploy → build → deploy`): such a rule is refused when saved,
  counting disabled rules too.
- A chain stops after 11 jobs, with a note on the last one.

Chain rules are a step towards workflows with branches and joins, planned for a later
version.
