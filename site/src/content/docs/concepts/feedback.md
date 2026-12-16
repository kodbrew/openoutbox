---
title: Feedback and suppression
description: How SES bounce, complaint and delivery events become statuses and suppressions.
---

## How events arrive

SES publishes events for a configuration set to SNS, and SNS puts them in an SQS queue. Set the configuration set with
`OPENOUTBOX_SES_CONFIG_SET` and the queue with `OPENOUTBOX_SQS_QUEUE_URL`. The leader long-polls the queue, applies each
event once (events are de-duplicated by id), and then deletes it. There is no inbound webhook.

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

- A suppressed recipient is never sent to. For the API, the message gets status `suppressed`.
- A `critical` message may set `bypass_suppression` (account and moderation mail the user must receive). It is refused
  for any other priority.
- `RemoveSuppression` lifts a **bounce** suppression for the caller's own sender domains. It needs the
  `suppressions:write` scope and a live token. Complaints and shared domains are an operator's decision
  (`admin unsuppress`).
- The SMTP relay refuses a permanently suppressed recipient at `RCPT TO` with `550 5.1.1`. Transient suppressions do not
  stop relayed human mail.

A suppression is kept for 3 years from the address's last bounce or complaint.
