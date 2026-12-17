// Admin API client. Every request but GET carries the session's CSRF token in X-CSRF-Token (searches too: they are
// POSTs so an address searched for stays out of URLs). Bodies are JSON. Errors come back as ApiError with the
// server's code ({"error": {"code", "message"}}).

import type { QueryFunctionContext } from '@tanstack/react-query'

export const API_BASE = '/admin/api'

export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
  }
}

let csrfToken = ''
export function setCsrf(t: string) {
  csrfToken = t
}
export function getCsrf() {
  return csrfToken
}

type Listener = (e: ApiError) => void
let onUnauthorized: Listener | null = null
let onForbidden: Listener | null = null

/** Called when a request finds the session gone (401): the app sends the user to the sign-in page. */
export function setUnauthorizedHandler(fn: Listener | null) {
  onUnauthorized = fn
}
/** Called on a role refusal (403 forbidden): the app reloads the session, whose role may have changed. */
export function setForbiddenHandler(fn: Listener | null) {
  onForbidden = fn
}

export type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'

// The public routes answer 401 for a wrong password; that is not an expired session.
const publicPaths = ['/session/login', '/session/setup', '/session/setup/peek', '/auth/config', '/first-run']

export interface RequestOptions {
  /** The panel makes this request by itself (a poll): the server does not count it as activity for the idle timeout. */
  background?: boolean
}

export async function api<T = unknown>(method: Method, path: string, body?: unknown, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (method !== 'GET' && csrfToken) headers['X-CSRF-Token'] = csrfToken
  if (opts.background) headers['X-OO-Background'] = '1'
  let res: Response
  try {
    res = await fetch(API_BASE + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      credentials: 'same-origin',
      cache: 'no-store',
    })
  } catch {
    throw new ApiError(0, 'network', 'The server cannot be reached. Check your connection and try again.')
  }
  const text = await res.text()
  let data: unknown = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    const e = (data as { error?: { code?: string; message?: string } } | null)?.error
    const err = new ApiError(res.status, e?.code ?? 'http_' + res.status, e?.message ?? (res.statusText || 'Request failed'))
    if (res.status === 401 && !publicPaths.includes(path)) onUnauthorized?.(err)
    if (res.status === 403 && err.code === 'forbidden') onForbidden?.(err)
    throw err
  }
  return data as T
}

export const get = <T,>(p: string, opts?: RequestOptions) => api<T>('GET', p, undefined, opts)

/**
 * A query function for a query that refreshes itself (refetchInterval): its first load is the user's, its refetches
 * are background requests, so an open but unattended tab still reaches the idle timeout.
 */
export const polled =
  <T,>(path: string | (() => string)) =>
  ({ client, queryKey }: QueryFunctionContext) =>
    get<T>(typeof path === 'string' ? path : path(), { background: client.getQueryState(queryKey)?.data !== undefined })
export const post = <T,>(p: string, b?: unknown) => api<T>('POST', p, b ?? {})
export const put = <T,>(p: string, b?: unknown) => api<T>('PUT', p, b ?? {})
export const patch = <T,>(p: string, b?: unknown) => api<T>('PATCH', p, b ?? {})
export const del = <T,>(p: string) => api<T>('DELETE', p)

/** A query string from the set values only (an empty value is left out: the API refuses "" for times). */
export function qs(params: Record<string, string | number | undefined | null>) {
  const u = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') u.set(k, String(v))
  const s = u.toString()
  return s ? '?' + s : ''
}

/** What to tell the user about an error, in plain words. */
export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'network':
        return e.message
      case 'unauthenticated':
      case 'account_changed':
        return 'Your session has ended. Sign in again.'
      case 'forbidden':
        return 'This needs the admin role. Ask an admin if you need it changed.'
      case 'csrf':
        return 'The page is out of date. Reload it and try again.'
      case 'rate_limited':
        return 'Too many attempts. Wait a few minutes and try again.'
      case 'concurrent_change':
        return 'Someone changed this at the same time. Try again.'
      case 'internal':
        return 'The server had a problem. Try again; if it keeps failing, check the server logs.'
    }
    if (e.status >= 500 && !e.message) return 'The server had a problem. Try again.'
    return e.message.charAt(0).toUpperCase() + e.message.slice(1)
  }
  return e instanceof Error ? e.message : String(e)
}

/** Paths take user values (slugs, rules, addresses, domains): encode each segment. */
export const seg = (s: string) => encodeURIComponent(s)
