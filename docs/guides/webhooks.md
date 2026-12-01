---
title: Webhooks
weight: 10
description: Run a job when an HTTP request arrives, from GitHub, GitLab, CI systems or your own tools.
---

# Webhooks

A webhook gives a job its own URL. A `POST` to it runs the job, with options filled in from
the request. Add one from the job page: **Triggers → Add webhook**.

## URL and authentication

![A webhook's page: URL, authentication, filters and options](../images/webhook.webp#gh-light-mode-only)
![A webhook's page: URL, authentication, filters and options](../images/webhook-dark.webp#gh-dark-mode-only)

The URL is `https://<your server>/api/v1/hooks/<token>`. The token is random, and stays
the same when you edit the webhook. Every request must also prove it knows the webhook's
**secret**, in one of two ways:

| `auth.type` | The request carries | Default header | Works with |
|-------------|---------------------|----------------|------------|
| `hmac-sha256` | The hex HMAC-SHA256 of the body, made with the secret, optionally prefixed `sha256=` | `X-Hub-Signature-256` | GitHub; Gitea (header `X-Gitea-Signature`) |
| `token` | The secret itself, optionally prefixed `Bearer ` | `Authorization` | GitLab (header `X-Gitlab-Token`); simple scripts |

The secret is either **generated** when you create the webhook (shown once; **New secret**
replaces it), or read from a [generic credential](credentials.md#generic-credentials)
(`auth.credential`, and `auth.key` if it has several secrets).

## Filters

Filters decide whether a request runs the job. All must pass; otherwise the response is
`204` and nothing runs. Each compares a template over the request:

| Condition | Passes when the value |
|-----------|-----------------------|
| `equals: push` | is exactly `push` |
| `not_equals: …` | isn't that (or is absent) |
| `matches: '^refs/heads/(main\|release/.*)$'` | matches the regular expression |
| `exists: true` / `exists: false` | is present / absent |

## Options from the request

Option values can be fixed, or templates over the request:

- `${payload.<path>}`: a field of the JSON body. Use dots for nesting and numbers for array
  items: `${payload.repository.full_name}`, `${payload.commits.0.id}`. Objects and arrays
  come out as JSON. A form-encoded body with a `payload` field (GitHub's other format) works
  too.
- `${header.<Name>}`: a request header.
- `${query.<name>}`: a query string parameter.
- Mixed with text: `release-${payload.ref}`.

Request data is untrusted: values pass the option's validation (type, `choices`, `pattern`)
like any other run, and are quoted wherever commands use them. If the body lacks a field an
option refers to, the request fails with `422`; add an `exists` filter to skip such requests
instead.

## Example: deploy on push to main

```yaml
apiVersion: command-control/v1
kind: Webhook
metadata:
  name: deploy-on-push
spec:
  job: deploy-app
  auth: { type: hmac-sha256, credential: github-hook-secret }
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

In GitHub, add a webhook with the URL, content type `application/json` and the secret.

From a script, with a `token` webhook:

```sh
curl -X POST -H "Authorization: Bearer $SECRET" -H 'Content-Type: application/json' \
  -d '{"version": "1.4.2"}' https://cc.example.com/api/v1/hooks/<token>
```

The webhook's page has a ready-made example for HMAC signing with `openssl`.

## Responses

| Status | Meaning |
|--------|---------|
| `202` | Queued: `{"execution_id": "…"}` |
| `204` | A filter didn't pass; nothing ran. |
| `401` | Missing or wrong secret. |
| `404` | No such webhook. |
| `409` | The webhook is disabled, or the job is running and has `concurrency: skip`. |
| `422` | An option couldn't be resolved or is invalid. The message says which. |
| `429` | Over the rate limit; retry after `Retry-After` seconds. |

The webhook's page lists the last 50 requests with their result and the reason, such as
which filter failed or which option was invalid.

## Rate limits

Each webhook accepts 60 requests a minute, in bursts of up to 20 (server settings
`webhooks.rate_limit` and `webhooks.burst`; `rate_limit: 0` turns it off). Only requests
with the right secret count, so someone who has the URL but not the secret can't use up a
webhook's budget. Refused requests are recorded at most 10 times a minute. The limit applies
per server.
