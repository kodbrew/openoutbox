// Sender rules as the server reads them (internal/policy ParseRule): local@domain, *@domain, or prefix*@domain.

export type RuleKind = 'address' | 'domain' | 'prefix'

export interface Overlap {
  /** The application with the rule. */
  app: string
  rule: string
  /** The reserved address the rule matches. */
  address: string
  /** The application the address is reserved for. */
  owner: string
}

export function ruleKind(rule: string): RuleKind {
  const local = rule.slice(0, rule.lastIndexOf('@'))
  if (local === '*') return 'domain'
  return local.endsWith('*') ? 'prefix' : 'address'
}

/** A short explanation of what a rule allows. */
export function describeRule(rule: string): string {
  const domain = rule.slice(rule.lastIndexOf('@') + 1)
  switch (ruleKind(rule)) {
    case 'domain':
      return `Any address at ${domain}`
    case 'prefix':
      return `Addresses at ${domain} that start with ${rule.slice(0, rule.lastIndexOf('@') - 1)}`
    default:
      return 'This address only'
  }
}

const domainRe = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/

/** Why rule cannot be a sender rule, or '' when it can (the server has the last word). */
export function ruleError(rule: string): string {
  const r = rule.trim().toLowerCase()
  const at = r.lastIndexOf('@')
  if (at <= 0) return 'A rule is local@domain, *@domain or prefix*@domain.'
  const local = r.slice(0, at)
  if (!domainRe.test(r.slice(at + 1))) return 'The domain is not valid.'
  if (!local.includes('*')) return ''
  if (local.indexOf('*') !== local.length - 1) return 'A * may only end the local part, as in noreply-*@example.com.'
  const prefix = local.slice(0, -1)
  if (prefix === '') return ''
  if (prefix.length > 63) return 'The prefix is too long.'
  if (!/^[a-z0-9][a-z0-9._+-]*$/.test(prefix) || prefix.includes('..'))
    return 'A prefix starts with a letter or digit and uses letters, digits and . _ + - only.'
  return ''
}

/** The overlaps where a rule of app matches another application's reserved address (the rule does not cover it). */
export const shadowedRules = (app: string, overlaps: Overlap[] | null | undefined) => (overlaps ?? []).filter((o) => o.app === app)

/** The overlaps where another application's rule matches one of app's reserved addresses. */
export const reservedOverlaps = (app: string, overlaps: Overlap[] | null | undefined) => (overlaps ?? []).filter((o) => o.owner === app)
