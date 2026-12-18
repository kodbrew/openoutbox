import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'

import { readFileSync } from 'node:fs'

import { OpenOutbox, OpenOutboxError, VERSION, parseAddress } from '../src/index.ts'

type Handler = (body: any, req: IncomingMessage, res: ServerResponse) => void

async function server(handler: Handler): Promise<{ url: string; close: () => Promise<void>; calls: any[] }> {
  const calls: any[] = []
  const srv = createServer((req, res) => {
    let raw = ''
    req.on('data', (c) => (raw += c))
    req.on('end', () => {
      const body = raw ? JSON.parse(raw) : {}
      calls.push({
        path: req.url,
        body,
        auth: req.headers.authorization,
        proto: req.headers['connect-protocol-version'],
        ua: req.headers['user-agent'],
      })
      handler(body, req, res)
    })
  })
  await new Promise<void>((r) => srv.listen(0, '127.0.0.1', r))
  const { port } = srv.address() as AddressInfo
  return { url: `http://127.0.0.1:${port}`, calls, close: () => new Promise((r) => srv.close(() => r())) }
}

function json(res: ServerResponse, status: number, body: unknown) {
  res.writeHead(status, { 'Content-Type': 'application/json' })
  res.end(JSON.stringify(body))
}

const KEY = 'oobs_test_' + 'x'.repeat(43)

test('send maps the message to the Connect JSON request', async () => {
  const s = await server((_b, _q, res) => json(res, 200, { messageId: 'm1', status: 'STATUS_QUEUED', priority: 'PRIORITY_CRITICAL' }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    const r = await mail.send({
      from: 'Acme <noreply@acme.example>',
      to: ['veli@example.com', { email: 'b@example.com', name: 'B' }],
      replyTo: 'destek@acme.example',
      subject: 'Şifre sıfırlama',
      text: 'merhaba',
      priority: 'critical',
      tags: { kind: 'reset' },
      idempotencyKey: 'reset-1',
      attachments: [{ filename: 'a.html', contentType: 'text/html', content: new TextEncoder().encode('<p>x</p>') }],
    })
    assert.deepEqual(r, { messageId: 'm1', status: 'queued', priority: 'critical' })
    const c = s.calls[0]
    assert.equal(c.path, '/openoutbox.v1.MailService/Send')
    assert.equal(c.auth, `Bearer ${KEY}`)
    assert.equal(c.proto, '1')
    assert.deepEqual(c.body.from, { email: 'noreply@acme.example', name: 'Acme' })
    assert.deepEqual(c.body.to, [{ email: 'veli@example.com' }, { email: 'b@example.com', name: 'B' }])
    assert.deepEqual(c.body.replyTo, { email: 'destek@acme.example' })
    assert.equal(c.body.priority, 'PRIORITY_CRITICAL')
    assert.equal(c.body.idempotencyKey, 'reset-1')
    assert.equal(c.body.attachments[0].content, Buffer.from('<p>x</p>').toString('base64'))
  } finally {
    await s.close()
  }
})

test('retries unavailable with the same idempotency key', async () => {
  let n = 0
  const s = await server((_b, _q, res) => {
    n++
    if (n < 3) return json(res, 503, { code: 'unavailable', message: 'store unavailable' })
    json(res, 200, { messageId: 'm2', status: 'STATUS_QUEUED' })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    const r = await mail.send({ from: 'a@acme.example', to: 'b@example.com', subject: 's', text: 't' })
    assert.equal(r.messageId, 'm2')
    assert.equal(s.calls.length, 3)
    assert.ok(s.calls[0].body.idempotencyKey.startsWith('sdk-'))
    assert.equal(new Set(s.calls.map((c) => c.body.idempotencyKey)).size, 1)
  } finally {
    await s.close()
  }
})

test('does not retry a refusal and exposes the reason', async () => {
  const s = await server((_b, _q, res) => json(res, 403, { code: 'permission_denied', message: 'sender_not_allowed' }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(
      mail.send({ from: 'x@acme.example', to: 'b@example.com', subject: 's', text: 't' }),
      (e: unknown) => e instanceof OpenOutboxError && e.code === 'permission_denied' && e.reason === 'sender_not_allowed' && !e.unavailable,
    )
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})

test('gives up after the retries with unavailable', async () => {
  const mail = new OpenOutbox({ apiKey: KEY, baseUrl: 'http://127.0.0.1:1', retries: 2, retryBaseMs: 1, timeoutMs: 500 })
  await assert.rejects(
    mail.send({ from: 'a@acme.example', to: 'b@example.com', subject: 's', text: 't' }),
    (e: unknown) => e instanceof OpenOutboxError && e.unavailable && e.code === 'unavailable',
  )
})

test('listEvents maps the events and returns the next cursor', async () => {
  const s = await server((b, _q, res) => {
    if (b.after === '42') return json(res, 200, {}) // no new events: the server leaves everything out
    assert.equal(b.after, '41')
    json(res, 200, {
      events: [
        { eventId: '42', messageId: 'm', type: 'bounced', detail: 'bounce_type=Permanent', occurredAt: 't' },
        { eventId: '43', messageId: 'm', type: 'delivered', occurredAt: 't2' }, // detail left out when empty
      ],
      nextCursor: '43',
    })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    const r = await mail.listEvents('41')
    assert.deepEqual(r, {
      events: [
        { eventId: '42', messageId: 'm', type: 'bounced', detail: 'bounce_type=Permanent', occurredAt: 't' },
        { eventId: '43', messageId: 'm', type: 'delivered', detail: '', occurredAt: 't2' },
      ],
      nextCursor: '43',
    })
    assert.deepEqual(await mail.listEvents('42'), { events: [], nextCursor: '42' })
  } finally {
    await s.close()
  }
})

test('getMessage maps the message and fills omitted fields', async () => {
  const s = await server((b, _q, res) => {
    if (b.messageId === 'bare') return json(res, 200, { message: { messageId: 'bare' } })
    json(res, 200, {
      message: {
        messageId: 'm1',
        status: 'STATUS_DELIVERED',
        priority: 'PRIORITY_CRITICAL',
        from: 'no-reply@acme.example',
        recipientDomain: 'example.com',
        tags: { kind: 'reset' },
        createdAt: '2026-12-01T10:00:00Z',
        sentAt: '2026-12-01T10:00:01Z',
        sesMessageId: 'ses-1',
        events: [{ eventId: '7', messageId: 'm1', type: 'delivered', occurredAt: '2026-12-01T10:00:02Z' }],
      },
    })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    assert.deepEqual(await mail.getMessage('m1'), {
      messageId: 'm1',
      status: 'delivered',
      priority: 'critical',
      from: 'no-reply@acme.example',
      recipientDomain: 'example.com',
      onBehalfOf: '',
      tags: { kind: 'reset' },
      createdAt: '2026-12-01T10:00:00Z',
      sentAt: '2026-12-01T10:00:01Z',
      sesMessageId: 'ses-1',
      events: [{ eventId: '7', messageId: 'm1', type: 'delivered', detail: '', occurredAt: '2026-12-01T10:00:02Z' }],
    })
    assert.equal(s.calls[0].path, '/openoutbox.v1.MailService/GetMessage')
    assert.deepEqual(s.calls[0].body, { messageId: 'm1' })
    assert.deepEqual(await mail.getMessage('bare'), {
      messageId: 'bare',
      status: 'queued',
      priority: 'transactional',
      from: '',
      recipientDomain: '',
      onBehalfOf: '',
      tags: {},
      createdAt: '',
      sentAt: '',
      sesMessageId: '',
      events: [],
    })
  } finally {
    await s.close()
  }
})

test('a 2xx answer that is not JSON is invalid_response and is not retried', async () => {
  const s = await server((_b, _q, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html' })
    res.end('<html>proxy login</html>')
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(
      mail.send({ from: 'a@acme.example', to: 'b@example.com', subject: 's', text: 't' }),
      (e: unknown) =>
        e instanceof OpenOutboxError && e.code === 'internal' && e.reason === 'invalid_response' && !e.unavailable,
    )
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})

test('baseUrl must use https, except on loopback or with allowInsecureHttp', () => {
  const insecure = (e: unknown) =>
    e instanceof OpenOutboxError &&
    e.code === 'invalid_argument' &&
    e.reason === 'insecure_base_url' &&
    e.message.includes('allowInsecureHttp: true')
  assert.throws(() => new OpenOutbox({ apiKey: KEY, baseUrl: 'http://openoutbox:8080' }), insecure)
  assert.throws(() => new OpenOutbox({ apiKey: KEY, baseUrl: 'http://mail.example.com' }), insecure)
  for (const baseUrl of ['https://mail.example.com', 'http://localhost:8080', 'http://127.0.0.1:8080', 'http://[::1]:8080']) {
    assert.doesNotThrow(() => new OpenOutbox({ apiKey: KEY, baseUrl }), baseUrl)
  }
  assert.doesNotThrow(() => new OpenOutbox({ apiKey: KEY, baseUrl: 'http://openoutbox:8080', allowInsecureHttp: true }))
  const format = (e: unknown) => e instanceof OpenOutboxError && e.reason === 'base_url_format'
  assert.throws(() => new OpenOutbox({ apiKey: KEY, baseUrl: 'ftp://mail.example.com' }), format)
  assert.throws(() => new OpenOutbox({ apiKey: KEY, baseUrl: 'mail.example.com' }), format)
  assert.throws(() => new OpenOutbox({ apiKey: KEY } as never), format) // baseUrl is required
})

test('User-Agent carries the SDK name and the package version', async () => {
  const pkg = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8')) as { version: string }
  assert.equal(VERSION, pkg.version)
  const s = await server((_b, _q, res) => json(res, 200, { removed: 0 }))
  try {
    await new OpenOutbox({ apiKey: KEY, baseUrl: s.url }).removeSuppression('a@example.com')
    assert.equal(s.calls[0].ua, `openoutbox-node/${VERSION}`)
  } finally {
    await s.close()
  }
})

test('parseAddress and key format', () => {
  assert.deepEqual(parseAddress('"Acme Destek" <destek@acme.example>'), { email: 'destek@acme.example', name: 'Acme Destek' })
  assert.deepEqual(parseAddress(' a@b.co '), { email: 'a@b.co' })
  assert.deepEqual(parseAddress('<a@b.co>'), { email: 'a@b.co' })
  assert.deepEqual(parseAddress('A <b> <a@b.co>'), { email: 'a@b.co', name: 'A <b>' })
  assert.deepEqual(parseAddress('"Q" <a b@c.co>'), { email: '"Q" <a b@c.co>' }) // not an address in angle brackets
  assert.deepEqual(parseAddress('x' + ' '.repeat(50_000) + '<'), { email: 'x' + ' '.repeat(50_000) + '<' })
  assert.deepEqual(parseAddress('https://example.com' + '/'.repeat(3)), { email: 'https://example.com///' })
  const baseUrl = 'https://mail.example.com'
  assert.throws(() => new OpenOutbox({ apiKey: 'kbs_live_nope', baseUrl }), OpenOutboxError)
  // A token id is not a secret.
  assert.throws(() => new OpenOutbox({ apiKey: 'oobk_live_' + '0'.repeat(16), baseUrl }), OpenOutboxError)
  // Secrets of earlier releases keep working.
  assert.doesNotThrow(() => new OpenOutbox({ apiKey: 'kbms_live_' + 'x'.repeat(43), baseUrl }))
})

test('headers, bypassSuppression and removeSuppression', async () => {
  const s = await server((b, q, res) => {
    if (q.url?.endsWith('/RemoveSuppression')) return json(res, 200, { removed: 1 })
    json(res, 200, { messageId: 'm3', status: 'STATUS_QUEUED', priority: 'PRIORITY_CRITICAL' })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    await mail.send({
      from: 'Globex <no-reply@globex.example>', to: 'a@example.com', subject: 's', text: 't', priority: 'critical',
      bypassSuppression: true, headers: { 'List-Unsubscribe': '<https://globex.example/u/1>', 'List-Unsubscribe-Post': 'List-Unsubscribe=One-Click' },
    })
    assert.equal(s.calls[0].body.bypassSuppression, true)
    assert.equal(s.calls[0].body.headers['List-Unsubscribe-Post'], 'List-Unsubscribe=One-Click')
    assert.equal(await mail.removeSuppression('a@example.com'), 1)
    assert.deepEqual(s.calls[1].body, { address: 'a@example.com' })
    assert.equal(s.calls[1].path, '/openoutbox.v1.MailService/RemoveSuppression')
  } finally {
    await s.close()
  }
})

test('getSuppression maps the entries and fills omitted fields', async () => {
  const s = await server((b, _q, res) => {
    if (b.address === 'iyi@example.com') return json(res, 200, {})
    json(res, 200, {
      suppressions: [
        { senderDomain: 'acme.example', reason: 'bounce', createdAt: '2026-12-01T10:00:00Z' },
        { senderDomain: 'mail.acme.example', reason: 'transient', createdAt: '2026-12-10T10:00:00Z', expiresAt: '2026-12-17T10:00:00Z' },
      ],
    })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    assert.deepEqual(await mail.getSuppression('veli@example.com'), [
      { senderDomain: 'acme.example', reason: 'bounce', createdAt: '2026-12-01T10:00:00Z', expiresAt: '' },
      { senderDomain: 'mail.acme.example', reason: 'transient', createdAt: '2026-12-10T10:00:00Z', expiresAt: '2026-12-17T10:00:00Z' },
    ])
    assert.equal(s.calls[0].path, '/openoutbox.v1.MailService/GetSuppression')
    assert.deepEqual(s.calls[0].body, { address: 'veli@example.com' })
    assert.deepEqual(await mail.getSuppression('iyi@example.com'), [])
  } finally {
    await s.close()
  }
})

test('getIdentity maps the identity and fills omitted fields', async () => {
  const s = await server((_b, req, res) => {
    if (req.headers.authorization?.includes('bare')) return json(res, 200, { app: { slug: 'acme' }, mode: 'live', scopes: ['read'] })
    json(res, 200, {
      app: { slug: 'acme', name: 'Acme' },
      mode: 'test',
      scopes: ['read', 'send'],
      defaultFrom: { address: 'no-reply@acme.example', name: 'Acme' },
      senders: [
        { pattern: '*@acme.example', domain: 'acme.example', status: 'DOMAIN_STATUS_READY', sendable: true },
        { pattern: 'news@mail.acme.example', domain: 'mail.acme.example', status: 'DOMAIN_STATUS_VERIFYING', detail: 'dkim_pending' },
        { pattern: 'x@new.example', domain: 'new.example', detail: 'domain_not_registered' },
      ],
    })
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    assert.deepEqual(await mail.getIdentity(), {
      app: { slug: 'acme', name: 'Acme' },
      mode: 'test',
      scopes: ['read', 'send'],
      defaultFrom: { address: 'no-reply@acme.example', name: 'Acme' },
      senders: [
        { pattern: '*@acme.example', domain: 'acme.example', status: 'ready', detail: '', sendable: true },
        { pattern: 'news@mail.acme.example', domain: 'mail.acme.example', status: 'verifying', detail: 'dkim_pending', sendable: false },
        { pattern: 'x@new.example', domain: 'new.example', status: '', detail: 'domain_not_registered', sendable: false },
      ],
    })
    assert.equal(s.calls[0].path, '/openoutbox.v1.MailService/GetIdentity')
    assert.equal(s.calls[0].auth, `Bearer ${KEY}`)
    assert.deepEqual(s.calls[0].body, {})

    // No default From: the field is absent, and no senders is an empty list.
    const bare = new OpenOutbox({ apiKey: 'oobs_live_bare', baseUrl: s.url })
    const id = await bare.getIdentity()
    assert.deepEqual(id, { app: { slug: 'acme', name: '' }, mode: 'live', scopes: ['read'], senders: [] })
    assert.equal('defaultFrom' in id, false)
  } finally {
    await s.close()
  }
})

test('getIdentity throws the service reason and does not retry it', async () => {
  const s = await server((_b, _q, res) => json(res, 403, { code: 'permission_denied', message: 'missing_scope_read' }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(mail.getIdentity(), (e: unknown) => e instanceof OpenOutboxError && e.reason === 'missing_scope_read' && !e.unavailable)
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})

const MSG = { from: 'a@acme.example', to: 'b@example.com', subject: 's', text: 't' }

test('redirects are never followed and are not retried', async () => {
  const target = await server((_b, _q, res) => json(res, 200, { messageId: 'm9' })) // must never be called
  const cases: [number, string][] = [
    [307, target.url],
    [302, target.url], // a followed 302 would end in a 200 with a body
    [308, 'http://api.localhost:1'], // a subdomain
  ]
  try {
    for (const [status, location] of cases) {
      const r = await server((_b, req, res) => {
        res.writeHead(status, { Location: location + (req.url ?? '') })
        res.end()
      })
      try {
        const mail = new OpenOutbox({ apiKey: KEY, baseUrl: r.url, retryBaseMs: 1 })
        await assert.rejects(
          mail.send(MSG),
          (e: unknown) =>
            e instanceof OpenOutboxError && e.code === `http_${status}` && e.reason === `http_${status}` && !e.unavailable,
        )
        assert.equal(r.calls.length, 1, `${status} retried`)
      } finally {
        await r.close()
      }
    }
    assert.equal(target.calls.length, 0)
  } finally {
    await target.close()
  }
})

test('HTTP errors without a Connect body map like connect-go', async () => {
  const cases: [number, string, string, string, boolean][] = [
    // status, content type, body, code, retried
    [400, 'text/html', '<p>bad</p>', 'internal', false],
    [400, 'application/json', '{}', 'internal', false],
    [401, 'text/plain', 'no', 'unauthenticated', false],
    [403, 'text/plain', 'no', 'permission_denied', false],
    [404, 'text/plain', 'not here', 'unimplemented', false],
    [429, 'text/plain', 'slow down', 'unavailable', true],
    [500, 'text/plain', 'oops', 'unknown', true],
    [502, 'text/html', '<p>bad gateway</p>', 'unavailable', true],
    [503, 'text/plain', 'down', 'unavailable', true],
    [504, 'text/plain', 'slow', 'unavailable', true],
    [418, 'text/plain', 'teapot', 'unknown', true],
  ]
  for (const [status, type, body, code, retried] of cases) {
    const s = await server((_b, _q, res) => {
      res.writeHead(status, { 'Content-Type': type })
      res.end(body)
    })
    try {
      const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retries: 1, retryBaseMs: 1 })
      await assert.rejects(
        mail.getIdentity(),
        (e: unknown) =>
          e instanceof OpenOutboxError && e.code === code && e.reason === `http_${status}` && e.unavailable === retried,
        `${status}`,
      )
      assert.equal(s.calls.length, retried ? 2 : 1, `${status}`)
    } finally {
      await s.close()
    }
  }
})

test('options must be valid numbers', () => {
  const baseUrl = 'https://mail.example.com'
  const bad = (e: unknown) => e instanceof OpenOutboxError && e.code === 'invalid_argument' && e.reason === 'invalid_config'
  for (const o of [
    { timeoutMs: NaN },
    { timeoutMs: 0 },
    { timeoutMs: -1 },
    { timeoutMs: Infinity },
    { retries: -1 },
    { retries: 1.5 },
    { retries: NaN },
    { retryBaseMs: -1 },
    { retryBaseMs: NaN },
  ]) {
    assert.throws(() => new OpenOutbox({ apiKey: KEY, baseUrl, ...o }), bad, JSON.stringify(o))
  }
  assert.doesNotThrow(() => new OpenOutbox({ apiKey: KEY, baseUrl, retries: 0, retryBaseMs: 0, timeoutMs: 1 }))
})

test('a send answer without messageId is invalid_response', async () => {
  const s = await server((_b, _q, res) => json(res, 200, { status: 'STATUS_QUEUED' }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(
      mail.send(MSG),
      (e: unknown) => e instanceof OpenOutboxError && e.code === 'internal' && e.reason === 'invalid_response',
    )
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})

test('an absent status is queued and an unknown one is unknown', async () => {
  let status: string | undefined
  const s = await server((_b, _q, res) => json(res, 200, { messageId: 'm1', status }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url })
    for (const [wire, want] of [
      [undefined, 'queued'],
      ['STATUS_UNSPECIFIED', 'queued'],
      ['STATUS_SOMETHING_NEW', 'unknown'],
      ['STATUS_DELIVERED', 'delivered'],
    ] as const) {
      status = wire
      assert.equal((await mail.send(MSG)).status, want, String(wire))
    }
  } finally {
    await s.close()
  }
})

test('a signal cancels the call without a retry', async () => {
  const pending: ServerResponse[] = []
  const s = await server((_b, _q, res) => {
    pending.push(res)
  })
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    const ac = new AbortController()
    const call = mail.send(MSG, { signal: ac.signal })
    while (s.calls.length === 0) await new Promise((r) => setTimeout(r, 5))
    ac.abort()
    await assert.rejects(
      call,
      (e: unknown) => e instanceof OpenOutboxError && e.code === 'canceled' && e.reason === 'canceled' && !e.unavailable,
    )
    assert.equal(s.calls.length, 1)

    // Already aborted: nothing is sent.
    await assert.rejects(mail.getIdentity({ signal: AbortSignal.abort() }), (e: unknown) => e instanceof OpenOutboxError && e.code === 'canceled')
    assert.equal(s.calls.length, 1)
  } finally {
    for (const res of pending) res.end()
    await s.close()
  }
})

test('a signal that fires during the backoff stops the retries', async () => {
  const s = await server((_b, _q, res) => json(res, 503, { code: 'unavailable', message: 'store unavailable' }))
  try {
    const mail = new OpenOutbox({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 60_000 })
    const started = Date.now()
    await assert.rejects(
      mail.listEvents('', 100, { signal: AbortSignal.timeout(100) }),
      (e: unknown) => e instanceof OpenOutboxError && e.code === 'canceled' && e.reason === 'deadline_exceeded',
    )
    assert.equal(s.calls.length, 1)
    assert.ok(Date.now() - started < 5_000)
  } finally {
    await s.close()
  }
})

test('errors do not echo the userinfo of baseUrl', () => {
  for (const baseUrl of ['http://user:pa55@openoutbox:8080', 'ftp://user:pa55@mail.example.com']) {
    assert.throws(
      () => new OpenOutbox({ apiKey: KEY, baseUrl }),
      (e: unknown) => e instanceof Error && !e.message.includes('pa55') && !e.message.includes('user'),
    )
  }
})
