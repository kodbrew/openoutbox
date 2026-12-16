import { describe, expect, it } from 'vitest'
import { purposeAdvice, rulesOn } from '@/lib/purpose'
import type { App } from '@/lib/types'

const app = (slug: string, rules: string[], rp: Record<string, number[]> = {}) =>
  ({ slug, sender_rules: rules, rule_priorities: rp }) as unknown as App

describe('domain purpose guidance', () => {
  const apps = [app('shop', ['*@acme.example', 'news-*@acme.example'], { 'news-*@acme.example': [3] }), app('blog', ['hi@other.example'])]

  it('finds the rules on a domain with their priorities', () => {
    expect(rulesOn('acme.example', apps)).toEqual([
      { app: 'shop', rule: '*@acme.example', priorities: [1, 2, 3] },
      { app: 'shop', rule: 'news-*@acme.example', priorities: [3] },
    ])
  })

  it('asks for a subdomain and bulk-only rules for marketing on a main domain', () => {
    const a = purposeAdvice('acme.example', 'marketing', rulesOn('acme.example', apps))
    expect(a[0].title).toBe('Send marketing from a subdomain')
    expect(a[0].text).toContain('news.acme.example')
    expect(a[1].text).toContain('*@acme.example (shop)')
    expect(a[1].text).toContain('critical and transactional priority')
    expect(a.map((x) => x.text).join(' ')).not.toContain('news-*@acme.example (shop)')
  })

  it('is content with a marketing subdomain whose rules are bulk only', () => {
    const a = purposeAdvice('news.acme.example', 'marketing', [{ app: 'shop', rule: '*@news.acme.example', priorities: [3] }])
    expect(a).toHaveLength(1)
    expect(a[0].tone).toBe('ok')
  })

  it('flags bulk rules on a transactional domain, and warns on a mixed one', () => {
    expect(purposeAdvice('acme.example', 'transactional', rulesOn('acme.example', apps))[0].tone).toBe('amber')
    expect(purposeAdvice('acme.example', 'transactional', [{ app: 'shop', rule: 'a@acme.example', priorities: [1, 2] }])[0].tone).toBe('ok')
    expect(purposeAdvice('acme.example', 'mixed', [])[0].text).toContain('news.acme.example')
    expect(purposeAdvice('acme.example', '', [])[0].title).toBe('What does this domain send?')
  })
})
