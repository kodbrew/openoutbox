import { useEffect, useState, type FormEvent } from 'react'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound } from 'lucide-react'
import { ApiError, get, post } from '@/lib/api'
import type { AuthConfig } from '@/lib/types'
import { safeReturn } from '@/lib/utils'
import { startFresh } from '@/lib/session'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/field'
import { ErrorNote } from '@/components/ui/misc'
import { Logo } from '@/components/logo'
import { useFirstRun } from './first-run'
import { goesToFirstRun } from '@/lib/firstrun'

// Codes the OpenID Connect flow sends back as /admin/login?error=<code>.
export const ssoErrors: Record<string, string> = {
  sso_disabled: 'Single sign-on is not set up on this server.',
  sso_unavailable: 'The identity provider cannot be reached. Try again in a moment.',
  sso_expired: 'The sign-in took too long or was started in another tab. Start again.',
  sso_failed: 'Single sign-on failed. Try again, or ask an admin to check the server log.',
  sso_email_unverified: 'The identity provider did not send a verified email address.',
  sso_not_invited: 'You have no account here yet. Ask an admin to invite you.',
  sso_conflict: 'This email is linked to another single sign-on account.',
  sso_link_refused: 'This account signs in with a password. Use the form below.',
  account_disabled: 'This account is disabled.',
}

/** A wide panel beside the form: what this service is, in one look. Decorative. */
function Specimen() {
  const rows = [
    ['delivered', 'billing', 'receipts@acme.example', 'ok'],
    ['delivered', 'auth', 'no-reply@acme.example', 'ok'],
    ['bounced', 'billing', 'receipts@acme.example', 'rose'],
    ['queued', 'news', 'news@mail.globex.example', 'neutral'],
  ] as const
  return (
    <div className="relative hidden h-full overflow-hidden border-l border-rule bg-wash lg:block" aria-hidden="true">
      <div className="absolute top-1/2 left-14 w-[470px] -translate-y-1/2">
        <div className="rounded-lg border border-rule bg-sheet shadow-[0_30px_60px_-30px_rgb(14_18_34/0.35)]">
          <div className="flex items-center justify-between border-b border-rule px-5 py-3">
            <span className="text-[13px] font-semibold">Last hour</span>
            <span className="font-mono text-[11.5px] text-muted">SES quota 3.1% used</span>
          </div>
          <div className="flex h-24 items-end gap-1 px-5 pt-4 pb-3">
            {[18, 26, 22, 34, 41, 38, 52, 47, 61, 44, 58, 66, 49, 57, 71, 63, 55, 68, 74, 62].map((h, i) => (
              <div key={i} className="flex-1 rounded-sm bg-accent/70" style={{ height: `${h}%` }} />
            ))}
          </div>
          <div className="divide-y divide-rule border-t border-rule font-mono text-[11.5px]">
            {rows.map(([s, app, from, tone], i) => (
              <div key={i} className="flex items-center gap-3 px-5 py-2 text-ink-2">
                <span
                  className={
                    tone === 'ok' ? 'w-16 text-ok' : tone === 'rose' ? 'w-16 text-rose' : 'w-16 text-muted'
                  }
                >
                  {s}
                </span>
                <span className="w-14 text-muted">{app}</span>
                <span className="truncate">{from}</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  )
}

export function LoginPage() {
  const search = useSearch({ from: '/login' })
  const navigate = useNavigate()
  const qc = useQueryClient()
  const cfg = useQuery({ queryKey: ['auth-config'], queryFn: () => get<AuthConfig>('/auth/config') })
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(
    search.error ? (ssoErrors[search.error] ?? ssoErrors.sso_failed) : null,
  )
  const ret = safeReturn(search.return)
  // A server without any user shows the first-run screen instead (or its timed-out note).
  const firstRun = useFirstRun()
  const toFirstRun = goesToFirstRun(firstRun.data?.state, firstRun.error)
  useEffect(() => {
    if (toFirstRun) navigate({ to: '/first-run', replace: true })
  }, [toFirstRun, navigate])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await post('/session/login', { email, password })
      startFresh(qc)
      navigate({ to: ret })
    } catch (err) {
      setError(
        err instanceof ApiError && err.status === 429
          ? 'Too many attempts. Wait a few minutes and try again.'
          : err instanceof ApiError && err.status === 401
            ? 'Email or password is incorrect.'
            : err instanceof ApiError && err.code === 'forbidden'
              ? 'Password sign-in is turned off on this server.'
              : String((err as Error).message),
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="grid grid-cols-1 min-h-dvh lg:grid-cols-[minmax(420px,1fr)_1.1fr]">
      <div className="flex flex-col px-6 py-8 sm:px-12">
        <Logo suffix="admin" />
        <main className="my-auto w-full max-w-sm py-12">
          <h1 className="text-[26px] leading-tight font-semibold tracking-[-0.015em]">Sign in</h1>
          <p className="mt-2 text-[14px] text-muted">Manage applications, domains, keys and sending for this OpenOutbox.</p>
          <div className="mt-8 space-y-4">
            {error && <ErrorNote error={error} />}
            {cfg.isError && <ErrorNote error={cfg.error} />}
            {cfg.data?.oidc && (
              <Button asChild variant={cfg.data.local ? 'secondary' : 'primary'} className="h-auto min-h-9 w-full justify-center py-1.5 text-center whitespace-normal touch:h-auto touch:min-h-10">
                <a href={`/admin/auth/oidc/start?return=${encodeURIComponent('/admin' + ret)}`}>
                  <KeyRound /> {cfg.data.oidc_label || 'Single sign-on'}
                </a>
              </Button>
            )}
            {cfg.data?.oidc && cfg.data.local && (
              <div className="flex items-center gap-3 text-xs text-muted">
                <span className="h-px flex-1 bg-rule" /> or <span className="h-px flex-1 bg-rule" />
              </div>
            )}
            {cfg.data?.local && (
              <form onSubmit={submit} className="space-y-4">
                <Field label="Email">
                  {(id) => (
                    <Input id={id} type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} />
                  )}
                </Field>
                <Field label="Password">
                  {(id) => (
                    <Input
                      id={id}
                      type="password"
                      autoComplete="current-password"
                      required
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                    />
                  )}
                </Field>
                <Button type="submit" variant="primary" loading={busy} className="w-full justify-center">
                  Sign in
                </Button>
                <p className="text-[12.5px] text-muted">Forgot your password? Ask an admin for a new password link.</p>
              </form>
            )}
          </div>
        </main>
        <p className="text-xs text-muted">OpenOutbox · self-hosted mail on Amazon SES</p>
      </div>
      <Specimen />
    </div>
  )
}

export function SetupPage() {
  // The token is in the URL fragment, which browsers never send to the server. Read it once and drop it from the
  // address bar and history.
  const [token] = useState(() => {
    const tok = decodeURIComponent(window.location.hash.replace(/^#/, ''))
    if (tok) window.history.replaceState(null, '', window.location.pathname)
    return tok
  })
  const navigate = useNavigate()
  const qc = useQueryClient()
  const info = useQuery({
    queryKey: ['setup-peek'],
    queryFn: () => post<{ email: string; name: string; purpose: 'setup' | 'reset' }>('/session/setup/peek', { token }),
    enabled: token !== '',
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
  })
  const [pw, setPw] = useState('')
  const [pw2, setPw2] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (pw !== pw2) {
      setError('The two passwords differ.')
      return
    }
    setBusy(true)
    setError(null)
    try {
      await post('/session/setup', { token, password: pw })
      startFresh(qc) // also drops the setup-peek answer
      navigate({ to: '/' })
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="grid grid-cols-1 min-h-dvh place-items-center px-6 py-10">
      <main className="w-full max-w-sm">
        <Logo suffix="admin" />
        {info.isError || token === '' ? (
          <div className="mt-10">
            <h1 className="text-xl font-semibold">This link does not work</h1>
            <p className="mt-2 text-[14px] text-muted">
              It is invalid, was used already, or has expired (links last 7 days). Ask an admin for a new one.
            </p>
          </div>
        ) : (
          <form onSubmit={submit} className="mt-10 space-y-4">
            <div>
              <h1 className="text-xl font-semibold">{info.data?.purpose === 'reset' ? 'Choose a new password' : 'Set your password'}</h1>
              <p className="mt-1.5 text-[14px] text-muted">For {info.data?.email ?? '…'}</p>
            </div>
            <ErrorNote error={error} />
            <Field label="Password" hint="At least 12 characters.">
              {(id) => (
                <Input
                  id={id}
                  type="password"
                  autoComplete="new-password"
                  minLength={12}
                  maxLength={256}
                  required
                  value={pw}
                  onChange={(e) => setPw(e.target.value)}
                />
              )}
            </Field>
            <Field label="Repeat the password">
              {(id) => (
                <Input id={id} type="password" autoComplete="new-password" required value={pw2} onChange={(e) => setPw2(e.target.value)} />
              )}
            </Field>
            <Button type="submit" variant="primary" loading={busy} className="w-full justify-center" disabled={!info.data}>
              Save and sign in
            </Button>
          </form>
        )}
      </main>
    </div>
  )
}
