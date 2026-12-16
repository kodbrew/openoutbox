import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { suggestFrom } from '@/lib/testsend'
import { RulePriorityBadge } from '@/components/rule-priorities'
import { PurposeAdvice } from '@/components/domain-purpose'
import type { App, Domain } from '@/lib/types'

const app = (over: Partial<App> = {}): App =>
  ({
    slug: 'acme',
    name: 'Acme',
    max_priority: 2,
    default_priority: 2,
    sender_rules: ['*@acme.example', 'news-*@news.acme.example', 'billing@acme.example'],
    rule_priorities: {},
    default_from: '',
    ...over,
  }) as App

describe('test send', () => {
  it('suggests an address the rules allow, on the domain when given', () => {
    expect(suggestFrom(app())).toBe('billing@acme.example')
    expect(suggestFrom(app({ default_from: 'hello@acme.example' }))).toBe('hello@acme.example')
    expect(suggestFrom(app({ default_from: 'hello@acme.example', default_from_issue: 'sender_not_allowed' }))).toBe('billing@acme.example')
    expect(suggestFrom(app(), 'news.acme.example')).toBe('news-test@news.acme.example')
    expect(suggestFrom(app({ sender_rules: ['*@acme.example'] }), 'acme.example')).toBe('noreply@acme.example')
    expect(suggestFrom(app(), 'other.example')).toBe('')
  })
})

describe('rule priorities and purpose in the panel', () => {
  it('stays quiet for a rule that allows every priority and names a limit', () => {
    expect(renderToStaticMarkup(<RulePriorityBadge app={app()} rule="*@acme.example" />)).toContain('any priority')
    const html = renderToStaticMarkup(<RulePriorityBadge app={app({ rule_priorities: { '*@acme.example': [1, 2] } })} rule="*@acme.example" />)
    expect(html).toContain('Critical and transactional')
    expect(html).toContain('data-rule-priorities="1,2"')
  })

  it('flags a limit that leaves out the default priority', () => {
    const html = renderToStaticMarkup(<RulePriorityBadge app={app({ rule_priorities: { '*@acme.example': [3] } })} rule="*@acme.example" />)
    expect(html).toContain('Bulk only')
    expect(html).toContain('are refused')
  })

  it('gives purpose advice from the rules on the domain', () => {
    const d = { domain: 'acme.example', purpose: 'marketing' } as Domain
    const html = renderToStaticMarkup(<PurposeAdvice d={d} apps={[app()]} />)
    expect(html).toContain('Send marketing from a subdomain')
    expect(html).toContain('data-purpose-advice="marketing"')
  })
})
