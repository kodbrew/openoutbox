---
description: What OpenOutbox is, how mail moves through it from your application to Amazon SES and back, and what it does not do.
---

# How it works

OpenOutbox is a self-hosted mail sending service on top of Amazon SES. Your applications hand their mail to it, and it does the work each of them would otherwise rebuild: a durable queue with priorities, retries with backoff, the SES rate and quota limits held in one place, bounce and complaint handling, and a reputation check per application.

It runs as one Go binary, and PostgreSQL is its only store.

## The path of a message

<SystemContext />

1. **Your application sends.** It calls the API (gRPC, gRPC-Web or Connect JSON over HTTP), uses the Go, TypeScript or Kotlin SDK, or speaks SMTP. Every route checks the same rules: the token, the sender address, the application's limits and the suppression list.
2. **The message is queued.** `Send` stores the message in PostgreSQL and answers at once. Delivery is asynchronous.
3. **The leader sends.** One replica holds the leader lease. It picks the next message by [priority and fair turn](/concepts/priorities/), waits for the [rate limiter](/concepts/ses-limits/), and calls SES.
4. **SES reports back.** Bounces, complaints and deliveries come back through SNS and SQS. The leader reads them, updates the message's status, and adds bad addresses to the [suppression list](/concepts/feedback/).

The **SMTP relay** is the one exception. It is for a mail server's own outgoing mail: the message goes to SES byte for byte during the SMTP session, and SES's answer becomes the SMTP reply. Nothing is queued. See [SMTP relay](/sending/smtp-relay/).

## The parts

- **Application.** One piece of software that sends mail. It has its own sender rules, hourly and daily limits, priority ceiling, weight in the queue, and reputation. See [Applications](/concepts/applications/).
- **Token.** How an application signs in: a live or a test token, with scopes. The database stores only an HMAC of the secret. See [Tokens](/concepts/tokens/).
- **Priority.** Critical, transactional or bulk. A password reset never waits behind a newsletter. See [Priorities](/concepts/priorities/).
- **Sender domain.** OpenOutbox sends only from domains that are `ready`. It can set them up on Cloudflare by itself. See [AWS setup](/aws-setup/#_1-sender-domain).
- **Replicas.** Run two or more. All of them serve the API and SMTP; only the leader sends, reads feedback and runs retention. See [Running replicas](/operations/replicas/).

## What it is not

- It is not a mail server. It does not receive mail or host mailboxes.
- It is not a marketing platform. There are no campaigns, templates, lists or tracking pixels.
- It sends through Amazon SES only, or through the `log` sender, which only logs, for trials and development.
- It does not replace your own unsubscribe handling. You can pass the allowed `List-Unsubscribe` headers.

## Where to go next

- [Quick start](/quick-start/) runs it on your machine in about ten minutes, without SES.
- [AWS setup](/aws-setup/) prepares an account to send for real.
- [Sending](/sending/api/) shows the API, the SDKs and SMTP.
- [Configuration](/configuration/) lists every environment variable.

## License

The server is licensed under the GNU Affero General Public License v3.0. The Go, TypeScript and Kotlin SDKs are licensed under the Apache License 2.0, so applications that embed them are not bound by the AGPL.
