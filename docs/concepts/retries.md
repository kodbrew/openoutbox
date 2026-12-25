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

## Never twice

If the leader stops in the middle of a call to SES, the outcome is unknown. A message left in `sending` for more than 5
minutes is marked `failed` and is **not** sent again, because OpenOutbox cannot know that SES did not already send it.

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
