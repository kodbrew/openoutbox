---
description: Fixes for common problems with the admin UI, the first-run setup screen and a locked-out admin.
---

# Troubleshooting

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
needs the server's `OPENOUTBOX_DATABASE_URL` and `OPENOUTBOX_TOKEN_PEPPER`, so run it in the server's container or
with the same environment.

<!-- ASSUMES: like the admin commands, user password-link reads the generated pepper from /var/lib/openoutbox when OPENOUTBOX_TOKEN_PEPPER is not set. Today it requires OPENOUTBOX_TOKEN_PEPPER. -->

It is recorded in the admin audit log with actor `cli`. An account that signs in with single sign-on has no password:
the command refuses it, and that user signs in through the identity provider.

## "Too many attempts"

Sign-in, password links and the setup screen are rate limited per client address. Wait ten minutes and try again.
Behind a reverse proxy, set `OPENOUTBOX_ADMIN_TRUSTED_PROXIES` to the proxy's address, or every user shares the
proxy's limit (see [Admin UI](/configuration/#admin-ui)).
