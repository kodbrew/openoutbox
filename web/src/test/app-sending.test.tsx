import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { ReplyToView, SendingDefaultsView } from '@/components/app-sending'
import { defaultFromWarning, ruleMatches } from '@/lib/senders'
import { describeReplyTo, parseDomains, replyToDomains, replyToModes } from '@/lib/replyto'
import type { App } from '@/lib/types'

const app = (over: Partial<App> = {}): App => ({
  slug: 'acme',
  name: 'Acme',
  max_priority: 2,
  default_priority: 2,
  weight: 1,
  hourly_limit: 1000,
  daily_limit: 10000,
  acts_for: [],
  default_from: '',
  default_from_name: '',
  reply_to_mode: 'sender_domains',
  reply_to_domains: [],
  sender_zones: [],
  sender_rules: ['noreply-*@acme.example', 'billing@acme.example'],
  reserved_addresses: [],
  reputation_paused: false,
  reputation_reason: '',
  reputation_paused_at: null,
  created_at: '2026-01-01T00:00:00Z',
  overlaps: [],
  ...over,
})

describe('sending defaults', () => {
  it('matches addresses against the three rule forms', () => {
    expect(ruleMatches('noreply-*@acme.example', 'noreply-orders@acme.example')).toBe(true)
    expect(ruleMatches('noreply-*@acme.example', 'noreply@acme.example')).toBe(false)
    expect(ruleMatches('*@acme.example', 'x@acme.example')).toBe(true)
    expect(ruleMatches('*@acme.example', 'x@sub.acme.example')).toBe(false)
    expect(ruleMatches('billing@acme.example', 'Billing@acme.example')).toBe(true)
  })

  it('shows none when there is no default', () => {
    const html = renderToStaticMarkup(<SendingDefaultsView app={app()} />)
    expect(html).toContain('Every request must name its From address')
    expect(html).not.toContain('data-default-from-warning')
  })

  it('shows the default address and name', () => {
    const html = renderToStaticMarkup(<SendingDefaultsView app={app({ default_from: 'noreply-hello@acme.example', default_from_name: 'Acme Destek' })} />)
    expect(html).toContain('noreply-hello@acme.example')
    expect(html).toContain('Acme Destek')
    expect(html).toContain('Used when a request has no From address')
  })

  it('warns when no rule allows the default any more, or another application reserved it', () => {
    expect(defaultFromWarning(app({ default_from: 'hello@acme.example' }))).toContain('No sender rule allows')
    const reserved = app({
      default_from: 'noreply-login@acme.example',
      overlaps: [{ app: 'acme', rule: 'noreply-*@acme.example', address: 'noreply-login@acme.example', owner: 'sso' }],
    })
    expect(defaultFromWarning(reserved)).toContain('reserved for another application')
    expect(renderToStaticMarkup(<SendingDefaultsView app={reserved} />)).toContain('data-default-from-warning')
    expect(defaultFromWarning(app({ default_from: 'billing@acme.example' }))).toBe('')
  })

  it('flags the default From the server says is no longer allowed, with the error code', () => {
    const gone = app({ default_from: 'billing@acme.example', default_from_issue: 'sender_not_allowed' })
    expect(defaultFromWarning(gone)).toContain('default_from_not_allowed')
    const html = renderToStaticMarkup(<SendingDefaultsView app={gone} />)
    expect(html).toContain('The default From is no longer allowed')
    expect(html).toContain('Add a sender rule for it, or change the default.')
    expect(defaultFromWarning(app({ default_from: 'x@acme.example', default_from_issue: 'sender_reserved' }))).toContain('reserved')
    // The server's "allowed" wins over the local reading.
    expect(defaultFromWarning(app({ default_from: 'hello@elsewhere.example', default_from_issue: '' }))).toBe('')
  })
})

describe('Reply-To policy', () => {
  it('describes each mode and the domains it allows', () => {
    expect(replyToDomains(app())).toEqual(['acme.example'])
    expect(describeReplyTo(app())).toBe('A Reply-To must be on a sender domain: acme.example.')
    expect(describeReplyTo(app({ sender_rules: [] }))).toContain('every Reply-To is refused')
    expect(describeReplyTo(app({ reply_to_mode: 'domains', reply_to_domains: ['help.example'] }))).toBe('A Reply-To must be on help.example.')
    expect(describeReplyTo(app({ reply_to_mode: 'none' }))).toBe('A request may not set a Reply-To.')
    expect(replyToDomains(app({ reply_to_mode: 'any' }))).toBeNull()
    expect(replyToModes.map((m) => m.value)).toEqual(['sender_domains', 'domains', 'none', 'any'])
  })

  it('warns on an application that accepts any Reply-To and offers a stricter mode', () => {
    const html = renderToStaticMarkup(<ReplyToView app={app({ reply_to_mode: 'any' })} onChange={() => {}} />)
    expect(html).toContain('Any Reply-To address is accepted')
    expect(html).toContain('Choose a stricter mode')
    expect(html).toContain('data-reply-to-mode="any"')
    expect(html).not.toContain('reply_to_not_allowed')
  })

  it('shows no warning on a stricter mode, and the error code', () => {
    const html = renderToStaticMarkup(<ReplyToView app={app()} />)
    expect(html).not.toContain('Any Reply-To address is accepted')
    expect(html).toContain('reply_to_not_allowed')
    expect(html).toContain('acme.example')
  })

  it('reads a typed list of domains', () => {
    expect(parseDomains(' Help.Example.\nhelp.example, desk.example;x.example ')).toEqual(['help.example', 'desk.example', 'x.example'])
    expect(parseDomains('')).toEqual([])
  })
})
