import { useEffect, useState, type ChangeEvent, type FormEvent } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Clock, Globe, RotateCcw } from 'lucide-react'
import { get, post } from '@/lib/api'
import {
  closesAtLabel,
  firstRunOutcome,
  isHostNotAllowed,
  MIN_PASSWORD,
  TIMED_OUT_MESSAGE,
  validateFirstAdmin,
  type FirstAdminErrors,
  type FirstAdminForm,
  type FirstRunStatus,
} from '@/lib/firstrun'
import { startFresh } from '@/lib/session'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/field'
import { ErrorNote, Note } from '@/components/ui/misc'
import { Logo } from '@/components/logo'

export const firstRunKey = ['first-run'] as const

/** The first-run status; the sign-in page asks it too, to send a fresh server here. */
export function useFirstRun() {
  return useQuery({
    queryKey: firstRunKey,
    queryFn: () => get<FirstRunStatus>('/first-run'),
    retry: false,
    staleTime: 0,
  })
}

/**
 * Which screen: the form, the timed-out note, "already set up" (on the way to the sign-in), the note to open the panel
 * by IP address or over https (a name over plain http), or nothing yet.
 */
export type FirstRunScreen = 'loading' | 'form' | 'timed_out' | 'done' | 'host'

export interface FirstRunViewProps {
  screen: FirstRunScreen
  closesAt?: string
  form: FirstAdminForm
  errors: FirstAdminErrors
  error?: unknown
  busy?: boolean
  onChange?: (f: FirstAdminForm) => void
  onSubmit?: (e: FormEvent) => void
}

/** The first-run screen itself, without data fetching (tests and previews render it directly). */
export function FirstRunView({ screen, closesAt, form, errors, error, busy, onChange, onSubmit }: FirstRunViewProps) {
  const set = (k: keyof FirstAdminForm) => (e: ChangeEvent<HTMLInputElement>) => onChange?.({ ...form, [k]: e.target.value })
  const until = closesAtLabel(closesAt)
  return (
    <div className="grid grid-cols-1 min-h-dvh place-items-center px-4 py-10 sm:px-6" data-first-run={screen}>
      <main className="w-full max-w-sm">
        <Logo suffix="admin" />
        {screen === 'timed_out' ? (
          <div className="mt-10 space-y-4">
            <h1 className="text-xl font-semibold">Setup timed out</h1>
            <p className="text-[14px] text-ink-2">{TIMED_OUT_MESSAGE}</p>
            <Note tone="amber" icon={<RotateCcw />}>
              The first admin can be created only in the 15 minutes after the server starts. Restart the container (in
              Portainer, or with <code className="font-mono text-[12.5px]">docker restart</code>) and open this page again.
            </Note>
          </div>
        ) : screen === 'host' ? (
          <div className="mt-10 space-y-4">
            <h1 className="text-xl font-semibold">Open the panel by its address</h1>
            <p className="text-[14px] text-ink-2">
              For the first setup, open the panel by its IP address (
              <code className="font-mono text-[12.5px]">http://&lt;ip&gt;:8081/admin/</code>) or over https.
            </p>
            <Note tone="accent" icon={<Globe />}>
              Until the first admin exists, this screen does not answer to a host name over plain http, so that another
              website cannot reach it through your browser. After setup the panel works by name as well.
            </Note>
          </div>
        ) : screen === 'done' ? (
          <div className="mt-10 space-y-3">
            <h1 className="text-xl font-semibold">Already set up</h1>
            <p className="text-[14px] text-muted">An admin exists already on this server.</p>
            <Button asChild variant="primary" className="w-full justify-center">
              <a href="/admin/login">Go to sign in</a>
            </Button>
          </div>
        ) : (
          <form onSubmit={onSubmit} noValidate className="mt-10 space-y-4" aria-busy={screen === 'loading'}>
            <div>
              <h1 className="text-xl font-semibold">Create the first admin</h1>
              <p className="mt-1.5 text-[14px] text-muted">
                This OpenOutbox has no users yet. The account you create here is an admin and signs in right away.
              </p>
            </div>
            {until && (
              <Note tone="accent" icon={<Clock />}>
                This screen is open until <strong className="font-medium text-ink">{until}</strong>, 15 minutes after the
                server started.
              </Note>
            )}
            <ErrorNote error={error} />
            <Field label="Email" error={errors.email}>
              {(id) => (
                <Input
                  id={id}
                  type="email"
                  autoComplete="username"
                  required
                  aria-invalid={errors.email ? true : undefined}
                  value={form.email}
                  onChange={set('email')}
                />
              )}
            </Field>
            <Field label="Name" hint="Optional. Shown in the audit log next to the email." error={errors.name}>
              {(id) => (
                <Input
                  id={id}
                  autoComplete="name"
                  maxLength={200}
                  aria-invalid={errors.name ? true : undefined}
                  value={form.name}
                  onChange={set('name')}
                />
              )}
            </Field>
            <Field label="Password" hint={`At least ${MIN_PASSWORD} characters.`} error={errors.password}>
              {(id) => (
                <Input
                  id={id}
                  type="password"
                  autoComplete="new-password"
                  minLength={MIN_PASSWORD}
                  maxLength={256}
                  required
                  aria-invalid={errors.password ? true : undefined}
                  value={form.password}
                  onChange={set('password')}
                />
              )}
            </Field>
            <Field label="Repeat the password" error={errors.password_confirm}>
              {(id) => (
                <Input
                  id={id}
                  type="password"
                  autoComplete="new-password"
                  required
                  aria-invalid={errors.password_confirm ? true : undefined}
                  value={form.password_confirm}
                  onChange={set('password_confirm')}
                />
              )}
            </Field>
            <Button type="submit" variant="primary" loading={busy} disabled={screen === 'loading'} className="w-full justify-center">
              Create admin and sign in
            </Button>
          </form>
        )}
      </main>
    </div>
  )
}

const empty: FirstAdminForm = { email: '', name: '', password: '', password_confirm: '' }

export function FirstRunPage() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const status = useFirstRun()
  const [form, setForm] = useState<FirstAdminForm>(empty)
  const [errors, setErrors] = useState<FirstAdminErrors>({})
  const [error, setError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [outcome, setOutcome] = useState<'timed_out' | 'done' | 'host' | null>(null)

  const state = status.data?.state
  // A server with users (or with single sign-on only) has nothing to set up: the sign-in page.
  useEffect(() => {
    if (state === 'done' || state === 'sso' || outcome === 'done') navigate({ to: '/login', search: {}, replace: true })
  }, [state, outcome, navigate])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const errs = validateFirstAdmin(form)
    setErrors(errs)
    if (Object.keys(errs).length > 0) return
    setBusy(true)
    setError(null)
    try {
      await post('/first-run', { ...form, email: form.email.trim(), name: form.name.trim() })
      startFresh(qc)
      navigate({ to: '/' })
    } catch (err) {
      const o = firstRunOutcome(err)
      if (o === 'error') setError(err)
      else setOutcome(o)
    } finally {
      setBusy(false)
    }
  }

  const screen: FirstRunScreen =
    outcome ??
    (isHostNotAllowed(status.error)
      ? 'host'
      : state === 'timed_out'
        ? 'timed_out'
        : state === 'done' || state === 'sso'
          ? 'done'
          : state === 'open'
            ? 'form'
            : 'loading')
  return (
    <FirstRunView
      screen={screen}
      closesAt={status.data?.closes_at}
      form={form}
      errors={errors}
      error={error ?? (status.isError && !isHostNotAllowed(status.error) ? status.error : null)}
      busy={busy}
      onChange={(f) => {
        setForm(f)
        if (Object.keys(errors).length > 0) setErrors(validateFirstAdmin(f))
      }}
      onSubmit={submit}
    />
  )
}
