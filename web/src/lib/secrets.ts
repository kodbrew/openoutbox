// Calls whose answer carries a secret shown once: a token's secret, an invitation's setup link, a password link.
//
// They are plain calls, never React Query queries or mutations: the query cache and the mutation cache both keep
// results in memory (and devtools show them). The caller holds the secret in component state and drops it when its
// dialog closes. Only the lists the secret belongs to are invalidated; their refetch carries no secret.

import type { QueryClient } from '@tanstack/react-query'
import { post, seg } from './api'
import type { Role, Token, User } from './types'

export interface NewToken {
  app: string
  mode: 'live' | 'test'
  scopes: string[]
  label: string
}

export async function createToken(qc: QueryClient, body: NewToken): Promise<{ token: Token; secret: string }> {
  const r = await post<{ token: Token; secret: string }>('/tokens', body)
  void qc.invalidateQueries({ queryKey: ['tokens'] })
  return r
}

// The server answers a password link as a path (/admin/setup#<token>), plus the full URL when the panel's public URL
// is configured. Without it, the link is this page's own origin plus the path: the panel needs no configured origin.
export function absoluteLink(path: string, link?: string, origin = globalThis.location?.origin ?? ''): string {
  return link || origin + path
}

export async function inviteUser(
  qc: QueryClient,
  body: { email: string; name: string; role: Role },
): Promise<{ user: User; setup_link?: string; link_expires_at?: string }> {
  const r = await post<{ user: User; setup_path?: string; setup_link?: string; link_expires_at?: string }>('/users', body)
  void qc.invalidateQueries({ queryKey: ['users'] })
  return {
    user: r.user,
    setup_link: r.setup_path ? absoluteLink(r.setup_path, r.setup_link) : undefined,
    link_expires_at: r.link_expires_at,
  }
}

export async function passwordLink(id: string): Promise<{ link: string; expires_at: string }> {
  const r = await post<{ path: string; link?: string; expires_at: string }>(`/users/${seg(id)}/password-link`)
  return { link: absoluteLink(r.path, r.link), expires_at: r.expires_at }
}
