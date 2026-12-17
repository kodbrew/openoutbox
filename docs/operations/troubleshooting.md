---
description: Fixes for common problems with the token pepper (including a lost one), the admin UI, the first-run setup screen and a locked-out admin.
---

# Troubleshooting

## "The token pepper does not match"

The server, or an admin command, refused to start because its pepper is not the one this database was set up with.
The pepper file in `/var/lib/openoutbox` was replaced, or `OPENOUTBOX_TOKEN_PEPPER` points to another value. Restore
the original pepper file or secret. Nothing was written: the server never replaces the pepper or the fingerprint, since
a different pepper would break every token and sealed secret.

If no copy of the pepper exists anywhere, see [The pepper is lost and there is no backup](#the-pepper-is-lost-and-there-is-no-backup).

## "This database was set up with a token pepper, but this server has none"

The database has a pepper fingerprint, but this container has neither `OPENOUTBOX_TOKEN_PEPPER` nor the generated file:
the data volume was lost or not mounted, or this replica runs on another node than the one that generated the pepper.
Restore `token_pepper` into `/var/lib/openoutbox` from your backup, or set `OPENOUTBOX_TOKEN_PEPPER` (or `_FILE`) to
its value. A new pepper is never generated for such a database. Several replicas need an explicit pepper, see
[Several replicas or Docker Swarm](/operations/production/#several-replicas-or-docker-swarm).

If no copy of the pepper exists anywhere, see [The pepper is lost and there is no backup](#the-pepper-is-lost-and-there-is-no-backup).

## "This database already has tokens or other data keyed by a token pepper, but no pepper is set"

The server found no pepper and no pepper fingerprint, but the database already holds tokens, suppressions or ACME keys.
That happens when an install from before 0.2.0 is upgraded without its `OPENOUTBOX_TOKEN_PEPPER`. Generating a new
pepper here would break every token, so the server refuses. Set `OPENOUTBOX_TOKEN_PEPPER` (or `_FILE`) to the pepper
the database was set up with; the next start records its fingerprint. If that pepper is gone, see
[The pepper is lost and there is no backup](#the-pepper-is-lost-and-there-is-no-backup).

## The pepper is lost and there is no backup

The pepper cannot be recovered: neither the database nor the fingerprint contains it. If neither the pepper file nor
the secret survives anywhere, the only way forward is to start over with a new pepper. The database keeps everything
else: applications, rules, domains, admin users and the message history. Everything that was keyed or sealed with
the old pepper stops working:

- **Every API token and SMTP credential.** They can no longer sign in. Create new ones (`admin token-create` or
  **API keys** in the admin UI) and update your applications, then revoke the old ones.
- **The ACME account key and certificate keys** (with `OPENOUTBOX_SMTP_ACME=1`). The SQL below deletes them, so the
  server registers a new ACME account and issues a new certificate on its next start.
- **Suppressions and soft-bounce counts.** They are keyed by an address HMAC, so they no longer match any address:
  addresses that bounced or complained can be sent to again. Keep the Amazon SES account-level suppression list
  turned on so they are still caught there, and expect bounces to rebuild the list.
- **Searching old message history by address** finds nothing. The history itself is still there.

Admin sign-in is not affected. Passwords and sessions do not use the pepper.

To start over, stop every OpenOutbox replica, then run on the database:

```sql
BEGIN;
DELETE FROM pepper_check;
DELETE FROM acme_account;
DELETE FROM acme_certs;
COMMIT;
```

Then start one replica. With no `OPENOUTBOX_TOKEN_PEPPER`, it generates a new pepper. With one, it records the new
value's fingerprint. Back up the new pepper at once (see [Back up the pepper file](/operations/production/#back-up-the-pepper-file)).
Do this only when the old pepper is truly gone: if a backup turns up later, it no longer matches.

## "The database schema is not up to date"

The pepper check runs after the migrations. Run `openoutbox migrate` first, then start the server, or set
`OPENOUTBOX_AUTO_MIGRATE=true` so that `serve` applies them itself.

## "Setup timed out" on a new server

A server without any user shows **Create the first admin** for 15 minutes after the process starts. After that the
screen says **Setup timed out. Restart the container to open it again.**

Restart the container, then open `http://<server>:8081/admin/` within 15 minutes:

```sh
docker restart openoutbox
```

In Portainer, restart the container, or the service on Docker Swarm. With several replicas each one counts from its own
start, so restart the one your browser reaches (or all of them).

Until the first admin exists, anyone who can reach port 8081 can create it. Keep the port private until then (see
[Admin UI](/configuration/#admin-ui)). On Docker Swarm, where a port cannot be published on `127.0.0.1` only, see
[First admin on Docker Swarm](/operations/production/#first-admin-on-docker-swarm).

## "Open the panel by its address" on a new server

Until the first admin exists, the setup screen opens only by IP address (`http://<ip>:8081/admin/`), `localhost`, or
over `https`. By a host name over plain `http` it refuses, so that another website cannot reach it through your
browser. Open it by address or through your TLS proxy; after setup the panel works by name too.

## The panel shows the sign-in, not the setup screen

The setup screen appears only while there is no user at all, and only if there was none when the process started.
If a user exists, for example an invited one or one created by single sign-on, sign in as an admin instead, or follow
the next section. With `OPENOUTBOX_ADMIN_AUTH_LOCAL=false` there is no setup screen either: the first admin is a
member of `OPENOUTBOX_OIDC_ADMIN_GROUP` who signs in through the identity provider.

## Only SSO viewers exist

With `OPENOUTBOX_ADMIN_AUTH_LOCAL=false` and no `OPENOUTBOX_OIDC_ADMIN_GROUP`, only an admin can make another admin;
when no enabled admin exists, nobody can ever become one, and the server logs `admin.no_admin_possible` at `ERROR` at
start. Set `OPENOUTBOX_OIDC_ADMIN_GROUP` and sign in as a member of that group.

## Locked out of the admin UI

When another admin can still sign in, they issue you a new password link under **Settings → Users**.

When you are the only admin and lost your password, or your password link expired, make a new link with the one user
command the binary has:

```sh
docker exec openoutbox /openoutbox user password-link -email you@example.com
```

With Docker Compose:

```sh
docker compose run --rm openoutbox user password-link -email you@example.com
```

It prints a one-time link, valid 7 days, of the form `/admin/setup#<token>`. Open it on the panel's address, for
example `http://<server>:8081/admin/setup#<token>`, choose a new password, and you are signed in. With
`OPENOUTBOX_ADMIN_PUBLIC_URL` set, the full URL is printed too. A new link replaces the previous one, which stops
working.

The link is a password for 7 days: run the command interactively, not as a job whose output is logged. The command
needs the server's `OPENOUTBOX_DATABASE_URL` and its pepper: `OPENOUTBOX_TOKEN_PEPPER`, or the generated one in
`/var/lib/openoutbox`. Run it in the server's container or with the same environment and volume.

It is recorded in the admin audit log with actor `cli`. An account that signs in with single sign-on has no password:
the command refuses it, and that user signs in through the identity provider.

## "Too many attempts"

Sign-in, password links and the setup screen are rate limited per client address. Wait ten minutes and try again.
Behind a reverse proxy, set `OPENOUTBOX_ADMIN_TRUSTED_PROXIES` to the proxy's address, or every user shares the
proxy's limit (see [Admin UI](/configuration/#admin-ui)).
