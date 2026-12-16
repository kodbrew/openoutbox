import { afterEach, describe, expect, it, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { get, polled } from '@/lib/api'
import { ssoReturnUrl } from '@/lib/session'
import type { Session } from '@/lib/types'

function stubFetch() {
  const headers: Record<string, string>[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (_url: string, init: RequestInit) => {
      headers.push(init.headers as Record<string, string>)
      return new Response('{"state":"running"}', { status: 200, headers: { 'Content-Type': 'application/json' } })
    }),
  )
  return headers
}

afterEach(() => vi.unstubAllGlobals())

describe('background requests', () => {
  it('marks a background GET and leaves a normal one unmarked', async () => {
    const h = stubFetch()
    await get('/sending')
    await get('/sending', { background: true })
    expect(h[0]['X-OO-Background']).toBeUndefined()
    expect(h[1]['X-OO-Background']).toBe('1')
  })

  it('a polled query loads as the user, then refetches in the background', async () => {
    const h = stubFetch()
    const qc = new QueryClient()
    const opts = { queryKey: ['sending'], queryFn: polled<unknown>('/sending'), staleTime: 0 }
    await qc.fetchQuery(opts)
    await qc.fetchQuery(opts)
    expect(h.map((x) => x['X-OO-Background'])).toEqual([undefined, '1'])
  })
})

describe('single sign-on session end', () => {
  const session = (method: 'password' | 'oidc', oidc = true) =>
    ({ oidc, session: { method, expires_at: '', max_expires_at: '' } }) as unknown as Session

  it('sends an ended SSO session back through the identity provider, to the same page', () => {
    expect(ssoReturnUrl(session('oidc'), '/messages?status=failed')).toBe(
      '/admin/auth/oidc/start?return=' + encodeURIComponent('/admin/messages?status=failed'),
    )
  })
  it('sends a password session, or none, to the sign-in page', () => {
    expect(ssoReturnUrl(session('password'), '/apps')).toBeNull()
    expect(ssoReturnUrl(undefined, '/apps')).toBeNull()
    expect(ssoReturnUrl(session('oidc', false), '/apps')).toBeNull()
    expect(ssoReturnUrl(session('oidc'), '/login')).toBeNull()
  })
})
