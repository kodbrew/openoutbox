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
| `OPENOUTBOX_TOKEN_PEPPER` | 32 or more characters. The HMAC key for tokens and addresses, and the source of the at-rest encryption keys. Do not lose or change it. When it is not set, `serve` generates one on its first start against a fresh database and keeps it in `OPENOUTBOX_DATA_DIR`. With several replicas (Docker Swarm), set it explicitly, as a secret. See [Running in production](/operations/production/#the-token-pepper). |

## General

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_LISTEN` | `:8080` | Address of the API and `/healthz`. Also used by `openoutbox healthcheck`. The admin UI has its own listener (`:8081`, see [Admin UI](#admin-ui)). |
| `OPENOUTBOX_ENV` | `production` | `development` lets `admin token-create` print the secret in plain text. `KB_ENV=development` is accepted too. |
| `OPENOUTBOX_DB_POOLER` | unset | `1` when PostgreSQL is behind PgBouncer in transaction pooling mode. |
| `OPENOUTBOX_DATA_DIR` | `/var/lib/openoutbox` | The data directory. The generated token pepper is kept here, in the file `token_pepper` (mode 0600), when `OPENOUTBOX_TOKEN_PEPPER` is not set. Mount a volume on it and back it up. The admin commands read the pepper from the same place. |
| `OPENOUTBOX_AUTO_MIGRATE` | unset | `true`: `serve` applies pending migrations before it starts, under a database lock, so replicas starting together apply them once. It needs a direct database connection and is refused together with `OPENOUTBOX_DB_POOLER=1`. Unset or `false`: `serve` never migrates; run `openoutbox migrate`. Other values stop the start. The admin commands never migrate. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. One JSON line per event. |

## Sending

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_SENDER` | `log` | `ses` to send through Amazon SES. `log` only logs and never sends. Any other value stops the start. |
| `OPENOUTBOX_SES_REGION` | `eu-central-1` | SES and SQS region. AWS credentials come from the standard credential chain. `HTTPS_PROXY` is honoured. |
| `OPENOUTBOX_MAX_RATE` | none | Recipients per second, for queue and relay together. Unset: the SES account's own rate, which the leader reads every 15 minutes (it needs `ses:GetAccount`; until the first read, 1 per second). A value above the SES rate is lowered to it, and a manual value set in the admin UI goes before it. See [SES limits](/concepts/ses-limits/). `0` or less stops the start; see [how to remove such a setting](/operations/upgrading/#a-rate-or-daily-limit-of-0). A value that is not a number is ignored with a warning in the log (`sender.setting_ignored`). |
| `OPENOUTBOX_ACCOUNT_DAILY` | `50000` | The SES account's 24-hour quota, used until the leader has read the real one from SES (every 15 minutes). `0` or less stops the start, as for `OPENOUTBOX_MAX_RATE`; a value that is not a number is ignored with a warning, and the default is used. |
| `OPENOUTBOX_RELAY_DAILY` | `5000` | The relay's rolling 24-hour share, in recipients, at most half of the daily limit. When it is used up the relay answers 451. `0`: the relay sends nothing and answers 451. Without `OPENOUTBOX_SMTP_LISTEN` nothing is set aside. |
| `OPENOUTBOX_RELAY_RATE` | `2` | The relay's share of the rate, in recipients per second, at most half of it. `0`: no value of its own, so half. Without `OPENOUTBOX_SMTP_LISTEN` nothing is set aside. |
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
| `OPENOUTBOX_DNS_DOH_URL` | none | A DNS-over-HTTPS server (RFC 8484), such as `https://cloudflare-dns.com/dns-query`, for every record lookup of the domain checks, the admin panel's record list and `openoutbox admin domain-dns` (TXT for SPF and DMARC, CNAME for DKIM, MX). The request goes through `HTTPS_PROXY` (`NO_PROXY` honoured), with 5 seconds per query and no redirects. Unset: the system's resolver. It must be an `https` URL, or the server does not start. See [Running without direct DNS](/operations/production/#running-without-direct-dns). |

With `OPENOUTBOX_SENDER=ses` the leader checks registered domains (every 30 seconds for due ones) in both modes, with no
further setting. It creates a missing SES identity; in the manual mode an identity that already exists is only read,
never changed by the checks, and the records it asks for follow that identity's settings. See
[AWS setup](/aws-setup/#domains-on-another-dns-provider-mixed-mode).

## Settings in the database

Some settings belong to one application or one domain. They are not environment variables: they are kept in
PostgreSQL, changed in the admin UI or with the admin API, and every change is audited.

| Setting | Of | Default | Meaning |
|---|---|---|---|
| MAIL FROM label | domain | `send` | The custom MAIL FROM domain is `<label>.<domain>`, or off. See [MAIL FROM domain](/aws-setup/#mail-from-domain). |
| Default From, display name | application | none | Used when a request has no From address or no display name. See [Default From](/concepts/applications/#default-from). |
| Reply-To mode | application | `sender_domains` (`any` for applications that existed before) | Which Reply-To addresses requests may set. See [Reply-To policy](/concepts/applications/#reply-to-policy). |

## Data and secrets

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_RETENTION` | `dry-run` | `off`, `dry-run` (runs the same SQL, then rolls back) or `on`. See [Retention](/concepts/retention/). |
| `OPENOUTBOX_RETENTION_CONTENT_DAYS` | `7` | Days a message's body, extra headers and attachments are kept (1 to 30). |
| `OPENOUTBOX_RETENTION_HASH_DAYS` | `30` | Days until recipients and reply-to are replaced by their HMACs and the subject is cleared (1 to 90). |
| `OPENOUTBOX_RETENTION_ROWS_DAYS` | `396` | Days a message row and its events are kept (13 months; 30 to 730). |
| `OPENOUTBOX_RETENTION_SUPPRESSION_DAYS` | `1096` | Days a suppression is kept after the address's last bounce or complaint (3 years; 365 to 3650). |
| `OPENOUTBOX_VAULT_AGE_RECIPIENTS` | none | `admin token-create` seals the new secret to these age recipients instead of printing it. |

A value out of its range stops the start. The admin UI can override the retention mode and the four periods at runtime
(they are kept in the database); the retention job reads the effective values at every run, and the admin API shows
each value with its source (`db` or `env`). Removing the override in the admin UI brings the environment value back.

## Admin UI

The admin UI and its API (`/admin/`, `/admin/api/`) are always on, on their own listener, `:8081` by default, apart
from the API on `:8080`. Open it by the server's address (`http://<server>:8081/admin/`) or put it behind your reverse
proxy. No origin has to be configured: the panel serves the host and scheme the browser used, refuses requests whose
`Origin` is another one, and ties each session to the origin it was signed in on.

While there is no user, the panel shows **Create the first admin** instead of the sign-in (see the
[quick start](/quick-start/#_3-create-the-first-admin)). It accepts the first admin only within 15 minutes of the
server process starting, and only if there was no user when the process started; after that it says **Setup timed
out. Restart the container to open it again.** Each replica counts from its own start. Once an admin exists, the
screen does not come back. Against DNS rebinding, the screen and its API answer only over `https` (directly, or
through a proxy listed in `OPENOUTBOX_ADMIN_TRUSTED_PROXIES`) or to a host that is an IP address or `localhost`; by a
host name over plain `http` they answer `403 first_run_host_not_allowed`.

::: warning Keep the admin listener private until the first admin exists
The first-run screen asks for no code and no token: until the first admin exists, anyone who can reach the admin
listener (`:8081`) can create it and own the instance. Keep the port private until setup is done: publish it on
`127.0.0.1` only (as the quick start and the shipped `compose.yaml` do), or reach it through a VPN, an SSH tunnel or a
firewall that admits only you. Open it to more people only afterwards. At start the server logs at `WARN` until when
the screen is open (`admin.first_run_open`), and the creation of the first admin is logged at `WARN`
(`admin.first_run`, with the account's id only). Its row in the audit log (`user.create`, `via: first_run`) keeps the
email, the client address and the browser.
:::

::: warning
Over plain `http` the password and the session cookie cross the network unencrypted. Open the panel by address only
on a network you trust (a VPN, an SSH tunnel), or put a reverse proxy with TLS in front of it. Over `https` the session
cookie is `Secure` with the `__Host-` prefix; over `http` it is a host-only `oob_admin` cookie (`HttpOnly`,
`SameSite=Strict`).

Browsers do not keep cookies apart by port. Opened by `http://<address>:8081`, the panel's cookie is also sent to
every other service on that address, on any port: any of them can read the session cookie and act as the signed-in
user. Use `https` with a name of its own, or keep the panel on a private network that runs nothing else you do not
trust.
:::

| Variable | Default | Meaning |
|---|---|---|
| `OPENOUTBOX_ADMIN_LISTEN` | `:8081` | The admin UI's listener. |
| `OPENOUTBOX_ADMIN_PUBLIC_URL` | none | The admin UI's origin as the browser sees it, for example `https://outbox.example.com` (no path). Optional; required with single sign-on, for the redirect URL. When set, password links are printed as full URLs instead of a path. |
| `OPENOUTBOX_ADMIN_SESSION_TTL` | `12h` | Idle timeout of a session (`5m` to `720h`); the panel's own background refreshes do not count as activity. A password session ends 30 days after sign-in at the latest, a single sign-on session 12 hours after it (the panel then goes back through the identity provider). |
| `OPENOUTBOX_ADMIN_AUTH_LOCAL` | `true` | Password sign-in. Turn it off to allow single sign-on only. |
| `OPENOUTBOX_ADMIN_TRUSTED_PROXIES` | none | Comma separated addresses or CIDRs of reverse proxies whose `X-Forwarded-For`, `X-Forwarded-Host` and `X-Forwarded-Proto` are trusted (the client address for the sign-in rate limit; the host and scheme the browser used). From any other peer these headers are ignored, and from a listed one only the right-most value counts (the one the proxy set). Set it when a proxy terminates TLS or changes the host. List the proxy's exact address, not a private range: any other host or container in a listed range could claim a client address or an origin. |
| `OPENOUTBOX_OIDC_ISSUER` | none | OpenID Connect issuer URL (Authentik, Keycloak, any provider with discovery). Turns single sign-on on. Needs `OPENOUTBOX_ADMIN_PUBLIC_URL`; the redirect URL to register is `<OPENOUTBOX_ADMIN_PUBLIC_URL>/admin/auth/oidc/callback`. |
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

See [Observability](/operations/observability/).
