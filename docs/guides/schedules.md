---
title: Schedules
weight: 9
description: Run jobs on a cron schedule.
---

# Schedules

A schedule runs a job at the times a cron expression gives, in a time zone, with fixed option
values. Add one from the job page: **Triggers → Add schedule**.

![A schedule's page with its next runs](../images/schedule.webp#gh-light-mode-only)
![A schedule's page with its next runs](../images/schedule-dark.webp#gh-dark-mode-only)

## Cron expressions

Five fields: minute, hour, day of month, month, day of week.

| Expression | Runs |
|------------|------|
| `*/15 * * * *` | Every 15 minutes |
| `0 2 * * *` | Every day at 02:00 |
| `30 6 * * mon-fri` | Weekdays at 06:30 |
| `0 0 1 jan,jul *` | Midnight on 1 January and 1 July |
| `0 9 13 * fri` | 09:00 on the 13th of each month **and** on every Friday |
| `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly` | The usual shortcuts |

Each field takes lists (`1,15`), ranges (`1-5`), steps (`*/10`, `5/20`) and names for
months and weekdays. As in standard cron, when both day of month and day of week are set, a
day matching either runs. Day of week 0 and 7 are both Sunday.

The form shows the next five run times as you type. Times are wall-clock times in the
schedule's time zone (an IANA name such as `Europe/Berlin`; default `UTC`): when the clocks
go forward, a time that doesn't exist runs at the shifted time (02:30 → 03:30); when they go
back, a time that happens twice runs once.

## Options

Schedules set fixed option values; anything not set uses the job's default. Required options
without a default must be set. Secret options can't be set by a schedule, because the value
would be stored unencrypted.

## When the server was down

A run more than a minute late counts as **missed**. What happens is up to `misfire`:

- `skip` (default): missed times are recorded and not run.
- `run-once`: a single catch-up run (never one per missed time), if the most recent missed
  time is within `misfire_grace` (default 1h). Older ones are recorded as missed.

## History

The schedule's page shows its next runs and each past fire time with its result:

| Result | Meaning |
|--------|---------|
| `started` | The run was queued (linked). |
| `skipped` | The job was still running and has `concurrency: skip`. |
| `missed` | The server wasn't running at that time. |
| `failed` | The run couldn't be queued, with the reason (for example an option the job no longer accepts). |

**Pause** stops a schedule without deleting it; **Resume** picks up from the next fire time.

## In Git

```yaml
apiVersion: command-control/v1
kind: Schedule
metadata:
  name: nightly-backup
spec:
  job: backup
  cron: "0 2 * * *"
  timezone: Europe/Berlin
  options: {target: s3}
  misfire: run-once
  misfire_grace: 2h
  enabled: true
```

## With several servers

Every server checks for due schedules once a second, and each fire time is claimed in the
database by exactly one of them, so a run never happens twice. See
[Several servers](../operations/deployment.md#several-servers).
