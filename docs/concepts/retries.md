---
description: How failed sends are retried, and how an idempotency key makes retries safe.
---

# Retries and idempotency

## Retries

When a call to SES fails with a transient error, the message goes back to the queue with a delay. The delays are:

10 seconds, 1 minute, 5 minutes, 30 minutes, then 2 hours for every later attempt.

When the next retry would fall more than 24 hours after the message was created, the message fails (`failed`), but not
before it had each of these retries: it may have waited that long for a limit or a pause. A message that SES rejects
(`rejected`) is not retried.

SES throttling and quota errors do not count as failures of the message. They pause sending for all messages and the
message is put back. See [SES limits and quota](/concepts/ses-limits/).

## At least once

OpenOutbox sends a message **at least once**, or ends it as `failed`, `rejected` or `suppressed`. In rare cases a message
can go out **twice**:

- **SES's answer does not arrive.** A call to SES has a limit of 30 seconds. When the answer takes longer, or the
  connection breaks before it, the call counts as failed and the message is tried again, although SES may have taken it.
- **The process is frozen** past that limit during a call, for example with its virtual machine. When it goes on, the call
  counts as failed in the same way.

In both cases OpenOutbox cannot know whether SES took the message, and prefers a possible duplicate to a lost message.

It is the other way round when a replica **stops** (crash, kill, power loss) in the middle of a call. The message stays in
`sending`. After 5 minutes it is marked `failed` with an unknown outcome and is not sent again: it may have gone out or
not. Look for such messages by the `failed` status; the error says `outcome unknown`.

When a replica gets SES's answer so late that its message was marked `failed` meanwhile, it logs
`message.sent_not_recorded` with the message id and the SES message id: that message did go out. With
[feedback](/concepts/feedback/) set up, SES's own event then changes the status to `delivered`, `bounced` or `complained`.
When that event comes first, the message is recorded as sent by it, and nothing is logged. When the message already has
another SES message id, it went out twice, and the same line is logged.

## Idempotency

Every `Send` carries an `idempotency_key` (1 to 128 printable ASCII characters). Within 24 hours, for the same
application:

- the same key with the **same request** returns the first message and queues nothing new;
- the same key with a **different request** is refused with `idempotency_key_reused`.

After 24 hours the key is forgotten: the same key, with the same request or another one, queues a new message. The
earlier message keeps its row and its status, without the key.

The SDKs generate a key when you give none, and reuse it for their own retries. For safe retries across restarts of your
own process, pass a key derived from your own event (for example `reset-<user>-<token>`).

SMTP submission and relay derive the key from the `Message-ID` header. Without one, a random key is used and a retry
cannot be recognised.
