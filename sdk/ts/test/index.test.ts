import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'

import { Mail, MailError, parseAddress } from '../src/index.ts'

type Handler = (body: any, req: IncomingMessage, res: ServerResponse) => void

async function server(handler: Handler): Promise<{ url: string; close: () => Promise<void>; calls: any[] }> {
  const calls: any[] = []
  const srv = createServer((req, res) => {
    let raw = ''
    req.on('data', (c) => (raw += c))
    req.on('end', () => {
      const body = raw ? JSON.parse(raw) : {}
      calls.push({ path: req.url, body, auth: req.headers.authorization, proto: req.headers['connect-protocol-version'] })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(
      mail.send({ from: 'x@acme.example', to: 'b@example.com', subject: 's', text: 't' }),
      (e: unknown) => e instanceof MailError && e.code === 'permission_denied' && e.reason === 'sender_not_allowed' && !e.unavailable,
    )
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})

test('gives up after the retries with unavailable', async () => {
  const mail = new Mail({ apiKey: KEY, baseUrl: 'http://127.0.0.1:1', retries: 2, retryBaseMs: 1, timeoutMs: 500 })
  await assert.rejects(
    mail.send({ from: 'a@acme.example', to: 'b@example.com', subject: 's', text: 't' }),
    (e: unknown) => e instanceof MailError && e.unavailable && e.code === 'unavailable',
  )
})

test('events returns the cursor', async () => {
  const s = await server((b, _q, res) => {
    assert.equal(b.after, '41')
    json(res, 200, { events: [{ eventId: '42', messageId: 'm', type: 'bounced', detail: 'bounce_type=Permanent', occurredAt: 't' }], nextCursor: '42' })
  })
  try {
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url })
    const r = await mail.events('41')
    assert.equal(r.cursor, '42')
    assert.equal(r.events[0]?.type, 'bounced')
  } finally {
    await s.close()
  }
})

test('parseAddress and key format', () => {
  assert.deepEqual(parseAddress('"Acme Destek" <destek@acme.example>'), { email: 'destek@acme.example', name: 'Acme Destek' })
  assert.deepEqual(parseAddress(' a@b.co '), { email: 'a@b.co' })
  assert.throws(() => new Mail({ apiKey: 'kbs_live_nope' }), MailError)
  assert.throws(() => new Mail({ apiKey: 'oobk_live_' + '0'.repeat(16) }), MailError) // a token id is not a secret
  // Secrets of earlier releases keep working.
  assert.doesNotThrow(() => new Mail({ apiKey: 'kbms_live_' + 'x'.repeat(43) }))
})

test('headers, bypassSuppression and removeSuppression', async () => {
  const s = await server((b, q, res) => {
    if (q.url?.endsWith('/RemoveSuppression')) return json(res, 200, { removed: 1 })
    json(res, 200, { messageId: 'm3', status: 'STATUS_QUEUED', priority: 'PRIORITY_CRITICAL' })
  })
  try {
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url })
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
    const bare = new Mail({ apiKey: 'oobs_live_bare', baseUrl: s.url })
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
    const mail = new Mail({ apiKey: KEY, baseUrl: s.url, retryBaseMs: 1 })
    await assert.rejects(mail.getIdentity(), (e: unknown) => e instanceof MailError && e.reason === 'missing_scope_read' && !e.unavailable)
    assert.equal(s.calls.length, 1)
  } finally {
    await s.close()
  }
})
