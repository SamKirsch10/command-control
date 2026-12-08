---
title: REST API
weight: 3
description: Authenticate, call the API, and handle its responses.
---

# REST API

Everything the UI does goes through the same service layer as the REST API at `/api/v1`. The
API is described by an OpenAPI 3 document, served at `/api/v1/openapi.yaml` and
`/api/v1/openapi.json` (and in the repository as [`api/openapi.yaml`](../../api/openapi.yaml)).
A Go client is generated from it (`github.com/samkirsch10/command-control/pkg/client`), and the
[command line](cli.md#client-commands) is built on it.

**Interactive reference:** open `/api/docs` on your server. It lists every operation with its
schemas, and can send test requests to the server (sign in to the UI first, or paste a token).

## Authentication

Send an API token: `Authorization: Bearer cmdctl_...`. Create tokens with
`POST /api/v1/me/tokens` (see [Users, projects and roles](../guides/users-and-projects.md#your-account-and-api-tokens)).
A browser session cookie works too.

```sh
API=https://cc.example.com/api/v1
curl -H "Authorization: Bearer $TOKEN" $API/me
```

## Conventions

- JSON in and out. Resources are project-scoped: `/projects/{project}/jobs/{job}`.
- Lists return `{"items": [...], "next_cursor": "..."}`; pass `?cursor=` for the next page
  and `?limit=` (up to 500) for the page size.
- Resources defined in Git can't be changed through the API: updates and deletes return
  `409` with code `read_only` and the repository and file. Use the `detach` endpoints to make
  them local.
- Secret values are never returned. Credentials list which secrets are set (`secrets_set`).

## Errors

Errors share one shape, with the HTTP status giving the class:

```json
{"error": {"code": "validation_failed", "message": "invalid request",
           "details": [{"field": "spec.steps[0].command", "message": "required"}]}}
```

| Status | When |
|--------|------|
| `400` | Invalid input (`validation_failed`); `details` lists each field. |
| `401` | No or invalid credentials. |
| `403` | Authenticated, but the role doesn't allow it. |
| `404` | Not found, or a project you have no access to. |
| `409` | A conflict: the name exists, the resource is read-only (`read_only`), the job is already running with `concurrency: skip` (`job_running`), … |

## Endpoints

| Area | Paths |
|------|-------|
| You | `/me` (`PATCH` sets your preferences, such as `theme` and `timezone`), `/me/password`, `/me/revoke-sessions`, `/me/tokens[/{id}]` |
| Users (admin) | `/users[/{id}]`, `/users/{id}/password`, `/users/{id}/revoke-sessions` |
| Projects | `/projects[/{project}]`, `/projects/{project}/role-bindings[/{username}]`, `/projects/{project}/group-role-bindings[/{group}]` |
| Settings (admin) | `/settings/sso`, `/settings/sso/test`, `/settings/audit`, `/settings/retention` |
| Audit log (admin) | `/audit` (`?actor=`, `?action=`, `?project=`, `?resource=`) |
| Groups (admin) | `/groups[/{group}]`, `/groups/{group}/members/{username}` |
| Credentials | `/credential-types`, `/projects/{p}/credentials[/{name}]` |
| Inventories | `/projects/{p}/inventories[/{name}]`, `…/{name}/nodes[/{node}]` (`?filter=`), `…/{name}/refresh`, `…/{name}/detach` |
| Jobs | `/projects/{p}/jobs[/{job}]`, `…/{job}/run`, `…/{job}/detach` |
| Executions | `/projects/{p}/executions[/{id}]` (`?job=`, `?status=`), `…/{id}/cancel`, `…/{id}/retry`, `…/{id}/output`, `…/{id}/output/stream` |
| Ad-hoc | `/projects/{p}/adhoc` |
| Host keys | `/projects/{p}/host-keys[/{id}]` |
| Repositories | `/projects/{p}/repositories[/{name}]`, `…/sync`, `…/syncs`, `…/webhook-secret` |
| Schedules | `/projects/{p}/schedules[/{name}]`, `…/events`, `…/detach` |
| Webhooks | `/projects/{p}/webhooks[/{name}]`, `…/deliveries`, `…/secret`, `…/detach` |
| Chain rules | `/projects/{p}/chain-rules[/{name}]`, `…/detach` |
| Apply | `/projects/{p}/apply` (`{files: [{path, content}], dry_run}`); see [apply](cli.md#apply) |
| Export | `GET /projects/{p}/export?resource=job/Deploy&resource=schedules` returns YAML (`application/yaml`); leave `resource` out for everything |
| Workers (admin) | `/workers[/{name}]`, `/workers/{name}/revoke`, `/worker-tokens[/{id}]` |

Outside the token-authenticated API, authenticated by their own secrets:

- `POST /api/v1/hooks/{token}`: job [webhooks](../guides/webhooks.md#responses).
- `POST /api/v1/repositories/{id}/sync-hook`: repository [push webhooks](../guides/git-repositories.md#when-it-syncs).

## Examples

Run a job and wait for it:

```sh
id=$(curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"options": {"service": "nginx"}}' $API/projects/web/jobs/restart-service/run | jq -r .id)

until curl -s -H "Authorization: Bearer $TOKEN" $API/projects/web/executions/$id \
  | jq -e '.finished_at' >/dev/null; do sleep 2; done
curl -s -H "Authorization: Bearer $TOKEN" $API/projects/web/executions/$id | jq .status
```

Create a job from YAML-equivalent JSON:

```sh
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{
  "name": "uptime",
  "spec": {"targets": {"inventory": "prod"}, "steps": [{"command": "uptime"}]}
}' $API/projects/web/jobs
```

## Live output

`GET /api/v1/projects/{p}/executions/{id}/output/stream` is a server-sent events stream:

- `output` events: a JSON chunk (`seq`, `ts`, `step`, `node`, `stream`, `data`), with
  `seq` as the event ID, so reconnecting with `Last-Event-ID` resumes where it left off;
- `progress` events when node or step results change;
- a final `status` event with the execution's status, after which the stream ends.

`GET …/output?after=<seq>&limit=<n>` pages through stored output instead.
