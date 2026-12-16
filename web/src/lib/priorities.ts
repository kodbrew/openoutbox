// Per-rule priority limits, as the server applies them (internal/policy CheckPriority): the most specific sender rule
// matching the From address decides (an exact address, then the longest prefix, then *@domain), against the priority the
// message gets after the application's highest priority lowered it. Over SMTP the client cannot choose a priority: a
// submission uses the default priority, the relay too (both lowered to the highest one).

import { priorityLabel } from './format'
import type { App } from './types'

export const PRIORITIES = [1, 2, 3] as const

/** The priorities a rule allows; every priority when the server sent none for it. */
export function rulePriorities(app: Pick<App, 'rule_priorities'>, rule: string): number[] {
  const p = app.rule_priorities?.[rule]
  return p && p.length ? [...p].sort() : [...PRIORITIES]
}

export const allPriorities = (p: number[]) => PRIORITIES.every((x) => p.includes(x))

/** "Transactional and bulk", "Bulk only", "Any priority". */
export function describePriorities(p: number[]): string {
  if (allPriorities(p)) return 'Any priority'
  const names = [...p].sort().map((x) => priorityLabel[x]?.toLowerCase() ?? String(x))
  if (names.length === 1) return `${names[0].charAt(0).toUpperCase()}${names[0].slice(1)} only`
  const s = names.slice(0, -1).join(', ') + ' and ' + names[names.length - 1]
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/** The priority a message gets when it names none, and every SMTP message: the default, lowered to the highest. */
export const implicitPriority = (app: Pick<App, 'default_priority' | 'max_priority'>) => Math.max(app.default_priority, app.max_priority)

/** What the panel should say about a choice of priorities for one of app's rules: problems first. */
export function priorityNotes(app: Pick<App, 'default_priority' | 'max_priority'>, p: number[]): { tone: 'rose' | 'amber'; text: string }[] {
  const out: { tone: 'rose' | 'amber'; text: string }[] = []
  if (p.length === 0) return [{ tone: 'rose', text: 'Allow at least one priority.' }]
  const reachable: number[] = PRIORITIES.filter((x) => x >= app.max_priority)
  if (!p.some((x) => reachable.includes(x))) {
    out.push({
      tone: 'rose',
      text: `No message from these addresses can be sent: the application's highest priority is ${priorityLabel[app.max_priority]?.toLowerCase()}, so a higher one is lowered to it.`,
    })
    return out
  }
  const implicit = implicitPriority(app)
  if (!p.includes(implicit)) {
    out.push({
      tone: 'amber',
      text: `Requests that name no priority, and every SMTP message, are ${priorityLabel[implicit]?.toLowerCase()} for this application: from these addresses they are refused.`,
    })
  }
  return out
}
