# Triggers

All triggers create an execution with resolved, validated options. Each execution records what triggered it (D-010).

## Manual

- TRG-M1: Users with `execute` permission can run a job from the UI, the REST API or the CLI.
- TRG-M2: The UI shows a run form generated from the job's options.
- TRG-M3: The CLI supports `--follow` to stream output until the execution completes.
- TRG-M4: A "re-run" action re-uses the previous execution's options (secret options must be re-entered) *(proposed)*.
- TRG-M5: Ad-hoc commands are in v1 (D-021). See [jobs.md](jobs.md#ad-hoc-commands-d-021).

## Cron schedules

- TRG-S1: A schedule has a cron expression (5-field standard, plus `@hourly`-style macros), an IANA time zone, option values, and an enabled flag.
- TRG-S2: Exactly one scheduler evaluates schedules across the cluster. With Postgres this is done through leader election (advisory lock or lease row). With SQLite there is only a single server.
- TRG-S3: Misfire policy: if the scheduler was down at a fire time, `skip` (default) or `run-once` on recovery *(proposed)*.
- TRG-S4: The job's concurrency policy applies (allow, skip or queue).
- TRG-S5: The UI shows the next N fire times.
- TRG-S6: Schedules can be defined in Git YAML alongside, or embedded in, a job *(proposed)*.

## Webhooks

- TRG-W1: Each webhook has a unique, unguessable URL: `POST /api/v1/hooks/<id>`.
- TRG-W2: Auth modes: a secret token in a header, or HMAC-SHA256 signature verification (GitHub/GitLab-compatible) *(proposed)*.
- TRG-W3: Payload mapping: option values are extracted from the JSON body, headers or query string (mapping syntax open, Q-007). Static option values are also allowed.
- TRG-W4: Optional filter conditions (for example only when `ref == refs/heads/main`) *(proposed)*.
- TRG-W5: The response returns `202` with the execution ID, `204` if the payload was filtered out, and `4xx` on auth or validation failure.
- TRG-W6: Webhook invocations are rate-limited and audit-logged.

## Job chaining

- TRG-C1: A chain rule says: when job A finishes with status in {`succeeded`, `failed`, `any`}, trigger job B.
- TRG-C2: Option passing: B's options are mapped with templates over the parent's context, including captured step outputs (D-022):
  ```yaml
  kind: ChainRule
  spec:
    from: build-artifact
    on: succeeded
    to: deploy-artifact
    options:
      version: "${parent.steps.build.outputs.version}"
      env: "${parent.option.env}"
  ```
- TRG-C3: Chains MUST detect cycles at definition time and enforce a maximum chain depth at run time.
- TRG-C4: Chained executions link to their parent, and the UI shows the chain.
- Note: chaining is the v1 stepping stone toward v2 DAG workflows (D-009). Chain rules should be modeled so they can migrate into workflow edges.
