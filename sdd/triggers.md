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
- TRG-S3: Misfire policy (D-050), for when the scheduler was down at a fire time:
  - `misfire: skip` (default): missed fire times are recorded as `missed` schedule events and are not run.
  - `misfire: run-once`: on recovery, a **single** catch-up execution runs (never one per missed slot) if the most recent missed fire time is within `misfire_grace` (default `1h`). Older misses are skipped and recorded.
- TRG-S4: The job's concurrency policy applies (allow, skip or queue).
- TRG-S5: The UI shows the next N fire times.
- TRG-S6: Schedules can be defined in Git YAML (`kind: Schedule`, D-045) or in the UI and API.

## Webhooks

- TRG-W1: Each webhook has a unique, unguessable URL: `POST /api/v1/hooks/<id>`.
- TRG-W2: Auth modes: a secret token in a header, or HMAC-SHA256 signature verification (GitHub/GitLab-compatible) *(proposed)*.
- TRG-W3: Payload mapping (D-027) uses the standard `${...}` syntax with webhook-only namespaces:
  - `${payload.<path>}`: a gjson-style path into the JSON body (`payload.repository.full_name`, `payload.commits.0.id`). Non-scalar values are rendered as compact JSON.
  - `${header.<Name>}`: a request header (case-insensitive).
  - `${query.<name>}`: a query string parameter.
  - Literal text and static values can be mixed in: `"release-${payload.ref}"`.
- TRG-W4: Filters: a list of conditions that must all pass, otherwise the response is `204` and nothing runs. Each condition compares a template value using `equals`, `not_equals`, `matches` (RE2 regex) or `exists`.
- TRG-W4a: Mapped values are then validated like any other option input (type, `choices`, `pattern`) and quoted when used in commands (D-025). Webhook payloads are untrusted input.

```yaml
apiVersion: command-control/v1
kind: Webhook
metadata:
  name: deploy-on-push
  project: web
spec:
  job: deploy-app
  auth: { type: hmac-sha256, header: X-Hub-Signature-256, credential: github-hook-secret }
  filters:
    - value: "${header.X-GitHub-Event}"
      equals: push
    - value: "${payload.ref}"
      equals: refs/heads/main
  options:
    commit: "${payload.after}"
    pusher: "${payload.pusher.name}"
    env: prod
```
- TRG-W5: The response returns `202` with the execution ID, `204` if the payload was filtered out, and `4xx` on auth or validation failure.
- TRG-W6: Webhook invocations are rate-limited and audit-logged.

## Job chaining

- TRG-C1: A chain rule says: when job A finishes with status in {`succeeded`, `failed`, `any`}, trigger job B.
- TRG-C2: Option passing: B's options are mapped with templates over the parent's options, metadata and **declared job outputs** (D-026):
  ```yaml
  kind: ChainRule
  spec:
    from: build-artifact
    on: succeeded
    to: deploy-artifact
    options:
      version: "${parent.outputs.version}"
      env: "${parent.option.env}"
  ```
- TRG-C2a: If a mapped value can't be resolved, B is not triggered, and a "chain trigger failed" event with the reason is recorded on A's execution.
- TRG-C3: Chains MUST detect cycles at definition time and enforce a maximum chain depth at run time.
- TRG-C4: Chained executions link to their parent, and the UI shows the chain.
- Note: chaining is the v1 stepping stone toward v2 DAG workflows (D-009). Chain rules should be modeled so they can migrate into workflow edges.
