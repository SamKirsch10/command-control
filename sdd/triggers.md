# Triggers

All triggers create an execution with resolved, validated options. Each execution records what triggered it (D-010).

*Implemented in milestone 8+:* cron schedules, webhooks, job chaining and declared job outputs (D-026), managed on the job page, through the API (`/projects/{p}/schedules`, `/webhooks`, `/chain-rules`) and as Git resources. An execution started by a trigger has trigger `schedule`, `webhook` or `chain`, records the trigger's name instead of a user, and links to it in the UI. TRG-M4 is the execution page's **Run again**, which pre-fills the options (secret options must be re-entered).

## Manual

- TRG-M1: Users with `execute` permission can run a job from the UI, the REST API or the CLI.
- TRG-M2: The UI shows a run form generated from the job's options.
- TRG-M3: The CLI supports `--follow` to stream output until the execution completes.
- TRG-M4: A "re-run" action re-uses the previous execution's options (secret options must be re-entered).
- TRG-M5: Ad-hoc commands are in v1 (D-021). See [jobs.md](jobs.md#ad-hoc-commands-d-021).

## Cron schedules

- TRG-S1: A schedule has a cron expression (5-field standard, plus `@hourly`-style macros), an IANA time zone, option values, and an enabled flag.
- TRG-S2: Each fire time runs exactly once across the cluster. Every server looks for due schedules every second and claims a fire time by moving the schedule's `next_fire_at` with a conditional update, so only one server starts it (D-090, in place of leader election). With SQLite there is only a single server anyway.
  - Fire times are wall-clock times in the schedule's zone: a time skipped by a daylight saving change runs at the shifted time (02:30 → 03:30), and a time that happens twice runs once.
  - A fire time handled within a minute counts as on time; later ones are misfires.
- TRG-S3: Misfire policy (D-050), for when the scheduler was down at a fire time:
  - `misfire: skip` (default): missed fire times are recorded as `missed` schedule events and are not run.
  - `misfire: run-once`: on recovery, a **single** catch-up execution runs (never one per missed slot) if the most recent missed fire time is within `misfire_grace` (default `1h`). Older misses are skipped and recorded.
- TRG-S4: The job's concurrency policy applies (allow, skip or queue). A fire time skipped by `concurrency: skip` is recorded as `skipped`; one that can't start (for example an invalid option) as `failed` with the reason.
- TRG-S5: The UI shows the next 5 fire times, while editing too, and each schedule's history of fire times (`started`, `skipped`, `missed`, `failed`).
- TRG-S5a: Schedules set fixed option values; `${...}` isn't available, and secret options can't be set (the value would be stored unencrypted).
- TRG-S6: Schedules can be defined in Git YAML (`kind: Schedule`, D-045) or in the UI and API.

## Webhooks

- TRG-W1: Each webhook has a unique, unguessable URL: `POST /api/v1/hooks/<token>`, with a random 192-bit token that stays the same when the webhook is edited or re-synced from Git.
- TRG-W2: Auth modes (D-091), both checked in constant time:
  - `hmac-sha256`: the header (default `X-Hub-Signature-256`) holds the hex HMAC-SHA256 of the body, optionally prefixed `sha256=` (GitHub; Gitea's `X-Gitea-Signature` works too).
  - `token`: the header (default `Authorization`) holds the secret itself, optionally prefixed `Bearer ` (GitLab's `X-Gitlab-Token`).
  - The secret is generated and shown once (sealed with the master key, re-sealed by `admin secrets rewrap`), or read from a generic credential (`auth.credential`, plus `auth.key` when it holds several secrets). Webhooks defined in Git must use a credential.
- TRG-W3: Payload mapping (D-027) uses the standard `${...}` syntax with webhook-only namespaces:
  - `${payload.<path>}`: a dotted path into the JSON body, with numbers indexing arrays (`payload.repository.full_name`, `payload.commits.0.id`). Non-scalar values are rendered as compact JSON, and `null` as empty. A form-encoded body with a `payload` field (GitHub's other content type) is read from that field. A path the payload doesn't have is an error (422); use an `exists` filter to skip such requests.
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
- TRG-W5: The response returns `202` with `{"execution_id": …}`, `204` if a filter didn't pass, `401` for a missing or wrong secret, `404` for an unknown URL, `409` when the webhook is disabled or the job's `concurrency: skip` skips the run, and `422` when an option is invalid or can't be resolved, and `429` with `Retry-After` when the webhook is over its rate limit (TRG-W6). Bodies are limited to 5 MiB.
- TRG-W5a: The last 50 requests of each webhook are kept with their result, HTTP status, execution and reason (which filter failed, which option was invalid), and shown on the webhook's page.
- TRG-W6: Webhook invocations are rate-limited (D-093), and accepted invocations that start an execution record `execution.start` in the audit log (`actor_type: trigger`, D-100); all deliveries (including filtered, skipped, rejected, and rate-limited requests) are recorded in the webhook's delivery history.
  - Each webhook accepts `webhooks.rate_limit` authenticated requests a minute (default 60), with bursts of up to `webhooks.burst` (default 20); `rate_limit: 0` turns the limit off. Over the limit, requests get `429` with `Retry-After`.
  - Only requests with the right secret count, so someone who knows the URL but not the secret can't use up a webhook's budget.
  - Refused requests (wrong secret, rate limited) are recorded in the webhook's history at most 10 times a minute, so a flood can't fill it.
  - The limit is kept in memory by each server; with several servers behind a load balancer, each applies it.

## Job chaining

- TRG-C1: A chain rule says: when job A finishes with status in {`succeeded`, `failed`, `any`}, trigger job B. `failed` includes `lost`; `any` is succeeded or failed. A canceled execution starts nothing (D-092).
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
- TRG-C2a: If a mapped value can't be resolved, B is not triggered, and a "chain trigger failed" event with the reason is recorded on A's execution (a `[command-control]` line at the end of its output). The same goes for B's options failing validation or its concurrency policy skipping it. Each rule that does start B adds a line naming the new execution.
- TRG-C2b: `${parent.execution.*}` fields are `id`, `job`, `status`, `trigger` and `user`. Secret options aren't passed on. Definitions are checked against both jobs: options B doesn't have, outputs A doesn't declare and B's required options that nothing sets are errors.
- TRG-C3: Chains MUST detect cycles at definition time and enforce a maximum chain depth at run time. A rule that would close a loop of jobs is refused with the loop (`deploy → build → deploy`), counting disabled rules too. At run time a chain stops after 11 jobs (depth 10), with a note on the last one.
- TRG-C4: Chained executions link to their parent, and the UI shows the chain: the parent's page lists the runs it started, and the child's names the rule and links back. The API returns `parent_execution`, `chain_depth` and, on the parent, `chained`.
- Note: chaining is the v1 stepping stone toward v2 DAG workflows (D-009). Chain rules should be modeled so they can migrate into workflow edges.
