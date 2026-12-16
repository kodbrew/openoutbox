import { describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { AuthConfig } from '@/lib/types'
import type { FirstRunStatus } from '@/lib/firstrun'

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => () => {},
  useSearch: () => ({}),
}))

const { LoginPage } = await import('@/routes/auth')
const { firstRunKey } = await import('@/routes/first-run')

function render(cfg: AuthConfig, status: FirstRunStatus) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } })
  qc.setQueryData(['auth-config'], cfg)
  qc.setQueryData(firstRunKey, status)
  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <LoginPage />
    </QueryClientProvider>,
  )
}

describe('sign-in page on an SSO-only server without users', () => {
  it('shows the single sign-on button and no password form', () => {
    const html = render({ local: false, oidc: true, oidc_label: 'Company SSO' }, { state: 'sso' })
    expect(html).toContain('Company SSO')
    expect(html).toContain('href="/admin/auth/oidc/start?return=')
    expect(html).not.toContain('<form')
  })
})
