import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { SubjectCell, SubjectHeader, messagesIntro } from '@/components/subject'
import { WithSession } from '@/lib/session'
import type { Role, Session } from '@/lib/types'

const session = (role: Role): Session => ({
  user: { id: 'u', email: `${role}@example.org`, name: '', role, sso: false, has_password: true, disabled_at: null,
    last_login_at: null, created_at: '2026-01-01T00:00:00Z' },
  csrf_token: 'c',
  local_auth: true,
  oidc: false,
})

const row = (role: Role, m: { subject_preview?: string; addresses_reduced: boolean }) =>
  renderToStaticMarkup(
    <WithSession session={session(role)}>
      <table>
        <thead>
          <tr>
            <SubjectHeader />
          </tr>
        </thead>
        <tbody>
          <tr>
            <SubjectCell m={m} link={(text) => <a href="/m">{text}</a>} />
          </tr>
        </tbody>
      </table>
    </WithSession>,
  )

describe('message list subject preview', () => {
  it('shows admins the column and the preview', () => {
    const html = row('admin', { subject_preview: 'Your order #48213 has shipped', addresses_reduced: false })
    expect(html).toMatch(/<th[ >]/)
    expect(html).toContain('Subject')
    expect(html).toContain('data-subject')
    expect(html).toContain('Your order #48213 has shipped')
  })

  it('marks a preview cut at 40 characters', () => {
    const cut = 'Your return #22201 was received and is b'
    expect(row('admin', { subject_preview: cut, addresses_reduced: false })).toContain(cut + '…')
  })

  it('marks a subject cleared with the addresses', () => {
    expect(row('admin', { subject_preview: '', addresses_reduced: true })).toContain('<a href="/m">Subject cleared</a>')
  })

  it('has words for a message without a subject: they are its title in a card, and its link', () => {
    expect(row('admin', { subject_preview: '', addresses_reduced: false })).toContain('<a href="/m">No subject</a>')
  })

  it('shows viewers no column at all (they get no field)', () => {
    const html = row('viewer', { addresses_reduced: false })
    expect(html).not.toMatch(/<th[ >]/)
    expect(html).not.toMatch(/<td[ >]/)
    expect(html).not.toContain('Subject')
  })

  it('does not render a preview for a viewer even if one were sent', () => {
    expect(row('viewer', { subject_preview: 'leaked', addresses_reduced: false })).not.toContain('leaked')
  })

  it('says what is listed for each role', () => {
    expect(messagesIntro(true)).toMatch(/audit log/)
    expect(messagesIntro(false)).toMatch(/Subjects, addresses and bodies are not listed/)
  })
})
