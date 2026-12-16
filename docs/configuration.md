---
description: Every environment variable OpenOutbox reads, with defaults.
---

# Configuration

OpenOutbox is configured with environment variables only.

## Names

Every setting has an `OPENOUTBOX_` name, for example `OPENOUTBOX_DATABASE_URL`. The same setting is also accepted with the
earlier `KBMAIL_` prefix (`KBMAIL_DATABASE_URL`), so existing deployments keep working. When both are set,
`OPENOUTBOX_` wins. An empty value counts as unset.

## Secrets from files

Every `OPENOUTBOX_` setting also has a `_FILE` form, for example `OPENOUTBOX_TOKEN_PEPPER_FILE=/etc/openoutbox/pepper`. The
value is read from that file, with surrounding whitespace removed. This is meant for Docker secrets. The lookup order for
one setting is: `OPENOUTBOX_X_FILE`, `OPENOUTBOX_X`, `KBMAIL_X_FILE`, `KBMAIL_X`. A `_FILE` that points to an unreadable
file is an error, not a fall-through to the next name.

`LOG_LEVEL`, the `OTEL_*` variables and the AWS variables are standard names, read as they are.

## Required

| Variable | Meaning |
|---|---|
| `OPENOUTBOX_DATABASE_URL` | PostgreSQL connection URL. |
| `OPENOUTBOX_TOKEN_PEPPER` | 32 or more characters. The HMAC key for tokens and addresses, and the source of the at-rest encryption keys. Do not lose or change it. When it is not set, the server generates one on its first start and keeps it in `/var/lib/openoutbox`; see [Running in production](/operations/production/#the-token-pepper). |

<!-- ASSUMES: pepper generation into /var/lib/openoutbox when OPENOUTBOX_TOKEN_PEPPER is unset (product decision b). Today the variable is required. -->

## General

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_LISTEN` | `:8080` | Address of the API and `/healthz`. Also used by `openoutbox healthcheck`. |
| `OPENOUTBOX_ENV` | `production` | `development` lets `admin token-create` print the secret in plain text. `KB_ENV=development` is accepted too. |
| `OPENOUTBOX_DB_POOLER` | unset | `1` when PostgreSQL is behind PgBouncer in transaction pooling mode. |
| `OPENOUTBOX_AUTO_MIGRATE` | unset | `true`: `serve` applies pending migrations before it starts. |

<!-- ASSUMES: OPENOUTBOX_AUTO_MIGRATE (product decision a). -->
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. One JSON line per event. |

## Sending

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_SENDER` | `log` | `ses` to send through Amazon SES. `log` only logs and never sends. Any other value stops the start. |
| `OPENOUTBOX_SES_REGION` | `eu-central-1` | SES and SQS region. AWS credentials come from the standard credential chain. `HTTPS_PROXY` is honoured. |
| `OPENOUTBOX_MAX_RATE` | `12` | Recipients per second for queued mail. |
| `OPENOUTBOX_ACCOUNT_DAILY` | `50000` | The SES account's 24-hour quota, used until the leader has read the real one from SES (every 15 minutes). The queue's share is quota × 0.97 minus the relay's share. |
| `OPENOUTBOX_RELAY_DAILY` | `5000` | The relay's rolling 24-hour share, in recipients. When it is used up the relay answers 451. |
| `OPENOUTBOX_RELAY_RATE` | `2` | The relay's share of the account rate, in recipients per second. |
| `OPENOUTBOX_TEST_ALLOW` | none | Comma separated extra addresses a test token really sends to, besides the SES mailbox simulator. |

## Feedback

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_SES_CONFIG_SET` | none | The SES configuration set whose events go to SNS and then SQS. |
| `OPENOUTBOX_SQS_QUEUE_URL` | none | The event queue. The leader long-polls it. Without it no events are read. |
| `OPENOUTBOX_DSN_DOMAINS` | none | Comma separated sender domains whose relayed mail gets an RFC 3464 bounce report from OpenOutbox when a remote server bounces it after SES accepted it. Only for domains without SES email feedback forwarding. |

## SMTP

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_SMTP_LISTEN` | none | Turns SMTP on, for example `:587`. |
| `OPENOUTBOX_SMTP_DOMAIN` | none | Required with SMTP. The name in the greeting and the certificate. |
| `OPENOUTBOX_SMTP_ALT_NAMES` | none | Comma separated further host names on the ACME certificate. Adding one gets a new certificate. |
| `OPENOUTBOX_SMTP_ACME` | none | `1`: get the certificate from Let's Encrypt (DNS-01 on Cloudflare). Needs `OPENOUTBOX_CLOUDFLARE_TOKEN`. |
| `OPENOUTBOX_SMTP_CERT_PATH`, `OPENOUTBOX_SMTP_KEY_PATH` | none | Certificate files when ACME is not used. Reloaded when they change. |
| `OPENOUTBOX_ACME_DIRECTORY` | Let's Encrypt | Another ACME directory URL (staging, tests). |

## Sender domains

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_CLOUDFLARE_TOKEN` | none | Enables sender domain automation (SES identity and DNS records) and the ACME DNS challenge. With `OPENOUTBOX_SENDER=ses`, the leader sets up registered domains: it checks a domain again every minute while it is being set up, every 6 hours once it is ready, and every hour when it is not on Cloudflare. |

## Data and secrets

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_RETENTION` | `dry-run` | `off`, `dry-run` (runs the same SQL, then rolls back) or `on`. See [Retention](/concepts/retention/). |
| `OPENOUTBOX_VAULT_AGE_RECIPIENTS` | none | `admin token-create` seals the new secret to these age recipients instead of printing it. |

## Observability

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_METRICS_PREFIX` | `openoutbox` | First part of the service's own metric names. A letter, then letters, digits or `_`, up to 63 characters. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | OTLP/HTTP endpoint. Without it no spans or metrics are exported. |
| `OTEL_*` | | The standard variables apply: `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER`, `OTEL_SDK_DISABLED`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, `OTEL_TRACES_SAMPLER`, `OTEL_METRIC_EXPORT_INTERVAL`. |

See [Observability](/operations/observability/).
