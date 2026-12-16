import { useQuery } from '@tanstack/react-query'
import { get, polled, seg } from './api'
import type { App, Domain, Reputation, Sending, Token } from './types'

export const useApps = () => useQuery({ queryKey: ['apps'], queryFn: () => get<{ apps: App[] }>('/apps').then((r) => r.apps) })

export const useApp = (slug: string) =>
  useQuery({ queryKey: ['apps', slug], queryFn: () => get<{ app: App }>(`/apps/${seg(slug)}`).then((r) => r.app) })

export const useDomains = () =>
  useQuery({ queryKey: ['domains'], queryFn: () => get<{ domains: Domain[] }>('/domains').then((r) => r.domains) })

export const useTokens = (app?: string) =>
  useQuery({
    queryKey: ['tokens', app ?? ''],
    queryFn: () => get<{ tokens: Token[] }>('/tokens' + (app ? `?app=${encodeURIComponent(app)}` : '')).then((r) => r.tokens),
  })

export const useReputation = () => useQuery({ queryKey: ['reputation'], queryFn: polled<Reputation>('/reputation'), refetchInterval: 60_000 })

export const useSending = () => useQuery({ queryKey: ['sending'], queryFn: polled<Sending>('/sending'), refetchInterval: 30_000 })

/** The domain part of a sender rule or address (`*@acme.example` → `acme.example`). */
export const domainOf = (rule: string) => rule.slice(rule.lastIndexOf('@') + 1).toLowerCase()
