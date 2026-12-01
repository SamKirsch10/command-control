---
title: Monitoring
weight: 6
description: Health checks, Prometheus metrics and logs.
---

# Monitoring

## Health checks

| Endpoint | Meaning |
|----------|---------|
| `/healthz` | Liveness: the process is up. |
| `/readyz` | Readiness: the database answers and migrations are applied. It fails while shutting down, so load balancers stop sending traffic. |

Workers serve both on their metrics listener (default `:9091`).

## Metrics

Prometheus metrics are at `/metrics` (on the main listener, or on `metrics.listen` if set):

| Metric | Meaning |
|--------|---------|
| `command_control_build_info` | Version and commit (labels) |
| `command_control_executions_started_total` | Executions handed to workers |
| `command_control_executions_total{status}` | Finished executions by status |
| `command_control_execution_duration_seconds` | Run time histogram |
| `command_control_queue_depth` | Queued executions at the last claim |

plus the standard Go and process metrics.

Useful alerts: a rising `executions_total{status="lost"}` (workers dropping off), a
`queue_depth` that stays high (no worker can take the work; the execution page says why).

## Logs

Logs go to stderr, as JSON by default (`log.format: text` for humans) at `info` level
(`log.level`: `debug`, `info`, `warn`, `error`). They never contain secret values.

## In the UI

- **Workers** (admins): each worker's status, labels, capabilities, load and certificate
  expiry.
- A repository's sync history, an inventory's last sync, a schedule's fire times and a
  webhook's recent requests each show what happened and why.
