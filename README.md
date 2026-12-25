<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/svg/logo/openoutbox-logo-color-on-dark.svg">
    <img src="brand/svg/logo/openoutbox-logo-color.svg" alt="OpenOutbox" height="56">
  </picture>
</p>

<p align="center">
  <b>Mail for all your apps, through one careful queue.</b><br>
  Self-hosted. Open source. One binary and PostgreSQL, sending through Amazon SES.
</p>

<p align="center">
  <a href="https://kodbrew.github.io/openoutbox/">Documentation</a> ·
  <a href="https://kodbrew.github.io/openoutbox/quick-start/">Quick start</a> ·
  <a href="https://kodbrew.github.io/openoutbox/sending/api/">API</a>
</p>

<p align="center">
  <a href="https://github.com/kodbrew/openoutbox/actions/workflows/ci.yml"><img src="https://github.com/kodbrew/openoutbox/actions/workflows/ci.yml/badge.svg?branch=master" alt="CI"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/kodbrew/openoutbox"><img src="https://api.scorecard.dev/projects/github.com/kodbrew/openoutbox/badge" alt="OpenSSF Scorecard"></a>
</p>

---

A self-hosted sending service on top of Amazon SES. Applications hand their mail to OpenOutbox, through an HTTP/gRPC API, an SDK
or SMTP. OpenOutbox then does the work each application would otherwise rebuild for itself: a durable queue, priorities,
retries, SES rate and quota limits, bounce and complaint handling, and per-application reputation.

It runs as one Go binary with PostgreSQL as its only store. Two or more replicas share the work, and one leader sends.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/diagrams/readme-system-dark.svg">
  <img src="docs/public/diagrams/readme-system-light.svg" width="700" alt="Your apps call the API (gRPC, Connect, JSON); other software uses SMTP submission. Both store the message in the queue in PostgreSQL. The sender, on the leader only, sends it to Amazon SES. SES events come back through SNS and SQS to the feedback reader, which updates statuses and suppressions. A mail server uses the SMTP relay, which passes its mail to SES byte for byte during the session, without the queue.">
</picture>

Bounces, complaints and deliveries come back as SES events. The leader reads them from SQS and turns them into message
statuses and suppressions:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/public/diagrams/readme-feedback-dark.svg">
  <img src="docs/public/diagrams/readme-feedback-light.svg" width="700" alt="SES configuration set, SNS topic, SQS queue, OpenOutbox leader. A delivery makes a message delivered, a permanent bounce bounced, a complaint complained. Per sender domain, a permanent bounce or a complaint suppresses the address until it is removed, and three soft bounces in a row suppress it for 7 days.">
</picture>

The [guide](https://kodbrew.github.io/openoutbox/how-it-works/) explains the whole path.

## Features

- **Queue with priorities.** Three classes (critical > transactional > bulk). Within a class, applications are served in
  weighted fair order, with starvation protection. Retries use backoff. Mail is sent at least once;
  [in rare cases a message can go out twice](https://kodbrew.github.io/openoutbox/concepts/retries/#at-least-once).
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
| `proto/openoutbox/v1` | API contract: `MailService` (Send, GetMessage, ListEvents, RemoveSuppression, GetSuppression, GetIdentity), `DomainService` |
| `cmd/openoutbox` | `serve`, `migrate`, `healthcheck`, `admin …` |
| `internal/api` | Connect handler (gRPC, gRPC-Web and JSON over HTTP on one endpoint), the SMTP relay's entry points |
| `internal/smtpsrv` | SMTP submission and relay |
| `internal/dispatch`, `internal/sched`, `internal/limiter` | The leader's sender, the fair scheduler, the rate limiter |
| `internal/store` | PostgreSQL (works through PgBouncer transaction pooling: no session state) |
| `internal/feedback`, `internal/sesevents` | SES events, suppressions, reputation |
| `internal/domains`, `internal/cloudflare`, `internal/certs` | Sender domain automation, ACME certificate for SMTP |
| `sdk/openoutbox`, `sdk/ts`, `sdk/kotlin` | Go SDK (its own Go module), TypeScript SDK (`@openoutbox/node`) and Kotlin/JVM SDK (`com.kodbrew:openoutbox`) |
| `deploy/migrations` | Schema (goose, embedded in the binary) |
| `docs/` | Documentation site (VitePress), published at <https://kodbrew.github.io/openoutbox/> |
| `brand/` | Brand kit: logo, mark, icons and social images, generated by `brand/scripts` |

## Quick start

Run the published image with the `log` sender: mail is queued and logged, never sent, and no AWS account is needed.

```sh
docker network create openoutbox
docker run -d --name openoutbox-db --network openoutbox -p 127.0.0.1:5432:5432 \
  -e POSTGRES_USER=openoutbox -e POSTGRES_PASSWORD=openoutbox -e POSTGRES_DB=openoutbox postgres:18-alpine
docker run -d --name openoutbox --network openoutbox --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -p 127.0.0.1:8081:8081 -v openoutbox-data:/var/lib/openoutbox \
  -e OPENOUTBOX_DATABASE_URL='postgres://openoutbox:openoutbox@openoutbox-db:5432/openoutbox?sslmode=disable' \
  -e OPENOUTBOX_AUTO_MIGRATE=true -e OPENOUTBOX_SENDER=log ghcr.io/kodbrew/openoutbox:0.3.0
```

Within 15 minutes, open the admin panel at <http://127.0.0.1:8081/admin/> and create the first admin on its setup
screen; no command is needed. Until that admin exists, anyone who can reach port 8081 can create it, so keep the port
on `127.0.0.1` (as above) or behind a VPN until then. If the screen says the setup timed out, restart the container
(`docker restart openoutbox`) to open it again. The
[quick start](https://kodbrew.github.io/openoutbox/quick-start/) walks through a first application, token and message.

To build from source: `make tools gen lint test build`. Tests start PostgreSQL with Docker (testcontainers), or use
`OPENOUTBOX_TEST_DATABASE_URL`. The documentation site is in `docs/` (VitePress): `cd docs && npm ci && npm run dev`.

## Configuration

Every variable also has a `_FILE` form (the value is read from that file), for Docker secrets. Variables with the
earlier `KBMAIL_` prefix (`KBMAIL_DATABASE_URL`, …) are still accepted for compatibility; `OPENOUTBOX_` wins when both
are set.

| Variable | Default | |
|---|---|---|
| `OPENOUTBOX_DATABASE_URL` | required | |
| `OPENOUTBOX_DB_POOLER` | | `1` behind PgBouncer transaction pooling |
| `OPENOUTBOX_AUTO_MIGRATE` | | `true`: `serve` applies pending migrations before it starts (under a lock; needs a direct connection, so not with `OPENOUTBOX_DB_POOLER=1`). Otherwise run `openoutbox migrate` |
| `OPENOUTBOX_TOKEN_PEPPER` | generated | 32+ bytes; HMAC key of tokens and addresses, and the source of the at-rest encryption keys. Unset: `serve` generates one on a fresh database and keeps it in `OPENOUTBOX_DATA_DIR`. The database keeps a fingerprint and the server refuses a pepper that does not match. With several replicas (Docker Swarm), set it explicitly. Back it up: without it every API token, SMTP secret and sealed secret stops working |
| `OPENOUTBOX_DATA_DIR` | `/var/lib/openoutbox` | holds the generated pepper (`token_pepper`, mode 0600); mount a volume here |
| `OPENOUTBOX_LISTEN` | `:8080` | API and `/healthz` |
| `OPENOUTBOX_ADMIN_LISTEN` | `:8081` | admin UI, always on; open it by address or behind a reverse proxy (plain http sends the password unencrypted) |
| `OPENOUTBOX_SENDER` | `log` | `ses` to send |
| `OPENOUTBOX_SES_REGION` | `eu-central-1` | AWS credentials from the standard chain; `HTTPS_PROXY` is honoured |
| `OPENOUTBOX_MAX_RATE` | | recipients per second for queue and relay together. Unset: the SES account's own rate, read every 15 minutes (`ses:GetAccount`; 1 per second until the first read). Never above the SES rate |
| `OPENOUTBOX_ACCOUNT_DAILY` | `50000` | the SES account's 24-hour quota until the leader has read it from SES (every 15 minutes) |
| `OPENOUTBOX_RELAY_DAILY` | `5000` | the relay's rolling 24-hour share, at most half of the limit; when it is used up the relay answers 451. Taken out only with `OPENOUTBOX_SMTP_LISTEN` |
| `OPENOUTBOX_RELAY_RATE` | `2` | the relay's share of the rate, recipients per second, at most half of it. Taken out only with `OPENOUTBOX_SMTP_LISTEN` |
| `OPENOUTBOX_SES_CONFIG_SET` | | SES configuration set whose events go to an SNS topic and on to the SQS queue |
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
| `OPENOUTBOX_METRICS_PREFIX` | `openoutbox` | first part of the service's own metric names (`openoutbox.messages`, `openoutbox.queue.depth`, `openoutbox.queue.oldest_age`, `openoutbox.sender.state`, …; in Prometheus `openoutbox_messages_total`, …) |
| `OPENOUTBOX_ENV` | `production` | `development` only lets `admin token-create` print the secret in plain text |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | | OTLP/HTTP endpoint; without it no spans or metrics are exported. The standard `OTEL_*` variables apply (`OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER`, …) |

## Contributing

Contributions are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md) and [MAINTAINERS.md](MAINTAINERS.md). Questions go to
[Discussions](https://github.com/kodbrew/openoutbox/discussions).

## License

The server is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`, `LICENSE`). The Go, TypeScript and Kotlin SDKs
(`sdk/openoutbox`, `sdk/ts`, `sdk/kotlin`) are licensed under the Apache License 2.0 (`Apache-2.0`, their own `LICENSE` files), so applications that
embed them are not bound by the AGPL.
