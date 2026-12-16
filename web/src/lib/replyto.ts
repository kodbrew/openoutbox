// An application's Reply-To policy (internal/policy CheckReplyTo). Domains match exactly: a subdomain is another domain.

export type ReplyToMode = 'any' | 'sender_domains' | 'domains' | 'none'

export const replyToModes: { value: ReplyToMode; label: string; hint: string }[] = [
  { value: 'sender_domains', label: 'Sender domains', hint: 'Only addresses on the domains of this application’s sender rules.' },
  { value: 'domains', label: 'Listed domains', hint: 'Only addresses on the domains you list.' },
  { value: 'none', label: 'None', hint: 'Requests with a Reply-To are refused.' },
  { value: 'any', label: 'Any address', hint: 'Any Reply-To is accepted. Not recommended.' },
]

const domainOfRule = (rule: string) => rule.slice(rule.lastIndexOf('@') + 1).toLowerCase()

/** The domains a Reply-To may use under the application's policy; null means any. */
export function replyToDomains(app: { reply_to_mode: ReplyToMode; reply_to_domains: string[] | null; sender_rules: string[] | null }): string[] | null {
  switch (app.reply_to_mode) {
    case 'any':
      return null
    case 'sender_domains':
      return [...new Set((app.sender_rules ?? []).map(domainOfRule))].sort()
    case 'domains':
      return app.reply_to_domains ?? []
    default:
      return []
  }
}

/** One sentence on what the policy allows. */
export function describeReplyTo(app: { reply_to_mode: ReplyToMode; reply_to_domains: string[] | null; sender_rules: string[] | null }): string {
  const ds = replyToDomains(app)
  switch (app.reply_to_mode) {
    case 'any':
      return 'A request may set any Reply-To address.'
    case 'none':
      return 'A request may not set a Reply-To.'
    case 'sender_domains':
      return ds && ds.length
        ? `A Reply-To must be on a sender domain: ${ds.join(', ')}.`
        : 'A Reply-To must be on a sender domain; this application has none yet, so every Reply-To is refused.'
    default:
      return `A Reply-To must be on ${ds?.join(', ')}.`
  }
}

/** Splits a typed list of domains (commas, spaces or new lines), lower case, without duplicates. */
export const parseDomains = (text: string) => [
  ...new Set(
    text
      .split(/[\s,;]+/)
      .map((d) => d.trim().toLowerCase().replace(/\.$/, ''))
      .filter(Boolean),
  ),
]
