---
description: Send mail from Node.js with the @openoutbox/node package.
---

# TypeScript SDK

The TypeScript SDK is published as the npm package [`@openoutbox/node`](https://www.npmjs.com/package/@openoutbox/node)
(source: `sdk/ts`). It needs Node.js 20.3 or newer (for `AbortSignal.any`), has no runtime dependencies, and is licensed under Apache 2.0.

```sh
npm install @openoutbox/node
```

The unscoped package `openoutbox` is only a stub that points here and is deprecated. If you installed it, replace it:
`npm uninstall openoutbox && npm install @openoutbox/node`, and change the imports.

It speaks the Connect protocol's JSON form over `fetch`, retries network errors, timeouts and the codes `unavailable`,
`deadline_exceeded`, `unknown` and `aborted` with the same idempotency key, and throws one error type. It never logs.

## Send

```ts
import { OpenOutbox } from '@openoutbox/node'

const mail = new OpenOutbox({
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
| `baseUrl` | required. Must be `https`, except for `localhost`, `127.0.0.1` and `::1`. |
| `allowInsecureHttp` | `false`. `true` allows plain `http` to any host, for example `http://openoutbox:8080` on a private container network. |
| `timeoutMs` | 10000 (one attempt); must be above 0 |
| `retries` | 3 extra attempts; `0` for a single attempt |
| `retryBaseMs` | 200, then multiplied by 4 each time, with ±20 % jitter |
| `fetch` | the global `fetch` |

The token secret travels in the `Authorization: Bearer` header of every request, so the constructor refuses a plain
`http` `baseUrl` (`OpenOutboxError` with code `invalid_argument`, reason `insecure_base_url`) unless the host is
loopback or you pass `allowInsecureHttp: true`. Use the opt-in only on a private network:

```ts
const mail = new OpenOutbox({
  apiKey: process.env.OPENOUTBOX_API_KEY!,
  baseUrl: 'http://openoutbox:8080', // a service named openoutbox on the same container network
  allowInsecureHttp: true,
})
```

## Message fields

`from`, `to`, `replyTo`, `subject`, `html`, `text`, `attachments` (`{ filename, contentType, content: Uint8Array }`),
`priority` (`'critical' | 'transactional' | 'bulk'`), `tags`, `idempotencyKey`, `onBehalfOf`, `headers`
(`List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`), `bypassSuppression` (only with `'critical'`).

Do not put personal data in `tags`: every admin UI user sees them, and they are kept longer than addresses (see
[the API fields](/sending/api/)).

## Messages, events and suppression

```ts
// one message's status and events (scope read)
const info = await mail.getMessage(result.messageId)
// { messageId, status: 'delivered', priority, from, recipientDomain, onBehalfOf, tags, createdAt, sentAt,
//   sesMessageId, events: [...] }

// events after the cursor, oldest first; store nextCursor and pass it next time
const { events, nextCursor } = await mail.listEvents(savedCursor, 100)
// [{ eventId: '42', messageId: 'm1', type: 'delivered', detail: '', occurredAt: '2026-12-01T10:00:02Z' }]

// why an address gets no mail: [] when it is not suppressed (scope read)
const entries = await mail.getSuppression('veli@example.com')
// [{ senderDomain: 'example.com', reason: 'bounce', createdAt: '2026-12-01T10:00:00Z', expiresAt: '' }]

// needs a live token with the suppressions:write scope
const removed = await mail.removeSuppression('veli@example.com')
```

A field the server leaves out is `''` (or `[]` / `{}`), never `undefined`. `nextCursor` equals the cursor you passed
when there are no new events. `getSuppression` covers only the application's own sender domains (see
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

Every failure throws `OpenOutboxError` with `code` (the Connect code), `reason` (see the
[API errors](/sending/api/#errors)) and `unavailable` (true when the service could not be reached after the
retries; nothing was queued twice). Network errors are `unavailable` / `unreachable` and timeouts
`deadline_exceeded` / `timeout`. A 2xx answer that is not JSON (a proxy's page, a wrong `baseUrl`) is `internal` /
`invalid_response` and is not retried. Redirects are never followed: a 3xx is `http_<status>` (for example
`http_307`) and is not retried. An HTTP error without a Connect error body maps like connect-go, with reason
`http_<status>`: 400 `internal`, 401 `unauthenticated`, 403 `permission_denied`, 404 `unimplemented`,
429/502/503/504 `unavailable` (retried), anything else `unknown` (retried).

Every call takes an optional last argument `{ signal }`. An aborted signal ends the call and its retries with
`canceled` / `canceled` (or `deadline_exceeded` for an `AbortSignal.timeout` signal):

```ts
await mail.send(message, { signal: AbortSignal.timeout(5_000) })
```

```ts
import { OpenOutboxError } from '@openoutbox/node'

try {
  await mail.send(message)
} catch (e) {
  if (e instanceof OpenOutboxError && e.reason === 'hourly_limit') {
    // try again later
  }
  throw e
}
```
