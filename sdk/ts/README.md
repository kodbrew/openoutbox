# @openoutbox/node

The server-side TypeScript SDK for [OpenOutbox](https://github.com/kodbrew/openoutbox), a self-hosted mail sending service on Amazon SES. Node.js 20 or newer, no runtime dependencies.

```sh
npm install @openoutbox/node
```

```ts
import { Mail } from '@openoutbox/node'

const mail = new Mail({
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

It speaks the Connect protocol's JSON form over `fetch`, retries network errors and `unavailable` / `deadline_exceeded` answers with the same idempotency key, and throws one error type (`MailError`). It never logs.

This package was published as `openoutbox` before; that name is now a deprecated stub. Switch to `@openoutbox/node` and change the imports.

Full guide: <https://kodbrew.github.io/openoutbox/sending/typescript-sdk/>

## License

Apache-2.0
