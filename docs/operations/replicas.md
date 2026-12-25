---
description: Run more than one replica; one leader sends.
---

# Running replicas

You can run two or more replicas of `openoutbox serve` against the same PostgreSQL database.

## What every replica does

- Serves the HTTP/gRPC API and SMTP (submission and relay).
- Accepts and queues mail.
- Reports the queue and the sender's state as [metrics](/operations/observability/#metrics).

## What only the leader does

- Sends queued mail to SES.
- Reads the SES account's sending rate and 24-hour quota (every 15 minutes) and stores them for every replica.
- Reads the feedback queue and applies events and reputation.
- Runs the retention job (hourly), sender domain checks and ACME renewal.

## Leader election

Leadership is a lease row in PostgreSQL named `sender`. A replica takes it when it is free or expired. The lease lasts
15 seconds and is renewed every 5 seconds. On a clean shutdown the leader releases the lease, so another replica takes
over at once. If a leader dies, is frozen, or loses its connection to the database, another takes over within about 15
seconds and the queue goes on.

A leader that stops holds nobody up, wherever it stops:

- It writes what became of a message in one statement, so it never keeps the message's row locked.
- Transactions that need more than one step (SES events, retention, a reused idempotency key) are ended by PostgreSQL
  when their replica is silent for 1 to 10 seconds.
- The sender does not wait for a message that someone else has locked: it goes on with the others and comes back to it.
  Each of its database calls has a time limit, so a lock on a whole table or a database out of reach is an error in the
  log, and it tries again.

A message that was being sent when a leader died has an unknown outcome. It is marked `failed` after 5 to 6 minutes and is
not sent again. When a leader was only frozen, or got no answer from SES, the message is tried again and can go out twice.
See [Retries](/concepts/retries/#at-least-once).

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

Behind a pooler the replicas share its server connections. A replica that freezes in the middle of its transactions keeps
those connections, and when it holds all of them the other replicas wait too. So limit how long a transaction may sit
idle, with one of these:

- in PostgreSQL, for OpenOutbox's own role: `ALTER ROLE openoutbox SET idle_in_transaction_session_timeout = '10s'`. It
  applies to new connections;
- in PgBouncer, for everything behind it: `idle_transaction_timeout = 10`.

Do not make the pool very small either.
