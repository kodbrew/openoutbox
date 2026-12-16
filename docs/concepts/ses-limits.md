---
description: The send rate, the rolling 24-hour quota, cooldown, warm-up, and the share kept for the relay.
---

# SES limits and quota

Amazon SES limits an account by send rate (recipients per second) and by a 24-hour quota. OpenOutbox holds both in one
place, so applications cannot exceed them by accident.

## Rate

`OPENOUTBOX_MAX_RATE` (default 12) is the number of recipients per second the queue may send. SES counts every
recipient, and so does OpenOutbox.

## States

<SenderStates />

| State | Meaning |
|---|---|
| `normal` | Sending at the maximum rate. |
| `paused` | SES said "rate exceeded", or that sending is paused for the account. Nothing is sent until the cooldown ends. |
| `warmup` | After a cooldown or a manual resume. Starts at 1 per second and doubles every 30 seconds. Once it reaches the maximum rate, the state is `normal` again (with the default 12, after 2 minutes). |
| `paused_quota` | The daily quota is used up. Sending resumes at full rate, without a warm-up, when the rolling window frees room. |
| `manual` | An operator paused sending. Only `admin resume` ends it. |

The first cooldown is 60 seconds. Each throttle during a pause or warm-up doubles the next cooldown, up to 15 minutes.
Reaching `normal` from a warm-up resets it. While the state is `manual`, throttling and quota errors do not change it.

There are two ways to `paused_quota`. When SES itself answers "daily quota exceeded", the shared state changes, and the
relay stops too. When only the queue's own share is used up, the leader holds back the queue and the relay keeps its
share. The state is stored in PostgreSQL, so every replica obeys the same state within about a
second.

## Daily quota

The leader reads the account's 24-hour quota from SES every 15 minutes. Until it has done so, `OPENOUTBOX_ACCOUNT_DAILY`
(default 50000) is used. The quota is tracked over a **rolling** 24 hours.

The account quota is split like this:

- 3% is kept free as a safety margin.
- The SMTP relay gets a fixed share, `OPENOUTBOX_RELAY_DAILY` (default 5000).
- The queue gets the rest: `quota × 0.97 − relay share`.

Bulk mail may use 30% of the queue's share. See [Priorities](/concepts/priorities/).

## The relay's share

The [relay](/sending/smtp-relay/) sends during the SMTP transaction, outside the queue, with its own share of
the account rate (`OPENOUTBOX_RELAY_RATE`, default 2 recipients per second) taken from a bucket shared by all replicas.
When the relay's daily share is used up, it answers `451`.

## Pausing by hand

`openoutbox admin pause -by <name> -reason <text>` stops all sending, queue and relay, on every replica.
`admin resume` starts it again, with a warm-up. Both are logged as audit lines.
