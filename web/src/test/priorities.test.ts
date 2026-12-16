import { describe, expect, it } from 'vitest'
import { describePriorities, implicitPriority, priorityNotes, rulePriorities } from '@/lib/priorities'

const app = { default_priority: 2, max_priority: 2, rule_priorities: { '*@a.example': [1, 2, 3], 'news-*@a.example': [3] } }

describe('rule priorities', () => {
  it('reads a rule, every priority when the server sent none', () => {
    expect(rulePriorities(app, 'news-*@a.example')).toEqual([3])
    expect(rulePriorities(app, 'x@a.example')).toEqual([1, 2, 3])
  })

  it('describes a choice in words', () => {
    expect(describePriorities([1, 2, 3])).toBe('Any priority')
    expect(describePriorities([3])).toBe('Bulk only')
    expect(describePriorities([3, 2])).toBe('Transactional and bulk')
    expect(describePriorities([1, 3])).toBe('Critical and bulk')
  })

  it('warns when the default priority is not allowed, and refuses a rule that can never send', () => {
    expect(implicitPriority({ default_priority: 3, max_priority: 2 })).toBe(3)
    expect(priorityNotes(app, [2, 3])).toEqual([])
    expect(priorityNotes(app, [3])[0]).toMatchObject({ tone: 'amber' })
    expect(priorityNotes(app, [3])[0].text).toContain('transactional')
    expect(priorityNotes(app, [1])[0]).toMatchObject({ tone: 'rose' })
    expect(priorityNotes(app, [])[0].text).toContain('at least one')
  })
})
