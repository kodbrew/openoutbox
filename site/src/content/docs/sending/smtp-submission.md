---
title: SMTP submission
description: Send through OpenOutbox from software that cannot use an SDK.
---

SMTP submission lets software that only speaks SMTP send through OpenOutbox. The message goes through the same rules as
the API: sender rules, limits, test mode and idempotency.

## Turn it on

Set `OPENOUTBOX_SMTP_LISTEN` (for example `:587`) and `OPENOUTBOX_SMTP_DOMAIN` (the name in the greeting and in the
certificate). The service refuses to start with `SMTP_LISTEN` set and no `SMTP_DOMAIN`.

The TLS certificate comes from one of two places:

- **ACME.** Set `OPENOUTBOX_SMTP_ACME=1`. The certificate comes from Let's Encrypt with a DNS-01 challenge on Cloudflare
  (`OPENOUTBOX_CLOUDFLARE_TOKEN` is required). The leader renews it 30 days before expiry and every replica serves it
  from PostgreSQL. `OPENOUTBOX_SMTP_ALT_NAMES` adds more host names to the certificate.
- **Files.** Set `OPENOUTBOX_SMTP_CERT_PATH` and `OPENOUTBOX_SMTP_KEY_PATH`. The files are reloaded when they change.

## Connect

- **STARTTLS is required** (TLS 1.2 or newer). `AUTH` is not offered on a plain connection.
- **AUTH PLAIN.** The user name is the token **id** (`oobk_...`), the password is the token **secret** (`oobs_...`).
- After three failed `AUTH` attempts the connection is closed.

## Rules

- The envelope sender (`MAIL FROM`) and the `From` header must be the same address. A `From` header without a display
  name gets the application's default display name, when it has one.
- A `Reply-To` header must pass the application's
  [Reply-To policy](/openoutbox/concepts/applications/#reply-to-policy).
- Recipients come from the envelope (`RCPT TO`), up to 50. Every one must also be in `To` or `Cc`. **Bcc is refused**
  (`550`), because the rebuilt message lists all recipients and a Bcc recipient would be disclosed.
- The message may be up to 10 MiB.
- The `Message-ID` header is used for idempotency, so a retry of the same message is queued once.
- A token without the `send` scope is refused. A test token sends only to allowlisted recipients.
- The message has the application's default priority (SMTP cannot choose one). When the sender rule for the `From`
  address does not allow it, the message is refused with `550 5.7.1`; see
  [Priorities per sender rule](/openoutbox/concepts/priorities/#priorities-per-sender-rule).

## Answers

| Reply | When |
|---|---|
| `250` | The message was queued. Delivery is asynchronous. |
| `451` | Try later: hourly or daily limit, sender domain not ready, or a store error. |
| `550` | The sender is not allowed for this token, the `From` header does not match the envelope sender, Bcc was used, the Reply-To is not allowed (`550 5.7.1 Reply-To address not allowed for this application`), or the sender rule does not allow the application's priority (`550 5.7.1`). |
| `554` | The message was refused (for example the `Message-ID` was reused with different content). |

A different path exists for a mail server's outgoing human mail: see [SMTP relay](/openoutbox/sending/smtp-relay/).
