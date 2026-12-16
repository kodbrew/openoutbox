# OpenOutbox

A self-hosted sending service on top of Amazon SES. Applications hand their mail to OpenOutbox, through an HTTP/gRPC API, an SDK
or SMTP. OpenOutbox then does the work each application would otherwise rebuild for itself: a durable queue, priorities,
retries, SES rate and quota limits, bounce and complaint handling, and per-application reputation.

**Documentation:** <https://kodbrew.github.io/openoutbox/>

[![CI](https://github.com/kodbrew/openoutbox/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/kodbrew/openoutbox/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/kodbrew/openoutbox/badge)](https://scorecard.dev/viewer/?uri=github.com/kodbrew/openoutbox)

It runs as one Go binary with PostgreSQL as its only store. Two or more replicas share the work, and one leader sends.

## Features

- **Queue with priorities.** Three classes (critical > transactional > bulk). Within a class, applications are served in
  weighted fair order, with starvation protection. Retries use backoff. A message whose SES outcome is unknown is never
  sent twice.
- **SES limits held centrally.** One rate limiter covers all applications, with cooldown and warm-up when SES throttles.
  The daily quota is tracked over a rolling 24 hours, and bulk mail has its own share.
- **Feedback.** SES events arrive through SNS and SQS and are applied as statuses. Permanent bounces and complaints are
  suppressed per sender domain; repeated transient bounces are suppressed for a while.
- **Per-application reputation gate.** When an application crosses the bounce or complaint threshold, its non-critical
  mail stops. It resumes on its own after clean hours.
- **Applications and tokens.** Each application has sender rules (`a@domain`, `*@domain`), reserved addresses, and hourly
  and daily limits. Tokens come in live and test modes. A test token sends only to an allowlist and records everything
  else. Tokens carry scopes, and the database stores only HMACs of them.
- **Idempotency.** For 24 hours, the same idempotency key with the same request returns the first message. A different
  request under the same key is refused. After 24 hours the key starts a new message.
- **SMTP submission** for software that cannot use the SDK. STARTTLS is required, followed by AUTH PLAIN, where the user
  name is the token id and the password is the secret. The submission goes through the same rules as the API.
- **SMTP relay** for a mail server's outgoing human mail (for example Stalwart). The message goes to SES byte for byte,
  so Bcc, threading and signatures survive. It is sent during the SMTP transaction, and SES's outcome becomes the SMTP
  reply. Nothing is stored. The relay takes its share of the account rate from a bucket shared by all replicas.
- **Sender domains on autopilot (optional).** You register an address, and OpenOutbox creates the SES identity (Easy DKIM,
  custom MAIL FROM) and writes the DNS records through Cloudflare. It never overwrites a record that differs.
- **Retention.** With `OPENOUTBOX_RETENTION=on` (the example compose.yaml sets it), content is purged after 7 days,
  addresses are replaced by keyed hashes after 30 days, and rows are deleted after 13 months. The binary default is
  `dry-run`, which only counts.
- **Observability.** Structured JSON logs with masked addresses, OpenTelemetry traces and metrics, and one span per send
  linked to the request that queued it.

## Parts

| Path | What |
|---|---|
| `proto/openoutbox/v1` | API contract: `MailService` (Send, GetMessage, ListEvents, RemoveSuppression), `DomainService` |
| `cmd/openoutbox` | `serve`, `migrate`, `healthcheck`, `admin …` |
| `internal/api` | Connect handler (gRPC, gRPC-Web and JSON over HTTP on one endpoint), the SMTP relay's entry points |
| `internal/smtpsrv` | SMTP submission and relay |
| `internal/dispatch`, `internal/sched`, `internal/limiter` | The leader's sender, the fair scheduler, the rate limiter |
| `internal/store` | PostgreSQL (works through PgBouncer transaction pooling: no session state) |
| `internal/feedback`, `internal/sesevents` | SES events, suppressions, reputation |
| `internal/domains`, `internal/cloudflare`, `internal/certs` | Sender domain automation, ACME certificate for SMTP |
| `sdk/openoutbox`, `sdk/ts` | Go and TypeScript SDKs |
| `deploy/migrations` | Schema (goose, embedded in the binary) |

## Quick start

Run it locally with Docker Compose and the `log` sender (mail is queued and logged, never sent, no AWS account needed).
The steps are on the documentation site: <https://kodbrew.github.io/openoutbox/quick-start/>.

To build from source: `make tools gen lint test build`. Tests start PostgreSQL with Docker (testcontainers), or use
`OPENOUTBOX_TEST_DATABASE_URL`.

## Configuration

Every variable also has a `_FILE` form (the value is read from that file), for Docker secrets. Variables with the
earlier `KBMAIL_` prefix (`KBMAIL_DATABASE_URL`, …) are still accepted for compatibility; `OPENOUTBOX_` wins when both
are set.

| Variable | Default | |
|---|---|---|
| `OPENOUTBOX_DATABASE_URL` | required | |
| `OPENOUTBOX_DB_POOLER` | | `1` behind PgBouncer transaction pooling |
| `OPENOUTBOX_TOKEN_PEPPER` | required | 32+ bytes; HMAC key of tokens and addresses, and the source of the at-rest encryption keys |
| `OPENOUTBOX_LISTEN` | `:8080` | API and `/healthz` |
| `OPENOUTBOX_ADMIN_LISTEN` | `:8081` | admin UI, always on; open it by address or behind a reverse proxy (plain http sends the password unencrypted) |
| `OPENOUTBOX_SENDER` | `log` | `ses` to send |
| `OPENOUTBOX_SES_REGION` | `eu-central-1` | AWS credentials from the standard chain; `HTTPS_PROXY` is honoured |
| `OPENOUTBOX_MAX_RATE` | `12` | recipients per second for queued mail |
| `OPENOUTBOX_ACCOUNT_DAILY` | `50000` | the SES account's 24-hour quota until the leader has read it from SES (every 15 minutes); the queue's share is quota × 0.97 − the relay's share |
| `OPENOUTBOX_RELAY_DAILY` | `5000` | the relay's rolling 24-hour share; when it is used up the relay answers 451 |
| `OPENOUTBOX_RELAY_RATE` | `2` | the relay's share, recipients per second |
| `OPENOUTBOX_SES_CONFIG_SET` | | SES configuration set whose events go to SNS → SQS |
| `OPENOUTBOX_SQS_QUEUE_URL` | | event queue, long-polled by the leader |
| `OPENOUTBOX_DSN_DOMAINS` | | sender domains (comma separated) whose relay mail gets an RFC 3464 bounce report from the service when a remote server bounces it after SES accepted it; only for domains without SES email feedback forwarding |
| `OPENOUTBOX_TEST_ALLOW` | | extra addresses a test token really sends to (comma separated), besides the SES mailbox simulator |
| `OPENOUTBOX_RETENTION` | `dry-run` | `off`, `dry-run` (runs the same SQL and rolls back) or `on` |
| `OPENOUTBOX_SMTP_LISTEN` | | enables SMTP (e.g. `:587`) |
| `OPENOUTBOX_SMTP_DOMAIN` | required with SMTP | greeting and certificate name |
| `OPENOUTBOX_SMTP_ALT_NAMES` | | further host names on the ACME certificate (comma separated), e.g. an old and a new name of the same endpoint; adding one obtains a new certificate |
| `OPENOUTBOX_SMTP_ACME` | | `1`: the certificate comes from Let's Encrypt (DNS-01 on Cloudflare, `OPENOUTBOX_CLOUDFLARE_TOKEN`) |
| `OPENOUTBOX_SMTP_CERT_PATH`, `OPENOUTBOX_SMTP_KEY_PATH` | | certificate files otherwise (reloaded when they change) |
| `OPENOUTBOX_ACME_DIRECTORY` | Let's Encrypt | another ACME directory (tests, staging) |
| `OPENOUTBOX_CLOUDFLARE_TOKEN` | | DNS automation and ACME; only the record types the service needs are written |
| `OPENOUTBOX_VAULT_AGE_RECIPIENTS` | | `admin token-create` seals the new secret to these age recipients instead of printing it |
| `LOG_LEVEL` | `info` | one JSON line per event |
| `OPENOUTBOX_METRICS_PREFIX` | `openoutbox` | first part of the service's own metric names (`openoutbox.messages`, `openoutbox.queue.depth`, `openoutbox.sender.state`, …; in Prometheus `openoutbox_messages_total`, …) |
| `OPENOUTBOX_ENV` | `production` | `development` only lets `admin token-create` print the secret in plain text |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | | OTLP/HTTP endpoint; without it no spans or metrics are exported. The standard `OTEL_*` variables apply (`OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER`, …) |

## Contributing

Contributions are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md) and [MAINTAINERS.md](MAINTAINERS.md). Questions go to
[Discussions](https://github.com/kodbrew/openoutbox/discussions).

## License

The server is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`, `LICENSE`). The Go and TypeScript SDKs
(`sdk/openoutbox`, `sdk/ts`) are licensed under the Apache License 2.0 (`Apache-2.0`, their own `LICENSE` files), so applications that
embed them are not bound by the AGPL.
