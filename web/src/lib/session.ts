import { createContext, createElement, useContext, type ReactNode } from 'react'
import { useQuery, type QueryClient } from '@tanstack/react-query'
import { get, setCsrf } from './api'
import type { Role, Session } from './types'

export const sessionKey = ['session'] as const

/**
 * After a sign-in (password or setup link): drop everything cached for whoever used this tab before, and their CSRF
 * token. The new session loads on the next render.
 */
export function startFresh(qc: QueryClient) {
  qc.clear()
  setCsrf('')
}

/**
 * Where to send a user whose session just ended (a 401 on `here`, a path inside the panel): back through the identity
 * provider when that session was a single sign-on one (they end 12 hours after sign-in), else null (the sign-in page).
 */
export function ssoReturnUrl(ended: Session | undefined, here: string): string | null {
  if (!ended?.oidc || ended.session?.method !== 'oidc' || here.startsWith('/login') || here.startsWith('/setup') || here.startsWith('/first-run'))
    return null
  return `/admin/auth/oidc/start?return=${encodeURIComponent('/admin' + here)}`
}

/** The signed-in user and the CSRF token. Its error (401) means: not signed in. */
export function useSession() {
  return useQuery({
    queryKey: sessionKey,
    queryFn: async () => {
      const s = await get<Session>('/session')
      setCsrf(s.csrf_token)
      return s
    },
    retry: false,
    staleTime: 60_000,
  })
}

export const SessionContext = createContext<Session | null>(null)

export function useMe(): Session {
  const s = useContext(SessionContext)
  if (!s) throw new Error('session context missing')
  return s
}

/** The role, or viewer when there is no session (the safe default). */
export function useRole(): Role {
  return useContext(SessionContext)?.user.role ?? 'viewer'
}

export function isAdmin(role: Role) {
  return role === 'admin'
}

export function useIsAdmin() {
  return isAdmin(useRole())
}

/**
 * Renders its children for admins only. Viewers get `fallback` (nothing by default): admin-only actions are hidden,
 * not shown and refused. The server checks the role again on every request.
 */
export function AdminOnly({ children, fallback = null }: { children: ReactNode; fallback?: ReactNode }) {
  return useIsAdmin() ? children : fallback
}

/** A provider for tests and previews. */
export function WithSession({ session, children }: { session: Session | null; children: ReactNode }) {
  return createElement(SessionContext.Provider, { value: session }, children)
}
