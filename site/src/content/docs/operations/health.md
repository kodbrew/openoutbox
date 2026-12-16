---
title: Health checks
description: The health endpoint and the healthcheck command.
---

## `/healthz`

`GET /healthz` on the API port answers `204 No Content` when the process is up and serving. It does not check
PostgreSQL or SES. It does not appear in traces, logs or metrics.

## `openoutbox healthcheck`

The binary has a built-in client for container health checks. It calls `http://127.0.0.1:<port>/healthz` on the port of
`OPENOUTBOX_LISTEN` and exits non-zero unless the answer is `204`. This works in an image that has no `curl`:

```yaml
healthcheck:
  test: ["CMD", "openoutbox", "healthcheck"]
  interval: 15s
```

## Checking the database

`openoutbox admin noop` pings PostgreSQL and exits. It changes nothing.

## What to watch

- The `sender.state` metric and the `sender.state` log event. A state other than `normal` for a long time is logged as
  `sender.paused_long` after 30 minutes.
- `queue.depth` per priority.
- `retention.run` every hour (see [Retention jobs](/openoutbox/operations/retention-jobs/)).
