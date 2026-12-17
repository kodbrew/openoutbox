---
description: Send mail from Node.js with the @openoutbox/node package.
---

# TypeScript SDK

The TypeScript SDK is published as the npm package [`@openoutbox/node`](https://www.npmjs.com/package/@openoutbox/node)
(source: `sdk/ts`). It needs Node.js 20 or newer, has no runtime dependencies, and is licensed under Apache 2.0.

```sh
npm install @openoutbox/node
```

The unscoped package `openoutbox` is only a stub that points here and is deprecated. If you installed it, replace it:
`npm uninstall openoutbox && npm install @openoutbox/node`, and change the imports.

It speaks the Connect protocol's JSON form over `fetch`, retries network errors and `unavailable` /
`deadline_exceeded` answers with the same idempotency key, and throws one error type. It never logs.

## Send

```ts
import { Mail } from '@openoutbox/node'

const mail = new Mail({
  apiKey: process.env.OPENOUTBOX_API_KEY!, // oobs_live_... or oobs_test_...
  baseUrl: 'https://mail.example.com',
})

const result = await mail.send({
  from: 'Shop <no-reply@example.com>',
  to: 'veli@example.com',
  replyTo: 'support@example.com',
  subject: 'Your receipt',
  html,
  text,
  priority: 'transactional',
  idempotencyKey: `receipt-${orderId}`, // optional; generated when absent
})
console.log(result.messageId, result.status) // queued, test or suppressed
```

Addresses may be `"Name <a@b.c>"`, `"a@b.c"` or `{ email, name }`. `to` takes one address or a list.

## Options

| Option | Default |
|---|---|
| `apiKey` | required. `oobs_` or `kbms_` secret; the constructor throws `api_key_format` for anything else. |
| `baseUrl` | `http://openoutbox:8080` |
| `timeoutMs` | 10000 (one attempt) |
| `retries` | 3 extra attempts |
| `retryBaseMs` | 200, then multiplied by 4 each time |
| `fetch` | the global `fetch` |

Always set `baseUrl`. The default is plain HTTP and only fits a private container network. Anywhere else, use an
`https://` URL: the token secret travels in the `Authorization: Bearer` header of every request.

## Message fields

`from`, `to`, `replyTo`, `subject`, `html`, `text`, `attachments` (`{ filename, contentType, content: Uint8Array }`),
`priority` (`'critical' | 'transactional' | 'bulk'`), `tags`, `idempotencyKey`, `onBehalfOf`, `headers`
(`List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`), `bypassSuppression` (only with `'critical'`).

Do not put personal data in `tags`: every admin UI user sees them, and they are kept longer than addresses (see
[the API fields](/sending/api/)).

## Events and suppression

```ts
const { events, cursor } = await mail.events(savedCursor, 100)

// why an address gets no mail: [] when it is not suppressed (scope read)
const entries = await mail.getSuppression('veli@example.com')
// [{ senderDomain: 'example.com', reason: 'bounce', createdAt: '2026-12-01T10:00:00Z', expiresAt: '' }]

// needs a live token with the suppressions:write scope
const removed = await mail.removeSuppression('veli@example.com')
```

`getSuppression` covers only the application's own sender domains (see
[Feedback and suppression](/concepts/feedback/)). `expiresAt` is empty for a permanent entry.

## Identity

```ts
// who the token is and which From addresses its application may use (scope read; test tokens work too)
const id = await mail.getIdentity()
// { app: { slug: 'shop', name: 'Shop' }, mode: 'live', scopes: ['send', 'read'],
//   defaultFrom: { address: 'no-reply@shop.example', name: 'Shop' },
//   senders: [{ pattern: '*@shop.example', domain: 'shop.example', status: 'ready', detail: '', sendable: true }] }
const usable = id.senders.filter((s) => s.sendable)
```

`defaultFrom` is absent when the application has no default. `status` is `''` for a domain that was never registered.
See [Identity](/sending/api/#identity) for what `sendable` means and which senders are left out.

## Errors

Every failure throws `MailError` with `code` (the Connect code), `reason` (see the
[API errors](/sending/api/#errors)) and `unavailable` (true when the service could not be reached after the
retries; nothing was queued twice).

```ts
import { MailError } from '@openoutbox/node'

try {
  await mail.send(message)
} catch (e) {
  if (e instanceof MailError && e.reason === 'hourly_limit') {
    // try again later
  }
  throw e
}
```
