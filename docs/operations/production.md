---
description: What changes between the quick start and a real installation, from the pepper and backups to TLS, SES and retention.
---

# Running in production

The [quick start](/quick-start/) is a trial. A real installation keeps the same two parts, the OpenOutbox image and PostgreSQL, and adds the things on this page.

## Pin and verify the image

Use a version tag, never a moving one: there is no `latest`. Check the cosign signature before you run a new version, see [Released images](/operations/upgrading/#released-images).

## The token pepper

The pepper is the server secret that token secrets and stored addresses are hashed with. It also derives the keys that encrypt the SMTP certificate data at rest. Lose it, or change it, and every token stops working.

- **Generated.** Without `OPENOUTBOX_TOKEN_PEPPER`, `serve` generates a pepper on its first start against a fresh database and keeps it in the data volume at `/var/lib/openoutbox` (`OPENOUTBOX_DATA_DIR`), in the file `token_pepper`. The database keeps only a fingerprint of it. This suits a single machine.
- **Set by you.** Or set `OPENOUTBOX_TOKEN_PEPPER` (32 characters or more), preferably as a file with `OPENOUTBOX_TOKEN_PEPPER_FILE`. An existing installation that already sets it keeps working unchanged: its next start records the fingerprint.

Either way, the server refuses to start when its pepper does not match the fingerprint, for example after the pepper file was replaced or when one replica has a different pepper. When the database has a fingerprint and the server has no pepper at all (the volume was lost, or the replica runs on another node), it refuses too, and never generates a new one. Restore the original pepper file or secret to start it again. The admin commands and `user password-link` read the pepper the same way and check it too; they never generate one.

### Several replicas or Docker Swarm

The generated file lives in one container's volume, and other replicas, or the same service rescheduled on another node, do not see it. Give a multi-replica or Swarm deployment an explicit pepper as a Docker secret, the same for every replica:

```sh
openssl rand -base64 48 | docker secret create openoutbox_token_pepper -
```

Mount it in the service and set `OPENOUTBOX_TOKEN_PEPPER_FILE` to its path, for example `/run/secrets/openoutbox_token_pepper`. If several replicas start against a fresh database without a pepper, one of them generates it and the others refuse to start, because they cannot read its file.

To move a single-machine installation with a generated pepper to an explicit one, copy the value from `/var/lib/openoutbox/token_pepper` into the secret. The fingerprint stays the same, so nothing else changes.

### Back up the pepper file

Losing the pepper means every API token, SMTP secret and sealed secret stops working, and none of them can be recovered. Back up `/var/lib/openoutbox/token_pepper` (or your pepper secret) somewhere safe, apart from the server. Restoring a database backup needs the pepper it was made with.

## Database

- Run `openoutbox migrate` as its own step before each upgrade, over a direct connection. `OPENOUTBOX_AUTO_MIGRATE=true` is convenient on a single machine; with several replicas, migrate once from one place. (Replicas that auto-migrate together take a lock and apply each migration once, but a separate step lets you watch it and roll back before any replica runs the new version.)
- Use a strong password, and don't publish PostgreSQL's port beyond the machine or private network.
- Behind PgBouncer in transaction pooling mode, set `OPENOUTBOX_DB_POOLER=1` and a limit for idle transactions (see
  [Replicas](/operations/replicas/)).

## Backups

Every backup has two parts. Take them together and keep them together:

- the database dump;
- the pepper: the file `/var/lib/openoutbox/token_pepper` from the data volume, or the value of your
  `OPENOUTBOX_TOKEN_PEPPER` secret.

A restore needs both: a database without its pepper refuses to start, and a pepper without its database has nothing
to check. See [Back up the pepper file](#back-up-the-pepper-file), and
[The pepper is lost and there is no backup](/operations/troubleshooting/#the-pepper-is-lost-and-there-is-no-backup) for the last resort.

## TLS and the network

- The API (8080) and the admin panel (8081) speak plain HTTP. Put them behind a proxy that terminates TLS, such as Traefik, Caddy or nginx.
- On a fresh install, create the first admin over `127.0.0.1` or an SSH tunnel before you route the proxy to 8081. Until the first admin exists, anyone who reaches the panel can create it, for 15 minutes after each start (see [Admin UI](/configuration/#admin-ui)). On Docker Swarm, or wherever the panel is reachable only through the proxy, see [First admin on Docker Swarm](#first-admin-on-docker-swarm).
- Keep the panel on a private network or behind your single sign-on proxy when you can. Only the API has to be reachable by your applications.
- SMTP (587) does its own STARTTLS: give it a certificate through ACME or files, see [SMTP submission](/sending/smtp-submission/#turn-it-on).
- Outgoing calls to AWS honour `HTTPS_PROXY`.

### Running without direct DNS

The domain checks and the panel's record list look up each sender domain's records in public DNS. On a network whose
only way out is an HTTPS proxy, those lookups fail and the domain page says "The DNS lookup failed; try again". Set
`OPENOUTBOX_DNS_DOH_URL` (for example `https://cloudflare-dns.com/dns-query`) to send them as DNS-over-HTTPS through
`HTTPS_PROXY`, and allow that host on the proxy. The start line `dns.doh_start` names the host in use; with
`LOG_LEVEL=debug` each query writes a `dns.doh_query` line (type, answer code, count and duration, never the answers).
See [Sender domains](/configuration/#sender-domains).

### First admin on Docker Swarm

Swarm's routing mesh publishes a port on every node and every address: `127.0.0.1:8081:8081` is not possible there, and the image has no shell to open a tunnel from inside. Never route the proxy to 8081 while password sign-in is on and no admin exists. Pick one of these:

- **With single sign-on (recommended).** Set `OPENOUTBOX_ADMIN_AUTH_LOCAL=false` together with your `OPENOUTBOX_OIDC_*` settings, `OPENOUTBOX_ADMIN_PUBLIC_URL` and `OPENOUTBOX_OIDC_ADMIN_GROUP` (see [Admin UI](/configuration/#admin-ui)). There is no setup screen; the first member of that group who signs in through the identity provider is the first admin. The proxy route to 8081 can be on from the start. Turn password sign-in back on later if you need it: once an admin exists, the setup screen never comes back.
- **With password sign-in.** Keep the proxy route to 8081 off until the first admin exists. Run one replica and publish the admin port in host mode on the node that runs it (`ports: [{target: 8081, published: 8081, mode: host}]`), and block 8081 from outside with a firewall in front of the node, such as your cloud provider's (Docker's published ports bypass `ufw`). From your machine open a tunnel, `ssh -L 8081:127.0.0.1:8081 <node>`, and create the admin at <http://127.0.0.1:8081/admin/> within 15 minutes of the start. Then remove the host-mode port, turn the proxy route on and scale back up.

## Sending for real

- Set `OPENOUTBOX_SENDER=ses` and prepare the account: [AWS setup](/aws-setup/).
- Set the event queue (`OPENOUTBOX_SES_CONFIG_SET`, `OPENOUTBOX_SQS_QUEUE_URL`). Without it, bounces are not suppressed and the [reputation gate](/concepts/reputation/) does not run.
- Allow `ses:GetAccount` (it is in the [documented policy](/aws-setup/)). The sending rate and the 24-hour quota come from SES. Without the permission, sending stays at 1 per second unless a manual rate or `OPENOUTBOX_MAX_RATE` is set.
- Does something else send through the same SES account? Set a manual rate below the account's under **Sending and limits** (or `OPENOUTBOX_MAX_RATE`) and leave room for it. Do the same if sending pauses for 60 seconds again and again: 12 on an account with 14 is a good start. See [Sending pauses again and again](/concepts/ses-limits/#sending-pauses-again-and-again).

## Data retention

Set `OPENOUTBOX_RETENTION=on`. The binary default, `dry-run`, only counts and deletes nothing. See [Retention](/concepts/retention/).

## More than one replica

Run two or more replicas against the same database for availability. They all serve the API and SMTP; one leader sends. See [Running replicas](/operations/replicas/).

## Watch it

Send logs to your log store, set `OTEL_EXPORTER_OTLP_ENDPOINT` for traces and metrics, alert at 80% of the daily limit ([example rule](/operations/observability/#alert-on-the-daily-limit)), and alert on the events listed in [Health checks](/operations/health/#what-to-watch) and [Retention jobs](/operations/retention-jobs/#the-log-line).
