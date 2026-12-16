import { describe, expect, it } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { getCsrf, setCsrf } from '@/lib/api'
import { startFresh } from '@/lib/session'
import { TAGS_HINT, hiddenDetailNote } from '@/lib/messages'

describe('sign-in', () => {
  it('drops the previous user’s cache and CSRF token', () => {
    const qc = new QueryClient()
    qc.setQueryData(['session'], { user: { email: 'previous@example.org' } })
    qc.setQueryData(['apps'], [{ slug: 'acme' }])
    qc.setQueryData(['setup-peek'], { email: 'previous@example.org' })
    setCsrf('previous-token')
    startFresh(qc)
    expect(qc.getQueryCache().getAll()).toHaveLength(0)
    expect(getCsrf()).toBe('')
  })
})

describe('message detail wording', () => {
  it('tells each role where a hidden error detail is', () => {
    expect(hiddenDetailNote(true)).toContain('Error details')
    expect(hiddenDetailNote(true)).toContain('logged')
    expect(hiddenDetailNote(false)).toContain('admins see it')
  })
  it('warns that tags are visible to every panel user', () => {
    expect(TAGS_HINT).toMatch(/every panel user/i)
    expect(TAGS_HINT).toMatch(/personal data/i)
  })
})
