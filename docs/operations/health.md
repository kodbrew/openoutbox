---
description: The health endpoint and the healthcheck command.
---

# Health checks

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

- The `sender.state` metric and the `sender.state` log event. A `paused` or `manual` state that has lasted 30 minutes
  is logged as `sender.paused_long`, and again every 5 minutes while it lasts.
- `queue.oldest_age`: how long the oldest message of a priority has been due
  ([example alert](/operations/observability/#alert-on-waiting-mail)). It also rises when the sender hangs.
- `queue.depth` per priority.
- The `message.sent_not_recorded` log event: SES took a message, but that could not be recorded. OpenOutbox had
  marked it `failed` with an unknown outcome, and no event of SES has corrected the status yet; or the message shows
  another SES message id than the log line, and went out twice; or, for relayed mail, the database was away for too long.
- The `sender.lookup_slow` log event: looking up the waiting mail of a priority takes long (`timeout`: too long). With
  `left_out`, it is left out for up to 30 seconds while the others go on. Critical mail that was found is not left out,
  however long that took. When the lookup found none, or ran into its limit, critical mail is left out as well: otherwise the
  other mail would wait for that lookup before every message.
- `sender.daily_usage`, the used part of the daily limit ([example alert at 80%](/operations/observability/#alert-on-the-daily-limit)).
- The `sender.account_read_failed` log event: the SES account's limits could not be read. It is logged once, not at
  every retry, and says which rate is used meanwhile.
- `retention.run` every hour (see [Retention jobs](/operations/retention-jobs/)).
