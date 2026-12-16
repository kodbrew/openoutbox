import { useState, type FormEvent } from 'react'
import { Link } from '@tanstack/react-router'
import { CircleCheck, Clock, Send, ShieldAlert } from 'lucide-react'
import { ApiError, errorMessage, post, seg } from '@/lib/api'
import type { App } from '@/lib/types'
import { priorityLabel } from '@/lib/format'
import { implicitPriority } from '@/lib/priorities'
import { suggestFrom, TEST_SEND_LIMIT, type TestSendResult } from '@/lib/testsend'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field, Input } from './ui/field'
import { Select } from './ui/select'
import { ErrorNote, Mono, Note } from './ui/misc'

type Outcome = { kind: 'sent'; r: TestSendResult } | { kind: 'refused' | 'limited'; e: ApiError } | { kind: 'error'; e: unknown }

/**
 * Sends a test email (admins): from one of an application's addresses to an address typed here, through the
 * application's sender rules, priority limits, limits and the queue. apps are the applications to choose from (one:
 * fixed); domain narrows the suggested From to it.
 */
export function TestSendDialog({
  apps,
  domain,
  open,
  onOpenChange,
}: {
  apps: App[]
  domain?: string
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const init = (slug = apps[0]?.slug ?? '') => {
    const a = apps.find((x) => x.slug === slug)
    return { app: slug, from: a ? suggestFrom(a, domain) : '', to: '', priority: '0' }
  }
  const [f, setF] = useState(() => init())
  const [busy, setBusy] = useState(false)
  const [out, setOut] = useState<Outcome | null>(null)
  const app = apps.find((x) => x.slug === f.app)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setOut(null)
    try {
      const r = await post<TestSendResult>(`/apps/${seg(f.app)}/test-send`, {
        from: f.from.trim(),
        to: f.to.trim(),
        priority: Number(f.priority),
      })
      setOut({ kind: 'sent', r })
    } catch (e) {
      if (e instanceof ApiError && e.status === 429) setOut({ kind: 'limited', e })
      else if (e instanceof ApiError && e.status === 422) setOut({ kind: 'refused', e })
      else setOut({ kind: 'error', e })
    } finally {
      setBusy(false)
    }
  }
  const priorityOptions = [
    { value: '0', label: app ? `Application default (${priorityLabel[implicitPriority(app)]})` : 'Application default' },
    ...[1, 2, 3].map((p) => ({ value: String(p), label: `${p} · ${priorityLabel[p]}` })),
  ]
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (o) setF(init())
        onOpenChange(o)
      }}
      onClose={() => setOut(null)}
      title="Send a test email"
      description={
        <>
          A real message, through this application&apos;s sender rules, limits and queue. Audited; at most {TEST_SEND_LIMIT} per
          admin per hour.
        </>
      }
      footer={
        out?.kind === 'sent' ? (
          <>
            <Button onClick={() => setOut(null)}>Send another</Button>
            <Button variant="primary" onClick={() => onOpenChange(false)}>
              Done
            </Button>
          </>
        ) : (
          <>
            <Button onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button variant="primary" type="submit" form="test-send-form" loading={busy} disabled={!app || out?.kind === 'limited'}>
              <Send /> Send test
            </Button>
          </>
        )
      }
    >
      {out?.kind === 'sent' ? (
        <Note tone="ok" icon={<CircleCheck />} title="Test email queued" className="mb-1" >
          <span data-test-send-result="sent">
            From <Mono className="text-ink">{out.r.from}</Mono> with the {priorityLabel[out.r.priority]?.toLowerCase()} priority, status{' '}
            <Mono>{out.r.status}</Mono>. It leaves with the next send cycle.{' '}
            <Link to="/messages/$id" params={{ id: out.r.message_id }} className="text-accent hover:underline">
              Follow the message →
            </Link>
          </span>
        </Note>
      ) : (
        <form id="test-send-form" onSubmit={submit} className="space-y-4">
          {out?.kind === 'limited' && (
            <Note tone="amber" icon={<Clock />} title="Test email limit reached">
              <span data-test-send-result="limited">{errorMessage(out.e)}.</span>
            </Note>
          )}
          {out?.kind === 'refused' && (
            <Note tone="rose" icon={<ShieldAlert />} title="The rules refused this message">
              <span data-test-send-result="refused">
                {errorMessage(out.e)}. <Mono className="text-[12px]">{out.e.code}</Mono>
              </span>
            </Note>
          )}
          {out?.kind === 'error' && <ErrorNote error={out.e} />}
          {apps.length > 1 && (
            <Field label="Application" hint="Its rules and limits apply.">
              {(id) => (
                <Select
                  id={id}
                  value={f.app}
                  onChange={(slug) => setF({ ...init(slug), to: f.to })}
                  options={apps.map((a) => ({ value: a.slug, label: a.name || a.slug }))}
                />
              )}
            </Field>
          )}
          {apps.length === 0 && <ErrorNote error="No application has a sender rule for this domain yet." />}
          <Field label="From" hint="An address this application's sender rules allow. Empty: its default From.">
            {(id) => (
              <Input
                id={id}
                value={f.from}
                onChange={(e) => setF((x) => ({ ...x, from: e.target.value }))}
                placeholder={app?.default_from || 'noreply@example.com'}
                className="font-mono"
              />
            )}
          </Field>
          <Field label="To" hint="One address. The message really goes there.">
            {(id) => (
              <Input
                id={id}
                type="email"
                required
                autoFocus
                value={f.to}
                onChange={(e) => setF((x) => ({ ...x, to: e.target.value }))}
                placeholder="you@example.com"
                className="font-mono"
              />
            )}
          </Field>
          <Field label="Priority" hint="Lowered to the application's highest priority, as for its own mail.">
            {(id) => <Select id={id} value={f.priority} onChange={(v) => setF((x) => ({ ...x, priority: v }))} options={priorityOptions} />}
          </Field>
        </form>
      )}
    </Dialog>
  )
}
