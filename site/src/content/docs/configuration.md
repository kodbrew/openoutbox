---
title: Configuration
description: Every environment variable OpenOutbox reads, with defaults.
---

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
| `OPENOUTBOX_TOKEN_PEPPER` | 32 or more characters. The HMAC key for tokens and addresses, and the source of the at-rest encryption keys. Do not lose or change it. |

## General

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_LISTEN` | `:8080` | Address of the API and `/healthz`. Also used by `openoutbox healthcheck`. |
| `OPENOUTBOX_ENV` | `production` | `development` lets `admin token-create` print the secret in plain text. `KB_ENV=development` is accepted too. |
| `OPENOUTBOX_DB_POOLER` | unset | `1` when PostgreSQL is behind PgBouncer in transaction pooling mode. |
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
| `OPENOUTBOX_CLOUDFLARE_TOKEN` | none | Lets the leader write the DNS records of domains in the token's Cloudflare account (auto DNS mode), and enables the ACME DNS challenge. Other domains, and every domain without a token, are in the manual DNS mode: you publish the records. |

With `OPENOUTBOX_SENDER=ses` the leader checks registered domains (every 30 seconds for due ones) in both modes, with no
further setting. It creates a missing SES identity; in the manual mode an identity that already exists is only read,
never changed, and the records it asks for follow that identity's settings. See
[AWS setup](/openoutbox/aws-setup/#domains-on-another-dns-provider-mixed-mode).

## Data and secrets

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_RETENTION` | `dry-run` | `off`, `dry-run` (runs the same SQL, then rolls back) or `on`. See [Retention](/openoutbox/concepts/retention/). |
| `OPENOUTBOX_RETENTION_CONTENT_DAYS` | `7` | Days a message's body, extra headers and attachments are kept (1 to 30). |
| `OPENOUTBOX_RETENTION_HASH_DAYS` | `30` | Days until recipients and reply-to are replaced by their HMACs and the subject is cleared (1 to 90). |
| `OPENOUTBOX_RETENTION_ROWS_DAYS` | `396` | Days a message row and its events are kept (13 months; 30 to 730). |
| `OPENOUTBOX_RETENTION_SUPPRESSION_DAYS` | `1096` | Days a suppression is kept after the address's last bounce or complaint (3 years; 365 to 3650). |
| `OPENOUTBOX_VAULT_AGE_RECIPIENTS` | none | `admin token-create` seals the new secret to these age recipients instead of printing it. |

A value out of its range stops the start. The admin UI can override the retention mode and the four periods at runtime
(they are kept in the database); the retention job reads the effective values at every run, and the admin API shows
each value with its source (`db` or `env`). Removing the override in the admin UI brings the environment value back.

## Admin UI

The admin UI and its API (`/admin/`, `/admin/api/`) are off until `OPENOUTBOX_ADMIN_URL` is set. Create the first user
with [`openoutbox user create`](/openoutbox/admin-commands/#admin-ui-users).

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_ADMIN_URL` | none | The admin UI's origin as the browser sees it, for example `https://outbox.example.com` (no path). Turns the admin UI on. Requests that change something must come from this origin, and password links point here. |
| `OPENOUTBOX_ADMIN_LISTEN` | none | Serve the admin UI on its own address, for example `:8081`, instead of `OPENOUTBOX_LISTEN`. Use it to expose only the admin UI through a reverse proxy, without the API. |
| `OPENOUTBOX_ADMIN_SECURE_COOKIES` | `true` with an `https` URL | Secure session cookie (`__Host-` prefix). Leave it on behind TLS. |
| `OPENOUTBOX_ADMIN_SESSION_TTL` | `12h` | Idle timeout of a session (`5m` to `720h`). A session ends 30 days after sign-in at the latest. |
| `OPENOUTBOX_ADMIN_AUTH_LOCAL` | `true` | Password sign-in. Turn it off to allow single sign-on only. |
| `OPENOUTBOX_ADMIN_TRUSTED_PROXIES` | none | Comma separated addresses or CIDRs of reverse proxies whose `X-Forwarded-For` is trusted, for the sign-in rate limit. |
| `OPENOUTBOX_OIDC_ISSUER` | none | OpenID Connect issuer URL (Authentik, Keycloak, any provider with discovery). Turns single sign-on on. The redirect URL to register is `<OPENOUTBOX_ADMIN_URL>/admin/auth/oidc/callback`. |
| `OPENOUTBOX_OIDC_CLIENT_ID` | none | Required with the issuer. |
| `OPENOUTBOX_OIDC_CLIENT_SECRET` | none | Required with the issuer. Use the `_FILE` form. |
| `OPENOUTBOX_OIDC_SCOPES` | `openid email profile` | Space or comma separated. |
| `OPENOUTBOX_OIDC_GROUPS_CLAIM` | `groups` | The claim (ID token or userinfo) that lists the user's groups. |
| `OPENOUTBOX_OIDC_ADMIN_GROUP` | none | Members of this group are admins, everyone else a viewer; checked at every sign-in. Without it, roles are set in the admin UI. |
| `OPENOUTBOX_OIDC_AUTO_CREATE` | `false` | Create an unknown user (as a viewer) at the first sign-in. Otherwise only invited users and admin group members get in. |
| `OPENOUTBOX_OIDC_LINK_EXISTING` | `false` | Let a provider-verified email take over an account that already signed in with a password. |
| `OPENOUTBOX_OIDC_BUTTON_LABEL` | `Single sign-on` | Text of the sign-in button. |

## Observability

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_METRICS_PREFIX` | `openoutbox` | First part of the service's own metric names. A letter, then letters, digits or `_`, up to 63 characters. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | none | OTLP/HTTP endpoint. Without it no spans or metrics are exported. |
| `OTEL_*` | | The standard variables apply: `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`, `OTEL_TRACES_EXPORTER`, `OTEL_METRICS_EXPORTER`, `OTEL_SDK_DISABLED`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`, `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, `OTEL_TRACES_SAMPLER`, `OTEL_METRIC_EXPORT_INTERVAL`. |

See [Observability](/openoutbox/operations/observability/).
