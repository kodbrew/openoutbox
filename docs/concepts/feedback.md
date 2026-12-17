---
description: How SES bounce, complaint and delivery events become statuses and suppressions.
---

# Feedback and suppression

## How events arrive

<FeedbackPath />

SES publishes events for a configuration set to SNS, and SNS puts them in an SQS queue. Set the configuration set with
`OPENOUTBOX_SES_CONFIG_SET` and the queue with `OPENOUTBOX_SQS_QUEUE_URL`. The leader long-polls the queue, applies each
event once (events are de-duplicated by id), and then deletes it. There is no inbound webhook. The event queue is read
only with `OPENOUTBOX_SENDER=ses`.

## Statuses

A message moves through `queued`, `sending`, `sent` (accepted by SES), and then `delivered`, `bounced` or
`complained`. Other final states are `suppressed`, `rejected`, `failed` and `test`.

A weaker later event never overwrites a stronger one: a complaint after a delivery wins, and a delivery after a
complaint does not undo it.

Events are kept per message. Read them with `GetMessage` or poll `ListEvents`. They never contain an address, only the
recipient domain.

## Suppression

Suppression is kept **per sender domain**.

| Cause | Suppressed |
|---|---|
| Permanent (hard) bounce | Until removed (see retention below). |
| Complaint | Until removed. |
| 3 transient (soft) bounces in a row | For 7 days. |

- A suppressed recipient is never sent to. When a message is queued, suppressed recipients are dropped from it. Only
  when every recipient is suppressed does the message get status `suppressed`; otherwise it is queued for the others,
  with `suppressed_recipients=<n>` in its detail.
- A `critical` message may set `bypass_suppression` (account and moderation mail the user must receive). It is refused
  for any other priority.
- `RemoveSuppression` lifts a **bounce** suppression for the caller's own sender domains. It needs the
  `suppressions:write` scope and a live token. Complaints and shared domains are an operator's decision
  (`admin unsuppress`).
- `GetSuppression` tells an application whether an address is suppressed and why (`bounce`, `transient`, `complaint`
  or `manual`), with when the entry was made and when it ends (empty when permanent). It needs only the `read` scope;
  test tokens work too. It covers the same domains as `RemoveSuppression`: the caller's own sender domains that no
  other application sends from. Entries of shared domains and of other applications are never returned, and an
  expired temporary entry is not reported, since it no longer stops sending. Not suppressed is an empty list.
- The SMTP relay refuses a permanently suppressed recipient at `RCPT TO` with `550 5.1.1`. Transient suppressions do not
  stop relayed human mail.

![The Suppressions tab of Reputation and feedback: a search by exact address, sender domain and reason, and a list of masked addresses with their sender domain, reason (bounce, complaint or transient), since, last event and end date or permanent.](/screenshots/suppression-list.webp)

The suppression list. Addresses are shown masked; a search by exact address matches its keyed hash. {.oo-caption}

A permanent suppression is deleted 3 years after the address's last bounce or complaint. See
[Retention](/concepts/retention/).

Without the event queue nothing of this happens: statuses stop at `sent`, nothing is suppressed, and the
[reputation gate](/concepts/reputation/) does not run.
