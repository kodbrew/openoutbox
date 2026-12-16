// A domain's purpose (what it sends, as an admin says it) and the guidance the panel gives from it. The purpose changes
// nothing in sending; the advice points at the settings that keep transactional and marketing reputations apart: a
// subdomain of its own for marketing, and sender rules limited to the right priorities (rule priorities).

import { priorityLabel } from './format'
import { rulePriorities } from './priorities'
import type { App, DomainPurpose } from './types'

export const purposes: { value: DomainPurpose; label: string; hint: string }[] = [
  { value: 'transactional', label: 'Transactional', hint: 'Receipts, password resets, notifications people expect.' },
  { value: 'marketing', label: 'Marketing', hint: 'Newsletters, announcements, campaigns.' },
  { value: 'mixed', label: 'Mixed', hint: 'Both from the same domain.' },
  { value: '', label: 'Not set', hint: 'No guidance.' },
]

export const purposeLabel = (p: DomainPurpose | undefined) => purposes.find((x) => x.value === (p ?? ''))?.label ?? 'Not set'

export interface DomainRule {
  app: string
  rule: string
  priorities: number[]
}

/** Every sender rule on domain, with its application and the priorities it allows. */
export function rulesOn(domain: string, apps: App[]): DomainRule[] {
  const out: DomainRule[] = []
  for (const a of apps)
    for (const r of a.sender_rules ?? [])
      if (r.slice(r.lastIndexOf('@') + 1).toLowerCase() === domain) out.push({ app: a.slug, rule: r, priorities: rulePriorities(a, r) })
  return out
}

/** A domain of two labels (example.com) is most likely the organisation's main domain. */
export const looksLikeMainDomain = (domain: string) => domain.split('.').length === 2

export interface Advice {
  tone: 'accent' | 'amber' | 'ok'
  title: string
  text: string
}

const list = (rs: DomainRule[]) => rs.map((r) => `${r.rule} (${r.app})`).join(', ')

/** What the panel suggests for a domain with this purpose and these rules, the main point first. */
export function purposeAdvice(domain: string, purpose: DomainPurpose | undefined, rules: DomainRule[]): Advice[] {
  const sub = `news.${looksLikeMainDomain(domain) ? domain : domain.split('.').slice(1).join('.') || domain}`
  switch (purpose) {
    case 'transactional': {
      const out: Advice[] = [
        {
          tone: 'ok',
          title: 'Transactional mail',
          text: 'Keep newsletters off this domain, so complaints about them cannot hold up receipts and password resets.',
        },
      ]
      const bulk = rules.filter((r) => r.priorities.includes(3))
      if (bulk.length)
        out.unshift({
          tone: 'amber',
          title: 'Rules here allow bulk mail',
          text: `${list(bulk)} may send with the bulk priority. Limit them to critical and transactional.`,
        })
      return out
    }
    case 'marketing': {
      const out: Advice[] = []
      if (looksLikeMainDomain(domain))
        out.push({
          tone: 'amber',
          title: 'Send marketing from a subdomain',
          text: `Use a subdomain of its own, like ${sub}: complaints about campaigns then stay off ${domain}, whose reputation your other mail shares.`,
        })
      const other = rules.filter((r) => r.priorities.some((p) => p !== 3))
      if (other.length)
        out.push({
          tone: 'amber',
          title: 'Rules here allow more than bulk',
          text: `${list(other)} may send with ${[...new Set(other.flatMap((r) => r.priorities.filter((p) => p !== 3)))]
            .sort()
            .map((p) => priorityLabel[p].toLowerCase())
            .join(' and ')} priority. Limit them to bulk, so campaigns queue behind transactional mail.`,
        })
      out.push({
        tone: out.length ? 'accent' : 'ok',
        title: 'Marketing mail',
        text: 'Send it with the bulk priority and a List-Unsubscribe header; mailbox providers expect a one-click unsubscribe.',
      })
      return out
    }
    case 'mixed':
      return [
        {
          tone: 'amber',
          title: 'Two kinds of mail share one reputation',
          text: `A poor campaign from ${domain} can delay its password resets. Move marketing to a subdomain like ${sub}, set its purpose to marketing and limit its rules to bulk.`,
        },
      ]
  }
  return [
    {
      tone: 'accent',
      title: 'What does this domain send?',
      text: 'Set its purpose, and this page points out what keeps transactional and marketing mail apart.',
    },
  ]
}
