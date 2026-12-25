---
description: Relay a mail server's outgoing mail to SES byte for byte.
---

# SMTP relay

The relay is for a mail server (an MTA such as Stalwart) that sends human mail through OpenOutbox. It is a different path
from [SMTP submission](/sending/smtp-submission/).

## How it differs

- The message is **not parsed or rebuilt**. It goes to SES byte for byte, so Bcc, threading and signatures survive.
- It is sent **during the SMTP transaction** (the `DATA` command), outside the queue. Nothing is queued or stored as
  content.
- SES's outcome is the SMTP reply.

## Use it

Create a token with the `relay` scope for the mail server's application, and give the application one sender rule per
mail domain. Connect to the SMTP endpoint like a submission client: STARTTLS, then `AUTH PLAIN` with the token id and
secret. See [SMTP submission](/sending/smtp-submission/) for how to turn the endpoint on.

## Rules

- The envelope sender and the `From` header must both be addresses the application's sender rules allow. The recipient
  sees the `From` header as the client wrote it, name included; its domain must be verified in SES. For a null
  reverse-path (a bounce or an auto-reply), the `From` header is used.
- There must be exactly one `From` header and at most one `Sender` header.
- Every address in the `Reply-To`, `Mail-Reply-To` and `Mail-Followup-To` headers must pass the application's
  [Reply-To policy](/concepts/applications/#reply-to-policy), or the message gets
  `550 5.7.1` (`reply_to_not_allowed`). A mail server that carries people's own mail, with replies to any address or
  mailing-list follow-ups, needs the mode `any`. Under `any` these headers are not read at all; under a stricter mode
  an address the policy cannot read (an IDN domain, a quoted local part) gets `550 5.7.1`, and a header that is not an
  address list `554 5.6.0`.
- Up to 10 recipients per transaction; further ones get `452` and the client sends them in a later transaction. The
  announced size limit is 35 MB.
- A recipient with a **permanent** suppression (hard bounce, complaint) for the sender's domain is refused at
  `RCPT TO` with `550 5.1.1`.
- The application's hourly and daily limits apply, and so does the relay's own share of the SES account rate and
  quota.

## Answers

| Reply | Meaning |
|---|---|
| `250` | SES took the message (or an earlier attempt did). |
| `451` | SES did not confirm the message. Try later. SES throttling, an exhausted relay share, a message to more recipients than the relay's daily share, a pause, an unready domain or a store error all end here. |
| `554` | SES refused this message. The client should return it to the sender. |
| `550` | A rule refused it: sender not allowed, a sender rule that does not allow the relay priority, `Relay is not enabled`, or a suppressed recipient. |

## Idempotency

The key is derived from the token, the `Message-ID` and the recipients, so an SMTP retry after a lost reply is not
sent again. Like every idempotency key it is remembered for 24 hours. A message without a `Message-ID` cannot be
recognised and gets a random key.

There are two gaps. When SES's answer does not arrive (it takes longer than 3 minutes, or the connection breaks), the
client gets `451` and its next try is sent, although SES may have taken the first one: that message can go out twice.

And if the database is away when SES refuses a message for now, and the server stops or the database stays away for
more than 5 minutes, OpenOutbox cannot record that the message was not sent. Its outcome then counts as unknown, and the client's next try is answered `250` without sending it again.

## Bounces after SES accepted the mail

If a remote server bounces a relayed message after SES accepted it, the sender needs to learn about it. Either use SES
email feedback forwarding on the domain, or list the domain in `OPENOUTBOX_DSN_DOMAINS` so OpenOutbox sends an RFC 3464
bounce report itself. Use it only for domains without feedback forwarding. Reports keep to the sending limits: one waits
up to 6 hours for room or for the end of a pause. After that, or when the server stops meanwhile, it is not sent and the
log has `relay.dsn_failed`.

## Settings

`OPENOUTBOX_RELAY_DAILY` (default 5000 recipients per rolling 24 hours), `OPENOUTBOX_RELAY_RATE` (default 2 recipients
per second), `OPENOUTBOX_DSN_DOMAINS`. See [Configuration](/configuration/). The relay gets at most half of each
[sending limit](/concepts/ses-limits/#the-relay-s-share). Past its share it answers `451` at once. Within it, a
message waits for its turn between the queue's messages, at most 5 seconds. A message to more recipients than the relay's
whole daily share gets `451` until the limit is raised.
