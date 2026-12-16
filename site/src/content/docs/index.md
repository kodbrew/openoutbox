---
title: Introduction
description: What OpenOutbox is, what it does for your applications, and what it does not do.
---

OpenOutbox is a self-hosted mail sending service on top of Amazon SES. Your applications hand their mail to it through an
HTTP/gRPC API, an SDK, or SMTP. OpenOutbox then does the work each application would otherwise rebuild for itself:

- a durable queue with priorities,
- retries with backoff,
- SES rate and quota limits, held in one place,
- bounce and complaint handling,
- reputation checks per application.

It runs as one Go binary. PostgreSQL is its only store. You can run two or more replicas: they share the work, and one
leader sends.

## What it is

- A **queue in front of SES.** `Send` validates the message and queues it. Delivery is asynchronous.
- A **single owner of SES limits.** One rate limiter and one quota counter cover every application.
- A **feedback loop.** SES events come back through SNS and SQS and become message statuses and suppressions.
- A **multi-application service.** Each application has its own sender rules, limits, tokens and reputation.

## What it is not

- It is not a mail server. It does not receive mail or host mailboxes.
- It is not a marketing platform. There are no campaigns, templates, lists or tracking pixels.
- It does not send through anything but Amazon SES (or the `log` sender, which only logs, for development).
- It does not replace your own unsubscribe handling. You can pass the allow-listed `List-Unsubscribe` headers.

## Where to go next

- [Quick start](/openoutbox/quick-start/) runs it locally without SES.
- [Concepts](/openoutbox/concepts/applications/) explains applications, tokens, queueing and feedback.
- [Sending](/openoutbox/sending/api/) shows the API, the SDKs and SMTP.
- [Configuration](/openoutbox/configuration/) lists every environment variable.

## License

The server is licensed under the GNU Affero General Public License v3.0. The Go and TypeScript SDKs are licensed under
the Apache License 2.0, so applications that embed them are not bound by the AGPL.
