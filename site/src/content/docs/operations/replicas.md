---
title: Running replicas
description: Run more than one replica; one leader sends.
---

You can run two or more replicas of `openoutbox serve` against the same PostgreSQL database.

## What every replica does

- Serves the HTTP/gRPC API and SMTP (submission and relay).
- Accepts and queues mail.

## What only the leader does

- Sends queued mail to SES.
- Reads the SES account quota (every 15 minutes).
- Reads the feedback queue and applies events and reputation.
- Runs the retention job (hourly), sender domain checks and ACME renewal.

## Leader election

Leadership is a lease row in PostgreSQL named `sender`. A replica takes it when it is free or expired. The lease lasts
15 seconds and is renewed every 5 seconds. On a clean shutdown the leader releases the lease, so another replica takes
over at once. If a leader dies, another takes over within about 15 seconds.

A message that was being sent when a leader died has an unknown outcome. It is marked `failed` after 5 minutes and is
not sent again. See [Retries](/openoutbox/concepts/retries/).

## Shared state

The pause, warm-up and quota state is stored in PostgreSQL, so the SMTP relay on any replica obeys the same state as the
leader. If the state cannot be read, nothing is sent: the relay answers `451` and the queue does not pick.

## Database connections

Use a direct connection for `migrate`. The service itself works through PgBouncer in transaction pooling mode (set
`OPENOUTBOX_DB_POOLER=1`); it keeps no session state.
