---
description: Run more than one replica; one leader sends.
---

# Running replicas

You can run two or more replicas of `openoutbox serve` against the same PostgreSQL database.

## What every replica does

- Serves the HTTP/gRPC API and SMTP (submission and relay).
- Accepts and queues mail.

## What only the leader does

- Sends queued mail to SES.
- Reads the SES account's sending rate and 24-hour quota (every 15 minutes) and stores them for every replica.
- Reads the feedback queue and applies events and reputation.
- Runs the retention job (hourly), sender domain checks and ACME renewal.

## Leader election

Leadership is a lease row in PostgreSQL named `sender`. A replica takes it when it is free or expired. The lease lasts
15 seconds and is renewed every 5 seconds. On a clean shutdown the leader releases the lease, so another replica takes
over at once. If a leader dies, another takes over within about 15 seconds.

A message that was being sent when a leader died has an unknown outcome. It is marked `failed` after 5 minutes and is
not sent again. See [Retries](/concepts/retries/).

## Shared state

The pause, warm-up and quota state and the SES account's limits are stored in PostgreSQL, so the SMTP relay on any
replica obeys the same state as the leader, and a changed limit applies on every replica within about a second. If the
state cannot be read, nothing is sent: the relay answers `451` and the queue does not pick.

So is the order in which mail goes out. Every message, from the queue or the relay, first books its turn in one shared
row, so all replicas together stay within the SES rate, also while the leader changes. No replica holds that row while it
waits, so one that stops or loses its network does not stop the others.

Give every replica the same `OPENOUTBOX_SMTP_LISTEN`, `OPENOUTBOX_MAX_RATE` and `OPENOUTBOX_RELAY_*`. If they differ for
a while, for example during a rolling update that turns the relay on, the totals still hold: the shared row covers the
rate, and each side counts all mail of the last 24 hours against the daily limit. Only the split may be unfair: a leader
without the relay sets nothing aside for it, and the relay then answers `451` more often.

## Database connections

Use a direct connection for `migrate`. The service itself works through PgBouncer in transaction pooling mode (set
`OPENOUTBOX_DB_POOLER=1`); it keeps no session state.
