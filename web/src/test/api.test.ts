import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { ApiError, api, errorMessage, post, qs, setCsrf, setForbiddenHandler, setUnauthorizedHandler } from '@/lib/api'
import { absoluteLink, createToken, inviteUser, passwordLink } from '@/lib/secrets'

type Call = { url: string; init: RequestInit }

function stubFetch(status: number, body: unknown) {
  const calls: Call[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit) => {
      calls.push({ url, init })
      return new Response(body === undefined ? '' : JSON.stringify(body), {
        status,
        headers: { 'Content-Type': 'application/json' },
      })
    }),
  )
  return calls
}

/** The ApiError a call fails with (the test fails when it succeeds). */
const failure = (p: Promise<unknown>): Promise<ApiError> =>
  p.then(
    () => {
      throw new Error('expected the call to fail')
    },
    (x: unknown) => x as ApiError,
  )

const header = (c: Call, name: string) => (c.init.headers as Record<string, string>)[name]

beforeEach(() => setCsrf('csrf-123'))
afterEach(() => {
  vi.unstubAllGlobals()
  setUnauthorizedHandler(null)
  setForbiddenHandler(null)
})

describe('CSRF header', () => {
  it('is sent on every non-GET request, searches included', async () => {
    const calls = stubFetch(200, {})
    await api('POST', '/messages/search', { recipient: 'a@b.example' })
    await api('PATCH', '/settings/retention', { body_days: null })
    await api('DELETE', '/tokens/x')
    await api('PUT', '/domains/acme.example', { status: 'pending' })
    for (const c of calls) expect(header(c, 'X-CSRF-Token')).toBe('csrf-123')
    expect(calls[0].url).toBe('/admin/api/messages/search')
    expect(header(calls[0], 'Content-Type')).toBe('application/json')
    expect(calls[0].init.body).toBe('{"recipient":"a@b.example"}')
  })

  it('is not sent on GET, and requests are same-origin and uncached', async () => {
    const calls = stubFetch(200, { ok: true })
    await api('GET', '/apps')
    expect(header(calls[0], 'X-CSRF-Token')).toBeUndefined()
    expect(calls[0].init.credentials).toBe('same-origin')
    expect(calls[0].init.cache).toBe('no-store')
  })

  it('uses relative URLs only', async () => {
    const calls = stubFetch(200, {})
    await post('/users', {})
    expect(calls[0].url.startsWith('/admin/api/')).toBe(true)
  })
})

describe('error mapping', () => {
  it("keeps the server's code and message", async () => {
    stubFetch(409, { error: { code: 'conflict', message: 'the slug is taken' } })
    const e = await failure(api('POST', '/apps', {}))
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(409)
    expect(e.code).toBe('conflict')
    expect(errorMessage(e)).toBe('The slug is taken')
  })

  it('falls back to http_<status> when the body has no code', async () => {
    stubFetch(502, undefined)
    const e = await failure(api('GET', '/stats'))
    expect(e.code).toBe('http_502')
  })

  it('turns a network failure into a friendly error', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))))
    const e = await failure(api('GET', '/apps'))
    expect(e.code).toBe('network')
    expect(errorMessage(e)).toMatch(/cannot be reached/)
  })

  it('maps known codes to plain words', () => {
    expect(errorMessage(new ApiError(403, 'csrf', 'bad token'))).toMatch(/Reload/)
    expect(errorMessage(new ApiError(403, 'forbidden', 'admin role required'))).toMatch(/admin role/)
    expect(errorMessage(new ApiError(429, 'rate_limited', ''))).toMatch(/Too many/)
  })

  it('calls the 401 handler for an ended session, not for a wrong password', async () => {
    const onUnauth = vi.fn()
    setUnauthorizedHandler(onUnauth)
    stubFetch(401, { error: { code: 'unauthenticated', message: 'sign in' } })
    await api('GET', '/apps').catch(() => {})
    expect(onUnauth).toHaveBeenCalledTimes(1)
    await api('POST', '/session/login', {}).catch(() => {})
    expect(onUnauth).toHaveBeenCalledTimes(1)
  })

  it('calls the 403 handler on a role refusal only', async () => {
    const onForbidden = vi.fn()
    setForbiddenHandler(onForbidden)
    stubFetch(403, { error: { code: 'forbidden', message: 'admin role required' } })
    await api('POST', '/apps', {}).catch(() => {})
    stubFetch(403, { error: { code: 'csrf', message: 'bad token' } })
    await api('POST', '/apps', {}).catch(() => {})
    expect(onForbidden).toHaveBeenCalledTimes(1)
  })

  it('leaves empty values out of query strings (the API refuses "" for times)', () => {
    expect(qs({ from: '', to: undefined, app: 'shop', limit: 50 })).toBe('?app=shop&limit=50')
    expect(qs({ from: '' })).toBe('')
  })
})

describe('secrets shown once', () => {
  const cacheText = (qc: QueryClient) =>
    JSON.stringify([
      qc.getQueryCache().getAll().map((q) => q.state),
      qc.getMutationCache().getAll().map((m) => m.state),
    ])

  it('a new token secret never reaches the query or mutation cache', async () => {
    const qc = new QueryClient()
    qc.setQueryData(['tokens', 'shop'], [{ id: 't1', label: 'old' }])
    stubFetch(201, { token: { id: 't2', label: 'ci' }, secret: 'oobs_live_SECRET_VALUE' })
    const r = await createToken(qc, { app: 'shop', mode: 'live', scopes: ['send'], label: 'ci' })
    expect(r.secret).toBe('oobs_live_SECRET_VALUE')
    expect(cacheText(qc)).not.toContain('SECRET_VALUE')
    expect(qc.getQueryState(['tokens', 'shop'])?.isInvalidated).toBe(true)
  })

  it('an invitation link never reaches the cache, and a path becomes a full link', async () => {
    const qc = new QueryClient()
    stubFetch(201, {
      user: { id: 'u1', email: 'new@example.org' },
      setup_path: '/admin/setup#TOKEN_VALUE',
      link_expires_at: '2026-12-23T10:00:00Z',
    })
    const r = await inviteUser(qc, { email: 'new@example.org', name: '', role: 'viewer' })
    expect(r.setup_link).toMatch(/\/admin\/setup#TOKEN_VALUE$/)
    expect(cacheText(qc)).not.toContain('TOKEN_VALUE')
  })

  it('a password link prefers the full URL the server knows', async () => {
    stubFetch(200, { path: '/admin/setup#T', link: 'https://outbox.example/admin/setup#T', expires_at: 'x' })
    expect((await passwordLink('u1')).link).toBe('https://outbox.example/admin/setup#T')
    expect(absoluteLink('/admin/setup#T', undefined, 'http://203.0.113.7:8081')).toBe('http://203.0.113.7:8081/admin/setup#T')
  })
})
