---
title: Admin commands
description: The openoutbox command line, including the admin commands.
---

```
openoutbox serve | migrate | healthcheck | user <command> [flags] | admin <command> [flags]
```

| Command | What it does |
|---|---|
| `serve` | Runs the service: API, SMTP (if enabled), the sender, feedback and retention. |
| `migrate` | Applies pending database migrations. |
| `healthcheck` | Calls `/healthz` on `OPENOUTBOX_LISTEN` and exits non-zero on failure. Meant for container health checks. |
| `user ...` | Admin UI users, below. |
| `admin ...` | Operator commands, below. They need `OPENOUTBOX_DATABASE_URL` and `OPENOUTBOX_TOKEN_PEPPER`. |

## Admin commands

| Command | Flags | What it does |
|---|---|---|
| `admin noop` | | Checks that the database is reachable. Changes nothing. Good as a deploy-time check. |
| `admin app-create` | `-app` `-name` `-max-priority` (default 2) `-default-priority` `-weight` (1) `-hourly-limit` (1000) `-daily-limit` (10000) `-acts-for` | Creates an application. |
| `admin rule-add` | `-app` `-value` | Allows the application to send from `local@domain` or `*@domain`. |
| `admin reserve` | `-app` `-value` | Reserves an address for one application. |
| `admin domain-set` | `-domain` `-status` | Sets a sender domain's status by hand: `pending`, `verifying`, `ready`, `broken` or `external`. |
| `admin domain-dns` | `-domain` | Prints the DNS records the domain needs, with what public DNS has for each (`ok`, `missing`, `differs`). See [AWS setup](/openoutbox/aws-setup/). |
| `admin token-create` | `-app` `-mode` (`test`) `-scopes` (`send,read`) `-label` | Creates a token. See below. |
| `admin token-revoke` | `-id` | Revokes a token by its id. |
| `admin zone-allow` | `-app` `-zone` | Lets a platform application register senders in a zone. |
| `admin unsuppress` | `-address` `-domain` | Removes an address's suppression for a sender domain, any reason. |
| `admin reputation-reset` | `-app` | Lifts a reputation stop. |
| `admin pause` | `-by` `-reason` | Stops all sending, queue and relay, on every replica. |
| `admin resume` | `-by` `-reason` | Resumes sending with a warm-up. |

## Admin UI users

The admin UI (see [Configuration](/openoutbox/configuration/#admin-ui)) has two roles: `admin` changes things,
`viewer` only reads (and never sees message content). Create the first admin on the command line; further users are
invited in the admin UI.

| Command | Flags | What it does |
|---|---|---|
| `user create` | `-email` `-name` `-admin` `-password-link` | Creates a user (a viewer without `-admin`). Asks for the password, or with `-password-link` prints a one-time link (valid 7 days) to set it. |
| `user password-link` | `-email` | Prints a new one-time link (valid 7 days) to set or reset a user's password. The previous link stops working. |

```sh
docker compose run --rm openoutbox user create -email you@example.com -admin -password-link
```

The link is the path `/admin/setup#<token>`: open it on the panel's address, for example
`http://<server>:8081/admin/setup#<token>`. With `OPENOUTBOX_ADMIN_PUBLIC_URL` set, the full URL is printed too. The
link goes to standard output: run the command interactively,
not as a job whose output is logged. With single sign-on, a user created here signs in through the identity provider
(matched by verified email) and needs no password. Both commands are recorded in the admin audit log (actor `cli`).

## Creating tokens

`token-create` never prints a secret to a log by accident:

- With `OPENOUTBOX_ENV=development`, the secret is printed to standard output, and a note goes to standard error.
- Otherwise it needs `OPENOUTBOX_VAULT_AGE_RECIPIENTS`. The secret is sealed to those [age](https://age-encryption.org)
  recipients and printed as one encrypted line. Without recipients the command is refused.

The sealed line has the form:

```
KBMAIL-SECRET-AGE <name> <base64 of the age file>
```

`<name>` is `<app>.kbmail_<mode>_token`. The prefix and the name are kept from earlier releases, because existing
deploy scripts look for them. To read the secret, decode the third field and decrypt it with an identity that matches
one of the recipients:

```sh
age-keygen -o key.txt                       # once; put the printed public key in OPENOUTBOX_VAULT_AGE_RECIPIENTS
docker compose run --rm -T -e OPENOUTBOX_VAULT_AGE_RECIPIENTS="age1..." openoutbox \
  admin token-create -app shop -mode live > sealed.txt
awk '{print $3}' sealed.txt | base64 -d | age -d -i key.txt
```

`OPENOUTBOX_VAULT_AGE_RECIPIENTS` takes one public key per line (X25519 `age1...` or post-quantum `age1pq...`, not
mixed). Keep `key.txt` off the server.

The secret is not stored. Only its HMAC is.
