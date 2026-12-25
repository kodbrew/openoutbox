---
description: Logs, OpenTelemetry traces and metrics.
---

# Observability

## Logs

Logs are one JSON object per line on standard output. `LOG_LEVEL` sets the level. Each line has an `event` field with a
stable name, such as `message.sent`, `message.retry`, `sender.throttled`, `sender.state`, `smtp.auth_failed`,
`retention.run`, `process.start`.

Personal data is kept out: recipients appear as a domain and a count, token ids are shortened, and values under
secret-looking keys are replaced by `[Filtered]`. See [Security and privacy](/security/).

## Traces and metrics

OpenTelemetry export is off until you set an OTLP/HTTP endpoint:

```sh
OTEL_EXPORTER_OTLP_ENDPOINT=http://collector:4318
```

The standard `OTEL_*` variables apply. `OTEL_TRACES_EXPORTER=none`, `OTEL_METRICS_EXPORTER=none` and
`OTEL_SDK_DISABLED=true` turn signals off. The resource has `service.name` and `service.namespace` set to `openoutbox`,
and `service.version` when the binary knows its version. `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` override
them.

Every request gets a span, and an incoming `traceparent` is continued. Each send to SES gets its own span, **linked** to
the request that queued the message.

## Metrics

The names start with `OPENOUTBOX_METRICS_PREFIX` (default `openoutbox`). In Prometheus the dots become underscores and
counters end in `_total`.

| Metric | Type | Attributes |
|---|---|---|
| `<prefix>.messages` | counter | `app`, `priority`, `status` |
| `<prefix>.sender.throttles` | counter | `kind` |
| `<prefix>.queue.depth` | gauge | `priority` |
| `<prefix>.sender.state` | gauge | `state` (`normal`, `paused`, `warmup`, `paused_quota`, `manual`) |
| `<prefix>.sender.daily_usage` | gauge | none; recipients sent in the last 24 hours, queue and relay, as a part of the daily limit (0 to 1) |
| `<prefix>.sender.daily_used` | gauge | none; those recipients |
| `<prefix>.sender.daily_limit` | gauge | none; the daily limit that applies |
| `<prefix>.smtp.submissions` | counter | `result` |
| `<prefix>.feedback.events` | counter | `type`, `app` |
| `<prefix>.app.bounce_rate` | gauge | `app` |
| `<prefix>.app.complaint_rate` | gauge | `app` |
| `<prefix>.app.reputation_paused` | gauge | `app` |

The default metric export interval is 60 seconds (`OTEL_METRIC_EXPORT_INTERVAL`).

### Alert on the daily limit

Only the leader reports the three `daily` gauges. They are absent, not 0, on the other replicas, until the quota was
read from SES for the first time (unless an admin set the limit by hand), and for an account without a daily limit. While the leader changes, two replicas may
report for a moment, so take the maximum. A Prometheus rule that warns at 80%:

```yaml
groups:
  - name: openoutbox
    rules:
      - alert: OpenOutboxDailyLimit80
        expr: max(openoutbox_sender_daily_usage) >= 0.8
        for: 5m
        labels: { severity: warning }
        annotations:
          summary: OpenOutbox used {{ $value | humanizePercentage }} of its daily sending limit
```

[Bulk mail waits](/concepts/priorities/#bulk-share) once the queue has used 80% of its own share.
