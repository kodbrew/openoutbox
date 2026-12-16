---
description: What changes between the quick start and a real installation, from the pepper and backups to TLS, SES and retention.
---

# Running in production

The [quick start](/quick-start/) is a trial. A real installation keeps the same two parts, the OpenOutbox image and PostgreSQL, and adds the things on this page.

## Pin and verify the image

Use a version tag, never a moving one: there is no `latest`. Check the cosign signature before you run a new version, see [Released images](/operations/upgrading/#released-images).

## The token pepper

The pepper is the server secret that token secrets and stored addresses are hashed with. It also derives the keys that encrypt the SMTP certificate data at rest. Lose it, or change it, and every token stops working.

- **Generated.** Without `OPENOUTBOX_TOKEN_PEPPER`, the server generates a pepper on its first start and keeps it in the data volume at `/var/lib/openoutbox`. The database keeps only a fingerprint of it.
- **Set by you.** Or set `OPENOUTBOX_TOKEN_PEPPER` (32 characters or more), preferably as a file with `OPENOUTBOX_TOKEN_PEPPER_FILE`.

Either way, the server refuses to start when its pepper does not match the fingerprint, for example after the volume was lost or when one replica has a different pepper. It never replaces a pepper that tokens were already made with. Back up the volume, or set the pepper explicitly, and give every replica the same one.

<!-- ASSUMES: pepper generation, the /var/lib/openoutbox volume and the fingerprint check (product decision b). Today OPENOUTBOX_TOKEN_PEPPER is required and nothing is generated. -->

## Database

- Run `openoutbox migrate` as its own step before each upgrade, over a direct connection. `OPENOUTBOX_AUTO_MIGRATE=true` is convenient on a single machine; with several replicas, migrate once from one place.
- Use a strong password, and don't publish PostgreSQL's port beyond the machine or private network.
- Behind PgBouncer in transaction pooling mode, set `OPENOUTBOX_DB_POOLER=1`.

<!-- ASSUMES: OPENOUTBOX_AUTO_MIGRATE (product decision a). -->

## Backups

Back up the database and the data volume together. A database without its pepper cannot check tokens, and a pepper without its database has nothing to check.

## TLS and the network

- The API (8080) and the admin panel (8081) speak plain HTTP. Put them behind a proxy that terminates TLS, such as Traefik, Caddy or nginx.
- On a fresh install, create the first admin over `127.0.0.1` or an SSH tunnel before you route the proxy to 8081. Until the first admin exists, anyone who reaches the panel can create it, for 15 minutes after each start (see [Admin UI](/configuration/#admin-ui)).
- Keep the panel on a private network or behind your single sign-on proxy when you can. Only the API has to be reachable by your applications.
- SMTP (587) does its own STARTTLS: give it a certificate through ACME or files, see [SMTP submission](/sending/smtp-submission/#turn-it-on).
- Outgoing calls to AWS honour `HTTPS_PROXY`.

<!-- ASSUMES: the admin panel on :8081 (product decision c). -->

## Sending for real

- Set `OPENOUTBOX_SENDER=ses` and prepare the account: [AWS setup](/aws-setup/).
- Set the event queue (`OPENOUTBOX_SES_CONFIG_SET`, `OPENOUTBOX_SQS_QUEUE_URL`). Without it, bounces are not suppressed and the [reputation gate](/concepts/reputation/) does not run.
- Set `OPENOUTBOX_MAX_RATE` a little below your SES sending rate.

## Data retention

Set `OPENOUTBOX_RETENTION=on`. The binary default, `dry-run`, only counts and deletes nothing. See [Retention](/concepts/retention/).

## More than one replica

Run two or more replicas against the same database for availability. They all serve the API and SMTP; one leader sends. See [Running replicas](/operations/replicas/).

## Watch it

Send logs to your log store, set `OTEL_EXPORTER_OTLP_ENDPOINT` for traces and metrics, and alert on the events listed in [Health checks](/operations/health/#what-to-watch) and [Retention jobs](/operations/retention-jobs/#the-log-line).
