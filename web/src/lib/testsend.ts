// The admin's test send (POST /apps/{slug}/test-send): a real message through the application's rules and the queue,
// audited, at most five per admin per hour.

import type { App } from './types'

export interface TestSendResult {
  message_id: string
  status: string
  priority: number
  from: string
}

/** The test sends an admin may make per hour (the server counts them in the audit log, across replicas). */
export const TEST_SEND_LIMIT = 5

/**
 * A From address of app to suggest for a test, on domain when given: the default From, an exact rule, then an address
 * a prefix or domain rule allows. '' when the application has no rule there.
 */
export function suggestFrom(app: App, domain?: string): string {
  const on = (r: string) => !domain || r.slice(r.lastIndexOf('@') + 1).toLowerCase() === domain
  const rules = (app.sender_rules ?? []).filter(on)
  if (app.default_from && on(app.default_from) && !app.default_from_issue) return app.default_from
  const exact = rules.find((r) => !r.includes('*'))
  if (exact) return exact
  const prefix = rules.find((r) => !r.startsWith('*@'))
  if (prefix) return prefix.replace('*@', 'test@')
  const whole = rules.find((r) => r.startsWith('*@'))
  return whole ? whole.replace('*@', 'noreply@') : ''
}
