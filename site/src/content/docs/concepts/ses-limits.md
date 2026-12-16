---
title: SES limits and quota
description: The send rate, the rolling 24-hour quota, cooldown, warm-up, and the share kept for the relay.
---

Amazon SES limits an account by send rate (recipients per second) and by a 24-hour quota. OpenOutbox holds both in one
place, so applications cannot exceed them by accident.

## Rate

`OPENOUTBOX_MAX_RATE` (default 12) is the number of recipients per second the queue may send. SES counts every
recipient, and so does OpenOutbox.

## States

| State | Meaning |
|---|---|
| `normal` | Sending at the maximum rate. |
| `paused` | SES said "rate exceeded". Nothing is sent until the cooldown ends. |
| `warmup` | After a cooldown or a manual resume. Starts at 1 per second, doubles every 30 seconds, up to the maximum. |
| `paused_quota` | The daily quota is used up. Sending resumes when the rolling window frees room. |
| `manual` | An operator paused sending. Only `admin resume` ends it. |

The first cooldown is 60 seconds. Each throttle during a pause or warm-up doubles the next cooldown, up to 15 minutes.
Reaching `normal` resets it. The state is stored in PostgreSQL, so every replica obeys the same state within about a
second.

## Daily quota

The leader reads the account's 24-hour quota from SES every 15 minutes. Until it has done so, `OPENOUTBOX_ACCOUNT_DAILY`
(default 50000) is used. The quota is tracked over a **rolling** 24 hours.

The account quota is split like this:

- 3% is kept free as a safety margin.
- The SMTP relay gets a fixed share, `OPENOUTBOX_RELAY_DAILY` (default 5000).
- The queue gets the rest: `quota × 0.97 − relay share`.

Bulk mail may use 30% of the queue's share. See [Priorities](/openoutbox/concepts/priorities/).

## The relay's share

The [relay](/openoutbox/sending/smtp-relay/) sends during the SMTP transaction, outside the queue, with its own share of
the account rate (`OPENOUTBOX_RELAY_RATE`, default 2 recipients per second) taken from a bucket shared by all replicas.
When the relay's daily share is used up, it answers `451`.

## Pausing by hand

`openoutbox admin pause -by <name> -reason <text>` stops all sending, queue and relay, on every replica.
`admin resume` starts it again, with a warm-up. Both are logged as audit lines.
