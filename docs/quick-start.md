---
description: Run the published OpenOutbox image with the log sender, create an application and a token in the admin panel, and queue a first message. About ten minutes, no AWS account.
---

# Quick start

This runs OpenOutbox on your machine with Docker, sets up an application in the admin panel, and queues a first message. It uses the `log` sender: mail is accepted, queued and logged, but never sent, so you need no AWS account. Plan for about ten minutes.

You need Docker and `curl`. Nothing is cloned or built: the server is the published image `ghcr.io/kodbrew/openoutbox:0.2.0`, signed with cosign (see [verifying an image](/operations/upgrading/#released-images)).

## 1. Start PostgreSQL

```sh
docker network create openoutbox
docker run -d --name openoutbox-db --network openoutbox \
  -p 127.0.0.1:5432:5432 \
  -e POSTGRES_USER=openoutbox -e POSTGRES_PASSWORD=openoutbox -e POSTGRES_DB=openoutbox \
  -v openoutbox-db:/var/lib/postgresql \
  postgres:18-alpine
```

The password is fixed and only fit for a trial, so the port is published on `127.0.0.1` only: nothing outside your machine can reach the database. OpenOutbox itself reaches it over the `openoutbox` network, so you can also leave out `-p` entirely.

## 2. Start OpenOutbox

```sh
docker run -d --name openoutbox --network openoutbox --restart unless-stopped \
  -p 127.0.0.1:8080:8080 -p 127.0.0.1:8081:8081 \
  -v openoutbox-data:/var/lib/openoutbox \
  -e OPENOUTBOX_DATABASE_URL='postgres://openoutbox:openoutbox@openoutbox-db:5432/openoutbox?sslmode=disable' \
  -e OPENOUTBOX_AUTO_MIGRATE=true \
  -e OPENOUTBOX_SENDER=log \
  ghcr.io/kodbrew/openoutbox:0.2.0
```

On the first start, OpenOutbox:

- applies the database schema, because of `OPENOUTBOX_AUTO_MIGRATE=true`;
- creates the token pepper, the server secret that token hashes are made with, and keeps it in the `openoutbox-data` volume at `/var/lib/openoutbox/token_pepper`. The database only gets a fingerprint of it, never the pepper itself. The log says `generated a new token pepper` with the file's path, never the value.

`--restart unless-stopped` starts it again if PostgreSQL was not ready yet. Port 8080 is the API, 8081 the admin panel. Check that it is up:

```sh
curl -i http://127.0.0.1:8080/healthz
```

The answer is `204 No Content`.

## 3. Create the first admin

Within 15 minutes of starting the container, open the panel at <http://127.0.0.1:8081/admin/>. A server without any
user shows **Create the first admin** instead of the sign-in. Enter your email, a name and a password of at least 12
characters, twice. The account is an admin and is signed in right away. No code is printed to the log and nothing
has to be copied. Until the admin exists, the screen opens only by IP address (such as `127.0.0.1`), `localhost` or
over `https`; by a host name over plain `http` it asks you to use one of those, so that another website cannot reach it
through your browser (DNS rebinding).

![The Create the first admin screen: email, name, password and repeat the password fields, with a note saying until when the screen is open.](/screenshots/first-run-light.webp){.oo-light-only}
![The Create the first admin screen in the dark theme.](/screenshots/first-run-dark.webp){.oo-dark-only}

::: warning Keep port 8081 private until the admin exists
Until the first admin exists, anyone who can reach port 8081 can create it and own the instance. Keep the port private
until you have finished this step: published on `127.0.0.1` only, as in the command above, or reached through a VPN,
an SSH tunnel or a firewall that admits only you. Open it to more people only afterwards. The server logs the
deadline at start, and logs the creation at `WARN` with the new account's id and the browser. The audit log
(**Settings → Audit log**) has the email and the client address too; the server log masks them as personal data.

```sh
docker logs openoutbox 2>&1 | grep admin.first_run
```
:::

The screen accepts the first admin only in the first 15 minutes after the server process started. After that it says
**Setup timed out. Restart the container to open it again.**

![The Setup timed out screen, telling you to restart the container to open it again.](/screenshots/first-run-timed-out.webp)

Restart it and open the panel again within 15 minutes:

```sh
docker restart openoutbox
```

From Portainer, restart the container (or the service). Once an admin exists the screen never comes back, also after a
restart: the panel shows the sign-in, and further users are invited from **Settings → Users**. On a phone the screen
fits the narrow width:

![The Create the first admin screen at phone width.](/screenshots/first-run-phone.webp){.oo-phone-shot}

::: warning
Over plain `http` the password crosses the network unencrypted. Open the panel by address only on a network you trust
(a VPN or an SSH tunnel), or put a reverse proxy with TLS in front of it.
:::

## 4. Set up an application

In the panel:

1. **Applications → New application.** Slug `shop`, name "Shop". Leave the priorities and limits as they are.
2. **Applications → shop → Sender rules → Add.** Allow `no-reply@example.com`.
3. **Domains → Add domain.** Add `example.com`, open it, and with **Set status** mark it **ready** by hand. The `log` sender sends nothing, so no DNS is needed yet; with SES you [set the domain up](/aws-setup/#_1-sender-domain) instead.
4. **API keys → New API key.** Application `shop`, mode **Test**, scopes `send` and `read`. Copy the secret, which starts with `oobs_test_`: it is shown once and not stored.

![The New application form on the Applications page, filled in with slug shop and name Shop. Highest and default priority are 2 · Transactional, the hourly limit 1000, the daily limit 10000 and the weight 1.](/screenshots/new-application.webp)

The **New application** form for `shop`, with the default priorities and limits. {.oo-caption}

![The Copy the secret now dialog right after a new API key is created: the secret starting with oobs_test_, a Copy secret button, and a note to store it in the application's secret store.](/screenshots/new-api-key-secret.webp)

The secret of a new API key, shown once. {.oo-caption}

A test token really sends only to the [SES mailbox simulator](/concepts/tokens/#live-and-test) and your own allowlist. Other recipients are recorded with status `test` and not sent.

## 5. Queue a first message

In the panel, open **Applications → shop** and choose **Send test email**. Send from `no-reply@example.com` to `success@simulator.amazonses.com`. The subject and text are filled in for you.

Open **Messages**: the message appears as `queued`, and a moment later as `sent`. Open it to see its events. The server log has the matching line:

```sh
docker logs openoutbox 2>&1 | grep message.dry_run
```

`message not sent (OPENOUTBOX_SENDER=log)`: the log sender took the message and did not send it.

![The Messages page: a search form, and a list of messages with their creation time, application, subject, sender, masked recipient domain and status, such as queued, sent, delivered and bounced.](/screenshots/messages-list.webp)

The **Messages** page, newest first. The first message is the one marked `sent` and `test`. {.oo-caption}

![The detail page of the first message: application shop, mode test, path API, priority 2 · Transactional, and the Events panel with queued and sent.](/screenshots/message-events.webp)

The message's detail page with its `queued` and `sent` events. {.oo-caption}

Your applications send the same way through the API. With the token's secret:

```sh
export OOBS_SECRET=oobs_test_...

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

The answer is the new message:

```json
{"messageId":"01a27e8f-...","status":"STATUS_QUEUED","priority":"PRIORITY_TRANSACTIONAL"}
```

Send the same request again and you get the same `messageId`, not a second message: the [idempotency key](/concepts/retries/#idempotency) makes retries safe.

## With the command line instead

Everything in steps 4 and 5 can also be done with the admin commands, inside the running container:

```sh
docker exec openoutbox /openoutbox admin app-create -app shop -name Shop
docker exec openoutbox /openoutbox admin rule-add -app shop -value 'no-reply@example.com'
docker exec openoutbox /openoutbox admin domain-set -domain example.com -status ready
docker exec -e OPENOUTBOX_ENV=development openoutbox /openoutbox admin token-create -app shop -mode test
```

`token-create` prints the secret in plain text only with `OPENOUTBOX_ENV=development`. In production it seals the secret to age recipients instead, see [Admin commands](/admin-commands/#creating-tokens).

The admin commands read the generated pepper from `/var/lib/openoutbox`, so run them in the server's container, as above, or with the same volume mounted. They never generate a pepper of their own.

## Clean up

```sh
docker rm -f openoutbox openoutbox-db
docker volume rm openoutbox-data openoutbox-db
docker network rm openoutbox
```

## Before you go to production

This setup is for trying OpenOutbox. For a real installation, read [Running in production](/operations/production/) and [Migrations and upgrading](/operations/upgrading/). In short:

- **Back up the pepper file.** Token hashes are made with it: losing `/var/lib/openoutbox/token_pepper` means every API token, SMTP secret and sealed secret stops working. The server refuses to start when the pepper does not match the fingerprint in the database, and it never makes a new one over an existing fingerprint. Or set `OPENOUTBOX_TOKEN_PEPPER` yourself; with several replicas or on Docker Swarm you must, and every replica uses the same one.
- **Back up** the database and the data volume together.
- **Use TLS.** The API and the panel speak plain HTTP. Put them behind a TLS-terminating proxy, and keep the panel off the public internet if you can.
- **Send for real** with `OPENOUTBOX_SENDER=ses` once your AWS account is ready: see [AWS setup](/aws-setup/).
