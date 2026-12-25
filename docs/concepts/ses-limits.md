---
description: The send rate, the rolling 24-hour quota, cooldown, warm-up, and the share kept for the relay.
---

# SES limits and quota

Amazon SES limits an account by send rate (recipients per second) and by a 24-hour quota. OpenOutbox holds both in one
place, so applications cannot exceed them by accident.

## Rate

OpenOutbox sends at the SES account's own rate. The leader reads it from SES (`GetAccount`) every 15 minutes, together
with the 24-hour quota, and stores both for every replica. When SES raises or lowers the rate, the new value applies on
its own, without a restart.

| Situation | Recipients per second, queue and relay together |
|---|---|
| Nothing set | The SES rate, as it is. |
| A manual value in the admin UI | That value, but never more than the SES rate. It wins over `OPENOUTBOX_MAX_RATE`. |
| `OPENOUTBOX_MAX_RATE` is set | That value, but never more than the SES rate. |
| SES was never read, a value is set | That value, as it is. The admin UI says so and the log has a warning. |
| SES was never read, nothing set | 1, the rate of an account in the SES sandbox. |
| A later read fails | The last value read stays. |

Reading needs the `ses:GetAccount` permission, which the [documented policy](/aws-setup/) has. Without it, and
with neither a manual value nor `OPENOUTBOX_MAX_RATE`, sending stays at 1 per second.

**Sending and limits** in the admin UI shows, for the rate and for the daily limit, what SES allows, the manual value,
the value that applies and why, and the time of the last read.

SES counts every recipient, and so does OpenOutbox. Queue and relay, on all replicas, take turns: every message books the
next free moment before it goes out, in the order in which they ask, whatever their size. So a large message is not
overtaken again and again by small ones, and mail from the queue and the relay cannot hold each other up. Together they
send at most the SES rate in any single second. A rate with a fraction holds on average: 1.5 per second is two in one
second and one in the next.

A message to more recipients than one second allows cannot be split. It waits until the second before it is empty, goes
out alone, and the next message waits until its recipients are paid for. At 14 per second, a message to 50 recipients is
followed by a pause of about 3.6 seconds.

The relay gets at most half of the rate and its bounce reports at most a quarter, so the queue always gets turns too, also
below 1 per second, where the turns are far apart.

A message waits in the queue for its turn. If the database goes away meanwhile, or the leader stops, it is still queued
and goes out later. The turns follow the clock of the database server. If that clock is set back, sending stops for up to
about 5 seconds.

The rate is an upper bound, not a promise. The queue sends one message after the other, so the time SES takes to answer
bounds it too.

### Sending pauses again and again

If sending pauses for 60 seconds over and over because SES says the rate is exceeded (`sender.throttled` in the log),
something else is probably sending through the same account, or the network bunches calls together. Set
a manual rate a little below the SES rate under **Sending and limits**, for example 12 on an account with 14. It applies
at once, without a restart. `OPENOUTBOX_MAX_RATE` does the same from the environment.

## Set a limit by hand

An admin can switch each limit from **Automatic (SES)** to **Manual** under **Sending and limits**. The value is stored
in the database and applies on every replica within about a second. **Back to automatic** removes it.

- The rate may be 0.1 to 10,000 recipients per second, the daily limit a whole number from 10 to 100,000,000. To stop
  sending, use **Pause all sending**.
- A value above the SES limit can be saved, for example ahead of a raise you asked AWS for. The form warns, and the SES
  limit applies until SES allows more.
- When SES later lowers its limit below the manual value, the SES limit applies.
- Queue and relay share the value, like the automatic one.
- A pause keeps its end and a warm-up its step.
- Every change is in the audit log (`sending.limit`) with the old and the new value. If someone else changed a limit
  after you opened the page, your change is refused once, and you see the current value first.

[`openoutbox admin limit-set`](/admin-commands/) does the same from the command line.

## States

<SenderStates />

| State | Meaning |
|---|---|
| `normal` | Sending at the maximum rate. |
| `paused` | SES said "rate exceeded", or that sending is paused for the account. Nothing is sent until the cooldown ends. |
| `warmup` | After a cooldown or a manual resume. Starts at 1 per second and doubles every 30 seconds. Once it reaches the maximum rate, and after 30 seconds at the earliest, the state is `normal` again (at 14 per second, after 2 minutes). |
| `paused_quota` | The daily quota is used up. Sending resumes at full rate, without a warm-up, when the rolling window frees room. |
| `manual` | An operator paused sending. Only `admin resume` ends it. |

The first cooldown is 60 seconds. Each throttle during a pause or warm-up doubles the next cooldown, up to 15 minutes.
Reaching `normal` from a warm-up resets it. A changed rate does not: a pause keeps its end and a warm-up its step. While the state is `manual`, throttling and quota errors do not change it.

There are two ways to `paused_quota`. When SES itself answers "daily quota exceeded", the shared state changes, and the
relay stops too. When only the queue's own share is used up, the leader holds back the queue and the relay keeps its
share. The state is stored in PostgreSQL, so every replica obeys the same state within about a
second.

## Daily limit

The daily limit is the account's 24-hour quota, as SES gives it. Until the leader has read it, `OPENOUTBOX_ACCOUNT_DAILY`
(default 50000) is used. A manual value goes before both, but never above a known quota. An account without a daily limit (SES reports `-1`) has none here either. Use is counted over a
**rolling** 24 hours.

The queue may use everything the relay's share leaves. When little is left, a message to more recipients than that waits
until the window frees enough, and smaller ones go on, in the usual order, until the limit is used up. So at the end of
the daily limit, a smaller transactional or bulk message can go out before a critical one that does not fit.

A message to more recipients than the whole daily share stays queued too, and does not hold up the others. No message
fails because of a limit: it goes out when the limit is raised. Until then its page in the admin UI says why it waits. The
relay answers `451`, so such a message waits at the mail server. A message has at most 50 recipients, so this only happens
with very small limits. The form for a manual daily limit warns about them.

Nothing is kept free as a margin, so if something else sends through the same account, SES may refuse mail before
OpenOutbox expects it. Sending then pauses, as described above.

Bulk mail may use 30% of the queue's share, and waits once 80% of it is used. See
[Priorities](/concepts/priorities/#bulk-share).

## The relay's share

The [relay](/sending/smtp-relay/) sends during the SMTP transaction, outside the queue. When it is on
(`OPENOUTBOX_SMTP_LISTEN` is set), a part of each limit is set aside for it:

- `OPENOUTBOX_RELAY_RATE` of the rate (default 2 recipients per second), from a bucket shared by all replicas;
- `OPENOUTBOX_RELAY_DAILY` of the daily limit (default 5000 recipients).

It is never more than half of the limit, so with a small limit queue and relay both still move: at 1 per second each
gets 0.5. During a warm-up both slow down by the same factor. When the relay's share is used up, it answers `451` at
once. Within its share, a message waits for its turn, usually well under a second. When its turn is more than 5 seconds
away, for example at 1 per second behind a queued message to 20 recipients, the relay answers `451` and books nothing.

[Bounce reports](/sending/smtp-relay/#bounces-after-ses-accepted-the-mail) that OpenOutbox writes for relayed mail wait
for their turn like every message, and count as relay mail in the daily limit. They may use the whole account's daily
room, so a day with much relay mail does not stop them.

Without the relay, the queue gets the whole of both limits.

## Pausing by hand

`openoutbox admin pause -by <name> -reason <text>` stops all sending, queue and relay, on every replica.
`admin resume` starts it again, with a warm-up. Both are logged as audit lines.
