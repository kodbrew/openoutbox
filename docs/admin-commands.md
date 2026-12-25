---
description: The openoutbox command line, including the admin commands.
---

# Admin commands

```
openoutbox serve | migrate | healthcheck | user password-link [flags] | admin <command> [flags]
```

| Command | What it does |
|---|---|
| `serve` | Runs the service: API, SMTP (if enabled), the sender, feedback and retention. |
| `migrate` | Applies pending database migrations. |
| `healthcheck` | Calls `/healthz` on `OPENOUTBOX_LISTEN` and exits non-zero on failure. Meant for container health checks. |
| `user password-link` | Recovery only, for an admin who is locked out. See [Admin UI users](#admin-ui-users). |
| `admin ...` | Operator commands, below. They need `OPENOUTBOX_DATABASE_URL` and the server's pepper: `OPENOUTBOX_TOKEN_PEPPER`, or the generated one in `OPENOUTBOX_DATA_DIR` (run them in the server's container). They never generate a pepper. |

## Admin commands

| Command | Flags | What it does |
|---|---|---|
| `admin noop` | | Checks that the database is reachable. Changes nothing. Good as a deploy-time check. |
| `admin app-create` | `-app` `-name` `-max-priority` (default 2) `-default-priority` `-weight` (1) `-hourly-limit` (1000) `-daily-limit` (10000) `-acts-for` | Creates an application. |
| `admin app-from-name` | `-app` `-name` | Sets the display name used when a request, or an SMTP message, names no sender name. `-name ""` removes it. Audited. |
| `admin rule-add` | `-app` `-value` | Allows the application to send from `local@domain` or `*@domain`. |
| `admin reserve` | `-app` `-value` | Reserves an address for one application. |
| `admin domain-set` | `-domain` `-status` | Sets a sender domain's status by hand: `pending`, `verifying`, `ready`, `broken` or `external`. |
| `admin domain-dns` | `-domain` | Prints the DNS records the domain needs, with what public DNS has for each (`ok`, `missing`, `differs`). See [AWS setup](/aws-setup/). |
| `admin token-create` | `-app` `-mode` (`test`) `-scopes` (`send,read`) `-label` | Creates a token. See below. |
| `admin token-revoke` | `-id` | Revokes a token by its id. |
| `admin zone-allow` | `-app` `-zone` | Lets a platform application register senders in a zone. |
| `admin unsuppress` | `-address` `-domain` | Removes an address's suppression for a sender domain, any reason. |
| `admin reputation-reset` | `-app` | Lifts a reputation stop. |
| `admin pause` | `-by` `-reason` | Stops all sending, queue and relay, on every replica. |
| `admin resume` | `-by` `-reason` | Resumes sending with a warm-up. |
| `admin limit-set` | `-limit` (`rate` or `daily`) `-value` (a number, or `auto`) `-by` | Sets a [sending limit](/concepts/ses-limits/#set-a-limit-by-hand) by hand, or goes back to the automatic one. Says so when the value is above the SES limit. Audited. |

## Admin UI users

The admin UI (see [Configuration](/configuration/#admin-ui)) has two roles: `admin` changes things,
`viewer` only reads (and never sees message content). No command creates users. The first admin is created on the
panel's first-run screen (see the [quick start](/quick-start/#_3-create-the-first-admin)), and further users are
invited in the admin UI under **Settings → Users**.

The one user command, `user password-link`, is a recovery tool for a sole admin who is locked out. It is described in
[Troubleshooting](/operations/troubleshooting/#locked-out-of-the-admin-ui).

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
