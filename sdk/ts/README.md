# @openoutbox/node

The server-side TypeScript SDK for [OpenOutbox](https://github.com/kodbrew/openoutbox), a self-hosted mail sending service on Amazon SES. Node.js 20.3 or newer, no runtime dependencies.

```sh
npm install @openoutbox/node
```

```ts
import { OpenOutbox } from '@openoutbox/node'

const mail = new OpenOutbox({
  apiKey: process.env.OPENOUTBOX_API_KEY!, // oobs_live_... or oobs_test_...
  baseUrl: 'https://mail.example.com',
})

const result = await mail.send({
  from: 'Shop <no-reply@example.com>',
  to: 'veli@example.com',
  subject: 'Your receipt',
  html,
  text,
})
```

It speaks the Connect protocol's JSON form over `fetch`, retries network errors, timeouts and the codes `unavailable`, `deadline_exceeded`, `unknown` and `aborted` with the same idempotency key, and throws one error type (`OpenOutboxError`). It never logs.

`baseUrl` must use `https`: the token travels in the `Authorization` header of every request. Plain `http` is accepted only for `localhost`, `127.0.0.1` and `::1`, or when you opt in with `allowInsecureHttp: true`, for example for `http://openoutbox:8080` on a private container network.

The unscoped npm package `openoutbox` is only a deprecated stub that points here. If you installed it, switch to `@openoutbox/node` and change the imports.

Upgrading from 0.2: see the [changelog](https://github.com/kodbrew/openoutbox/blob/master/CHANGELOG.md) (`Mail` is now `OpenOutbox`, `MailError` is `OpenOutboxError`, `events()` is `listEvents()` and returns `nextCursor`, and `baseUrl` is required).

Full guide: <https://kodbrew.github.io/openoutbox/sending/typescript-sdk/>

## License

Apache-2.0
