import type { Page, Route } from '@playwright/test'
import * as f from './fixtures'

/**
 * What the API answers. long: the longest values; empty: nothing yet; error: every list and detail is refused with a
 * long message; loading: no answer comes, so the placeholders stay; ordinary: "long" with values of the usual length.
 */
export type Scenario = 'long' | 'empty' | 'error' | 'loading' | 'ordinary'

export interface MockOptions {
  scenario: Scenario
  role?: 'admin' | 'viewer'
  signedIn?: boolean
  /** Answers for this test only, by "METHOD /path" as written in the list below. */
  over?: Record<string, Answer>
}

export class Refusal {
  constructor(
    readonly status: number,
    readonly code: string,
    readonly message: string,
  ) {}
}
interface Req {
  /** The path's parameters, in order. */
  p: string[]
  query: URLSearchParams
}
export type Answer = (r: Req) => unknown

const notFound = new Refusal(404, 'not_found', 'not found')

// Every endpoint the panel calls. A call that is not here fails the test (see `missing`).
// "always" answers in every scenario: the pages need them before they can show anything.
const always: Record<string, (o: MockOptions) => unknown> = {
  'GET /session': (o) => (o.signedIn === false ? new Refusal(401, 'unauthenticated', 'sign in') : f.session(o.role ?? 'admin', o.scenario !== 'empty')),
  'GET /auth/config': () => f.authConfig,
}

const reads: Record<string, { long: Answer; empty: Answer }> = {
  'GET /first-run': { long: () => ({ state: 'done' }), empty: () => f.firstRun },
  'POST /session/setup/peek': { long: () => ({ email: f.LONG_ADDRESS, name: '', purpose: 'reset' }), empty: () => ({ email: 'pat@example.com', name: '', purpose: 'setup' }) },
  'GET /apps': { long: () => ({ apps: f.apps }), empty: () => ({ apps: [] }) },
  'GET /apps/:slug': { long: ({ p }) => ({ app: f.apps.find((a) => a.slug === p[0]) ?? f.apps[0] }), empty: () => notFound },
  'GET /domains': { long: () => ({ domains: f.domains }), empty: () => ({ domains: [] }) },
  'GET /domains/:domain/dns': { long: ({ p }) => f.domainDns(f.domains.find((d) => d.domain === p[0]) ?? f.domains[0]), empty: () => notFound },
  'GET /domains/:domain/rates': { long: ({ p }) => f.domainRates(p[0]), empty: ({ p }) => ({ ...f.domainRates(p[0]), sent: 0 }) },
  'GET /tokens': { long: () => ({ tokens: f.tokens }), empty: () => ({ tokens: [] }) },
  'POST /messages/search': { long: () => ({ messages: f.messages, next_cursor: 'next' }), empty: () => ({ messages: [], next_cursor: '' }) },
  'GET /messages/:id': { long: () => ({ message: f.messages[0] }), empty: () => notFound },
  'GET /reputation': { long: () => f.reputation, empty: () => ({ ...f.reputation, apps: [] }) },
  'GET /feedback/summary': { long: () => f.feedbackSummary, empty: () => ({ days: 30, domains: [] }) },
  'GET /feedback/events': { long: () => ({ events: f.feedbackEvents }), empty: () => ({ events: [] }) },
  'POST /suppressions/search': { long: () => ({ suppressions: f.suppressions, total: 123_456 }), empty: () => ({ suppressions: [], total: 0 }) },
  'GET /sending': { long: () => f.sending(), empty: () => f.sending({ state: 'normal', resume_at: null, manual_reason: '' }) },
  'GET /stats/volume': {
    long: ({ query: q }) => f.volume(q.get('from')!, q.get('to')!, q.get('bucket') as 'hour' | 'day'),
    empty: ({ query: q }) => ({ from: q.get('from'), to: q.get('to'), bucket: q.get('bucket'), rows: [] }),
  },
  'GET /settings': { long: () => ({ settings: f.settings }), empty: () => ({ settings: f.settings }) },
  'GET /users': { long: () => ({ users: f.users }), empty: () => ({ users: [f.users[0]] }) },
  'GET /audit': { long: () => ({ entries: f.audit, next_before: 1 }), empty: () => ({ entries: null, next_before: 0 }) },
}

// Changes: refused with a long message, so each dialog shows its error; a test overrides the ones it wants to pass.
const writes = [
  'POST /session/login', 'POST /session/setup', 'POST /first-run', 'POST /apps', 'PATCH /apps/:slug', 'POST /apps/:slug/rules', 'PATCH /apps/:slug/rules/:rule',
  'DELETE /apps/:slug/rules/:rule', 'POST /apps/:slug/reserved', 'DELETE /apps/:slug/reserved/:address', 'POST /apps/:slug/reputation/reset',
  'POST /apps/:slug/test-send', 'PUT /domains/:domain/status', 'PUT /domains/:domain/purpose', 'PUT /domains/:domain/mail-from',
  'POST /domains/:domain/mail-from/retry', 'POST /domains/:domain/dns/check', 'POST /tokens', 'POST /tokens/:id/revoke',
  'POST /messages/:id/content', 'POST /suppressions/remove', 'POST /sending/pause', 'POST /sending/resume', 'PATCH /settings', 'POST /users',
  'PATCH /users/:id', 'POST /users/:id/password-link',
]

const match = (pattern: string, method: string, path: string): string[] | null => {
  const [m, pat] = pattern.split(' ')
  if (m !== method) return null
  const a = pat.split('/')
  const b = path.split('/')
  if (a.length !== b.length) return null
  const p: string[] = []
  for (let i = 0; i < a.length; i++) {
    if (a[i].startsWith(':')) p.push(decodeURIComponent(b[i]))
    else if (a[i] !== b[i]) return null
  }
  return p
}

export interface Mock {
  /** Calls no entry answers. Must stay empty. */
  missing: string[]
  /** Calls not answered yet. */
  pending: () => number
  /**
   * Ends every call that got no answer, and each that still comes. Without it WebKit sends them on when the page closes,
   * to the server the panel is developed against.
   */
  close: () => Promise<void>
}

/** Answers every /admin/api call of the page in the browser; nothing reaches a server. */
export async function mockApi(page: Page, o: MockOptions): Promise<Mock> {
  const missing: string[] = []
  let pending = 0
  let closed = false
  const held: Route[] = []
  const answer = (method: string, path: string, query: URLSearchParams): unknown => {
    const find = <T,>(m: Record<string, T>) => {
      for (const k of Object.keys(m)) {
        const p = match(k, method, path)
        if (p) return { v: m[k], p }
      }
    }
    const over = find(o.over ?? {})
    if (over) return over.v({ p: over.p, query })
    const fixed = find(always)
    if (fixed) return fixed.v(o)
    const read = find(reads)
    if (read) {
      if (o.scenario === 'loading') return undefined
      if (o.scenario === 'error') return new Refusal(400, 'invalid', f.LONG_ERROR)
      return read.v[o.scenario === 'empty' ? 'empty' : 'long']({ p: read.p, query })
    }
    if (writes.some((w) => match(w, method, path))) return new Refusal(400, 'invalid', f.LONG_ERROR)
    missing.push(`${method} ${path}`)
    return new Refusal(501, 'not_mocked', 'not mocked')
  }
  await page.route(/\/admin\/(api|auth)\//, async (route: Route) => {
    if (closed) return route.abort()
    const url = new URL(route.request().url())
    const a = answer(route.request().method(), url.pathname.replace(/^\/admin\/api/, ''), url.searchParams)
    if (a === undefined) {
      held.push(route) // never answered: the page keeps its placeholders
      return
    }
    pending++
    try {
      if (a instanceof Refusal) await route.fulfill({ status: a.status, json: { error: { code: a.code, message: a.message } } })
      else await route.fulfill({ json: o.scenario === 'ordinary' ? f.ordinary(a) : a })
    } finally {
      pending--
    }
  })
  return {
    missing,
    pending: () => pending,
    close: async () => {
      closed = true
      await Promise.all(held.splice(0).map((r) => r.abort()))
    },
  }
}
