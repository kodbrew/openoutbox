import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { AdminOnly, WithSession, useRole } from '@/lib/session'
import type { Role, Session } from '@/lib/types'

const session = (role: Role): Session => ({
  user: {
    id: 'u1',
    email: `${role}@example.org`,
    name: '',
    role,
    sso: false,
    has_password: true,
    disabled_at: null,
    last_login_at: null,
    created_at: '2026-01-01T00:00:00Z',
  },
  csrf_token: 'c',
  local_auth: true,
  oidc: false,
})

function ShowRole() {
  return <span>role:{useRole()}</span>
}

const page = (s: Session | null) =>
  renderToStaticMarkup(
    <WithSession session={s}>
      <ShowRole />
      <AdminOnly>
        <button>Revoke token</button>
      </AdminOnly>
      <AdminOnly fallback={<span>read only</span>}>
        <button>Pause sending</button>
      </AdminOnly>
    </WithSession>,
  )

describe('role gating', () => {
  it('shows admin actions to admins', () => {
    const html = page(session('admin'))
    expect(html).toContain('Revoke token')
    expect(html).toContain('Pause sending')
    expect(html).not.toContain('read only')
  })

  it('hides admin actions from viewers and shows the fallback', () => {
    const html = page(session('viewer'))
    expect(html).not.toContain('Revoke token')
    expect(html).not.toContain('Pause sending')
    expect(html).toContain('read only')
  })

  it('treats a missing session as a viewer', () => {
    const html = page(null)
    expect(html).toContain('role:viewer')
    expect(html).not.toContain('Revoke token')
  })
})
