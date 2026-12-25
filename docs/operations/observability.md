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
| `<prefix>.queue.depth` | gauge | `priority`; the queued messages, due or not |
| `<prefix>.queue.oldest_age` | gauge | `priority`; seconds, see [below](#alert-on-waiting-mail) |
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

Every replica reports the two `queue` gauges and `sender.state`, whoever leads, every 15 seconds from the database. They
all read the same data, so take the maximum over the replicas, not the sum. A replica that cannot read them reports
nothing, not its last value.

`sender.state` can differ in one case: when only the queue's own part of the daily limit is used up, the leader reports
`paused_quota` and the others `normal` or `warmup`, because the relay still sends. The maximum then shows both states at 1. The other
states, `manual` among them, are the same on every replica.

### Alert on waiting mail

`queue.oldest_age` is how long the oldest message of a class has been due without being finished, in seconds. A retry that
is planned for later counts from its planned time; a message that is being sent counts too. It is 0 when nothing waits, so
a missing series means that nobody reports. It does not depend on the sender, and rises also when the sender hangs.

It rises for good reasons as well:

- an admin paused sending, or SES throttled and sending cools down;
- the daily limit is used up, or a message goes to more recipients than what is left of it (or than the whole daily share);
- bulk mail waits, because the queue has used 80% of its daily share or bulk has used its own part;
- the application is stopped by its [reputation gate](/concepts/reputation/) (critical mail still goes);
- more mail was queued than the rate allows;
- a replica stopped while it was sending: that message counts until it is marked `failed`, for up to 6 minutes.

So alert on critical and transactional mail, later than those 6 minutes, and not while sending is paused by hand:

```yaml
groups:
  - name: openoutbox-queue
    rules:
      - alert: OpenOutboxMailWaits
        expr: |
          max by (priority) (openoutbox_queue_oldest_age{priority=~"critical|transactional"}) > 600
          unless on () (max(openoutbox_sender_state{state="manual"}) == 1)
        for: 5m
        labels: { severity: critical }
        annotations:
          summary: The oldest {{ $labels.priority }} message has waited for {{ $value | humanizeDuration }}
      - alert: OpenOutboxQueueNotReported
        expr: absent(openoutbox_queue_oldest_age)
        for: 10m
        labels: { severity: critical }
        annotations:
          summary: No OpenOutbox replica reports its queue
```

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
