import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { OverlapNote } from '@/components/sender-overlaps'
import { describeRule, reservedOverlaps, ruleError, ruleKind, shadowedRules, type Overlap } from '@/lib/senders'

describe('sender rules', () => {
  it('tells the three forms apart', () => {
    expect(ruleKind('no-reply@acme.example')).toBe('address')
    expect(ruleKind('*@acme.example')).toBe('domain')
    expect(ruleKind('noreply-*@acme.example')).toBe('prefix')
    expect(describeRule('noreply-*@acme.example')).toBe('Addresses at acme.example that start with noreply-')
    expect(describeRule('*@acme.example')).toBe('Any address at acme.example')
    expect(describeRule('billing@acme.example')).toBe('This address only')
  })

  it('accepts the forms the server accepts', () => {
    for (const r of ['no-reply@acme.example', '*@acme.example', 'noreply-*@acme.example', 'News*@Acme.example', 'a.b_c+d-*@acme.example'])
      expect(ruleError(r)).toBe('')
  })

  it('refuses a star elsewhere, unsafe prefixes and bad domains', () => {
    expect(ruleError('no*reply@acme.example')).toContain('may only end the local part')
    expect(ruleError('**@acme.example')).toContain('may only end')
    expect(ruleError('-x*@acme.example')).toContain('starts with a letter or digit')
    expect(ruleError('a..b*@acme.example')).toContain('starts with a letter or digit')
    expect(ruleError('a/b*@acme.example')).toContain('starts with a letter or digit')
    expect(ruleError('x*@acme')).toContain('domain')
    expect(ruleError('acme.example')).toContain('local@domain')
    expect(ruleError('a'.repeat(64) + '*@acme.example')).toContain('too long')
  })
})

const overlaps: Overlap[] = [
  { app: 'beta', rule: 'noreply-*@acme.example', address: 'noreply-login@acme.example', owner: 'acme' },
  { app: 'acme', rule: '*@example.org', address: 'noreply@example.org', owner: 'sso' },
]

describe('reserved address overlaps', () => {
  it('splits them by side', () => {
    expect(shadowedRules('beta', overlaps)).toEqual([overlaps[0]])
    expect(reservedOverlaps('acme', overlaps)).toEqual([overlaps[0]])
    expect(shadowedRules('acme', overlaps)).toEqual([overlaps[1]])
    expect(reservedOverlaps('beta', null)).toEqual([])
  })

  it('says a rule cannot send from another application’s reserved address', () => {
    const html = renderToStaticMarkup(<OverlapNote overlaps={shadowedRules('beta', overlaps)} side="rules" />)
    expect(html).toContain('Reserved for other applications')
    expect(html).toContain('noreply-login@acme.example')
    expect(html).toContain('this application')
  })

  it('tells the owner its reserved address is still its own', () => {
    const html = renderToStaticMarkup(<OverlapNote overlaps={reservedOverlaps('acme', overlaps)} side="reserved" />)
    expect(html).toContain('Also matched by other applications')
    expect(html).toContain('it still sends only')
  })

  it('renders nothing without overlaps', () => {
    expect(renderToStaticMarkup(<OverlapNote overlaps={[]} side="rules" />)).toBe('')
  })
})
