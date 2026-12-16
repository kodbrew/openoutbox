---
title: Quick start
description: Run OpenOutbox locally with Docker Compose and the log sender (no SES needed), then queue a first message.
---

This page runs OpenOutbox without SES. With `OPENOUTBOX_SENDER=log` (the default) the service accepts and queues mail,
but only logs a line instead of sending it. That is enough to try the API.

You need Docker with Compose, `openssl` and `curl`.

## 1. Get the code and create the secret files

```sh
git clone https://github.com/kodbrew/openoutbox.git
cd openoutbox

mkdir -p config
openssl rand -base64 24 | tr -d '/+=' > config/postgres_password
printf 'postgres://openoutbox:%s@postgres:5432/openoutbox?sslmode=disable\n' "$(cat config/postgres_password)" > config/database_url
openssl rand -base64 48 > config/token_pepper
chmod 644 config/*
chmod 700 config
```

The files stay on your machine (`config/` is git-ignored). Compose mounts them in the containers under
`/run/openoutbox`. The container runs as user 65532, so the files must be readable (`chmod 644`). The containers read
each file through its bind mount, so the directory mode does not affect them; `chmod 700 config` keeps other users on
the host out.

Keep `config/token_pepper`. It is the key for token hashes, and it must be 32 or more bytes. If you change or lose it,
every token stops working.

## 2. Start

```sh
docker compose up -d
```

The first run builds the image `openoutbox:dev`. Compose starts three services:

- `postgres`: the database.
- `migrate`: applies the schema, then exits. It runs on every `up` and does nothing when the schema is current.
- `openoutbox`: the service. It starts after `migrate` has finished, and listens on `127.0.0.1:8080` (the API) and
  `127.0.0.1:8081` (the admin UI).

Check that it is up:

```sh
curl -i http://127.0.0.1:8080/healthz
```

The answer is `204 No Content`.

## 3. Create an application and a token

Admin commands run in a one-off container of the `openoutbox` service:

```sh
docker compose run --rm openoutbox admin app-create -app shop -name Shop -max-priority 1 -default-priority 2
docker compose run --rm openoutbox admin rule-add -app shop -value 'no-reply@example.com'
docker compose run --rm openoutbox admin domain-set -domain example.com -status ready
docker compose run --rm -e OPENOUTBOX_ENV=development openoutbox admin token-create -app shop -mode test
```

What each step does:

1. `app-create` makes the application `shop`.
2. `rule-add` lets `shop` send from `no-reply@example.com`. A rule is `local@domain` or `*@domain`.
3. `domain-set` marks the sender domain as ready by hand. With SES you would [set the domain up](/openoutbox/aws-setup/).
4. `token-create` makes a test token. The first line it prints is the secret, which starts with `oobs_`. It is shown
   once and not stored, so copy it. The secret is printed in plain text only with `OPENOUTBOX_ENV=development`, which is why the
   command sets it. In production the secret is sealed to age recipients instead (see
   [Admin commands](/openoutbox/admin-commands/)).

Put the secret in a shell variable:

```sh
export OOBS_SECRET=oobs_test_...
```

## 4. Queue a message

```sh
curl -sS http://127.0.0.1:8080/openoutbox.v1.MailService/Send \
  -H 'Content-Type: application/json' \
  -H 'Connect-Protocol-Version: 1' \
  -H "Authorization: Bearer $OOBS_SECRET" \
  -d '{
    "idempotencyKey": "first-message-1",
    "from": {"email": "no-reply@example.com", "name": "Shop"},
    "to": [{"email": "success@simulator.amazonses.com"}],
    "subject": "Hello",
    "text": "It works."
  }'
```

The answer looks like this:

```json
{"messageId":"01a27e8f-...","status":"STATUS_QUEUED","priority":"PRIORITY_TRANSACTIONAL"}
```

See what the service did with it:

```sh
docker compose logs openoutbox
```

You will see `message queued` and then `message not sent (OPENOUTBOX_SENDER=log)`: the log sender accepted the message
and did not send it.

## 5. Open the admin UI

The admin UI listens on `:8081`. Create the first admin and open the link it prints on that port:

```sh
docker compose run --rm openoutbox user create -email you@example.com -admin -password-link
# one-time link (valid 7 days): /admin/setup#...
```

Open `http://127.0.0.1:8081/admin/setup#...`, choose a password, and sign in. On a server, open it by the server's
address (publish the port on all interfaces in `compose.yaml`) or put it behind your reverse proxy.

:::caution
Over plain `http` the password crosses the network unencrypted. Use it only on a network you trust (a VPN or an SSH
tunnel), or put a reverse proxy with TLS in front of the panel.
:::

## 6. Stop

```sh
docker compose down        # stop and remove the containers, keep the data
docker compose down -v     # also delete the database volume
```

## Next

- Send through [real SES](/openoutbox/aws-setup/): set `OPENOUTBOX_SENDER=ses` and see the commented SES settings in
  `compose.yaml`.
- Pick an SDK: [Go](/openoutbox/sending/go-sdk/) or [TypeScript](/openoutbox/sending/typescript-sdk/).
- All settings are in [Configuration](/openoutbox/configuration/).
