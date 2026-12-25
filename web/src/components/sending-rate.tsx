import { useState, type FormEvent, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Info, Pencil, RotateCcw, TriangleAlert } from 'lucide-react'
import { ApiError, put } from '@/lib/api'
import { AdminOnly } from '@/lib/session'
import type { Sending, SendingLimit, SendingLimits as Limits } from '@/lib/types'
import { dateTime, number, relative } from '@/lib/format'
import { Confirm } from './confirm'
import { sendStateLabel } from './status'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field, Input } from './ui/field'
import { Badge, ErrorNote, Note, Panel, PanelHeader, Segmented } from './ui/misc'

type Kind = 'rate' | 'daily'

const texts = {
  rate: {
    title: 'Per second',
    unit: '/ s',
    env: 'OPENOUTBOX_MAX_RATE',
    dialog: 'Limit per second',
    field: 'Recipients per second',
    hint: 'From 0.1 to 10,000, for queue and relay together.',
  },
  daily: {
    title: 'Per 24 hours',
    unit: '/ 24 h',
    env: 'OPENOUTBOX_ACCOUNT_DAILY',
    dialog: 'Limit per 24 hours',
    field: 'Recipients per rolling 24 hours',
    hint: 'A whole number from 10 to 100,000,000, for queue and relay together.',
  },
}

/** Up to two decimals: a small rate may be a fraction. */
const amount = (n: number) => number(Math.round(n * 100) / 100)

/** Why the applied value is what it is, in one sentence. */
export function limitReason(kind: Kind, l: SendingLimit, sesSender: boolean): string {
  const env = texts[kind].env
  if (l.source === 'manual') {
    if (l.capped) return 'The manual value is above the SES limit, so the SES limit applies.'
    if (sesSender && l.ses === null && !l.ses_unlimited) return 'The SES limit was never read: the manual value is used as it is.'
    return 'Set by hand.'
  }
  if (!sesSender) return l.source === 'fixed' ? 'Mail is not sent through SES: a fixed rate.' : `Mail is not sent through SES: ${env} applies.`
  if (l.source === 'not_read') return 'The SES limit was never read: 1 per second until it is.'
  if (l.source === 'ses') return l.ses_unlimited ? 'SES sets no daily limit for this account.' : 'The SES limit, as it is.'
  if (kind === 'daily') return `The SES limit was never read: ${env} applies until it is.`
  if (l.ses === null) return `The SES limit was never read: ${env} is used as it is.`
  return l.capped ? `${env} is above the SES limit, so the SES limit applies.` : `Set by ${env}.`
}

/** The number a person typed, or null when it is not one that can only be read one way. */
export function parseLimit(text: string): number | null {
  const t = text.trim()
  return /^-?\d+(\.\d+)?$/.test(t) && !limitProblem(t) ? Number(t) : null
}

/** What is wrong with the way a number is written: "1,500" is 1500 to some people and 1.5 to others. Null: nothing. */
export function limitProblem(text: string): string | null {
  const t = text.trim()
  if (/^-?[\d.,]*,[\d.,]*$/.test(t) || /^[1-9]\d{0,2}(\.\d{3})+$/.test(t))
    return 'This can be read in two ways. Write 1500 for one thousand five hundred, and 1.5 for one and a half.'
  return null
}

/** What the form says about a value that can be saved but does not apply as typed; null: nothing. */
export function limitWarning(kind: Kind, l: SendingLimit, value: number | null): string | null {
  if (value === null || l.ses === null || value <= l.ses) return null
  return `SES allows this account ${amount(l.ses)} ${texts[kind].unit}. ${amount(l.ses)} applies until SES raises it; then up to ${amount(value)}.`
}

/** The most recipients one message may have. */
const MAX_RECIPIENTS = 50

/** What a daily value means for large messages, when it leaves the queue or the relay less than one of them needs; null: nothing. */
export function smallDailyWarning(s: Sending, value: number | null): string | null {
  if (value === null || value <= 0) return null
  const applied = Math.min(value, s.limits.daily.ses ?? value)
  const half = Math.floor(applied / 2)
  const relay = s.relay_enabled ? Math.min(s.relay_daily, half) : 0
  const queue = applied - relay
  const relayFits = !s.relay_enabled || relay >= MAX_RECIPIENTS || relay === s.relay_daily // a small setting is not this value's doing
  if (queue >= MAX_RECIPIENTS && relayFits) return null
  const shares = `the queue may send to ${amount(queue)} recipients${s.relay_enabled ? ` and the relay to ${amount(relay)}` : ''} in 24 hours`
  return `With this value ${shares}, so a message to more recipients than that (up to ${MAX_RECIPIENTS} are allowed) waits until the limit is raised.`
}

/** The relay's part of both limits, in one sentence. */
export const relayNote = (l: Limits) => `Up to ${amount(l.rate.relay)}/s and ${amount(l.daily.relay)}/day of this is kept for the SMTP relay.`

const save = (kind: Kind, value: number | string | null, revision: number) => put<{ limits: Limits }>(`/sending/limits/${kind}`, { value, revision })

function useSaved() {
  const qc = useQueryClient()
  return {
    /** Shows the saved limits at once; the next refresh brings the rest. */
    apply: (limits: Limits) => {
      qc.setQueryData<Sending>(['sending'], (s) => s && { ...s, limits })
      return qc.invalidateQueries({ queryKey: ['sending'] })
    },
    /** After a conflict: the current limits. */
    reload: async () => {
      await qc.refetchQueries({ queryKey: ['sending'] })
      return qc.getQueryData<Sending>(['sending'])?.limits
    },
  }
}

/** The fields of the dialog: automatic or manual, and the number. */
export function LimitFields({
  kind,
  l,
  mode,
  onMode,
  text,
  onText,
  error,
  small,
}: {
  kind: Kind
  l: SendingLimit
  mode: 'auto' | 'manual'
  onMode: (m: 'auto' | 'manual') => void
  text: string
  onText: (t: string) => void
  error?: string
  /** smallDailyWarning's sentence. */
  small?: string | null
}) {
  const t = texts[kind]
  const warning = mode === 'manual' ? limitWarning(kind, l, parseLimit(text)) : null
  return (
    <>
      <Segmented
        aria-label={t.dialog}
        value={mode}
        onChange={onMode}
        className="flex [&_button]:h-10 [&_button]:flex-1 sm:[&_button]:h-8"
        options={[
          { value: 'auto', label: 'Automatic (SES)' },
          { value: 'manual', label: 'Manual' },
        ]}
      />
      {mode === 'auto' ? (
        <p className="text-[13.5px] text-ink-2">
          {kind === 'rate' && l.setting !== null
            ? `OPENOUTBOX_MAX_RATE (${amount(l.setting)} ${t.unit}) applies, never above the SES limit.`
            : 'The SES limit applies as it is, and follows SES when it changes.'}
        </p>
      ) : (
        <>
          <Field label={t.field} hint={t.hint} error={error}>
            {(id) => (
              <Input
                id={id}
                className="h-10 text-base sm:h-9 sm:text-sm"
                inputMode="decimal"
                autoComplete="off"
                required
                aria-invalid={!!error}
                value={text}
                onChange={(e) => onText(e.target.value)}
              />
            )}
          </Field>
          {!error && warning && (
            <Note tone="amber" icon={<TriangleAlert />} title="Above the SES limit">
              {warning}
            </Note>
          )}
          {!error && small && (
            <Note tone="amber" icon={<TriangleAlert />} title="Small for large messages">
              {small}
            </Note>
          )}
        </>
      )}
    </>
  )
}

function LimitDialog({ kind, s, onClose }: { kind: Kind; s: Sending; onClose: () => void }) {
  const l = s.limits[kind]
  const { apply, reload } = useSaved()
  const [mode, setMode] = useState<'auto' | 'manual'>(l.manual === null ? 'auto' : 'manual')
  const [text, setText] = useState(l.manual === null ? '' : String(l.manual))
  // The revision the person sees: a change by someone else meanwhile is refused, not overwritten.
  const [revision, setRevision] = useState(s.limits.revision)
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState<string | null>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const unclear = mode === 'manual' ? limitProblem(text) : null
    setProblem(unclear)
    if (unclear) return
    setBusy(true)
    setErr(null)
    try {
      await apply((await save(kind, mode === 'auto' ? null : (parseLimit(text) ?? text), revision)).limits)
      toast.success('Limit saved')
      onClose()
    } catch (e) {
      setErr(e)
      if (e instanceof ApiError && e.code === 'concurrent_change') {
        const now = await reload()
        if (now) setRevision(now.revision)
      }
    } finally {
      setBusy(false)
    }
  }
  const code = err instanceof ApiError ? err.code : ''
  return (
    <Dialog
      open
      onOpenChange={(o) => !o && onClose()}
      title={texts[kind].dialog}
      description="Applies on every replica within about a second. To stop sending, use Pause all sending."
      footer={
        <>
          <Button className="h-10 sm:h-9" onClick={onClose}>
            Cancel
          </Button>
          <Button className="h-10 sm:h-9" variant="primary" type="submit" form="limit-form" loading={busy}>
            Save
          </Button>
        </>
      }
    >
      <form id="limit-form" noValidate onSubmit={submit} className="space-y-4">
        {code === 'concurrent_change' ? (
          <Note tone="amber" icon={<TriangleAlert />} title="Someone changed the limits meanwhile">
            Nothing was saved. This limit is now {l.manual === null ? 'automatic' : `${amount(l.manual)} ${texts[kind].unit}`}. Save again to replace it.
          </Note>
        ) : (
          code !== 'invalid_limit' && <ErrorNote error={err} />
        )}
        <LimitFields
          kind={kind}
          l={l}
          mode={mode}
          onMode={(m) => {
            setMode(m)
            setErr(null)
            setProblem(null)
          }}
          text={text}
          small={kind === 'daily' ? smallDailyWarning(s, parseLimit(text)) : null}
          onText={(t) => {
            setText(t)
            setErr(null)
            setProblem(null)
          }}
          error={problem ?? (code === 'invalid_limit' ? (err as ApiError).message.replace(/^./, (c) => c.toUpperCase()) + '.' : undefined)}
        />
      </form>
    </Dialog>
  )
}

function Row({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-1.5">
      <dt className="text-muted">{label}</dt>
      <dd className="min-w-0 text-right tabular">{children}</dd>
    </div>
  )
}

function LimitCard({ kind, s }: { kind: Kind; s: Sending }) {
  const l = s.limits[kind]
  const t = texts[kind]
  const { apply, reload } = useSaved()
  const [open, setOpen] = useState(false)
  // The revision the person saw when they asked for the reset; null: not asked.
  const [reset, setReset] = useState<number | null>(null)
  const unread = s.ses_sender && l.read_at === null
  return (
    <div className="space-y-3 px-4 py-4 text-[13.5px]" data-limit={kind} data-source={l.source}>
      <div>
        <h3 className="flex flex-wrap items-center gap-2 text-[13px] font-medium">
          {t.title}
          <Badge tone={l.manual === null ? 'neutral' : 'accent'}>{l.manual === null ? 'Automatic' : 'Manual'}</Badge>
        </h3>
        <p className="mt-1 tabular">
          <span className="text-[22px] font-semibold">{l.applied === null ? 'No limit' : amount(l.applied)}</span>
          {l.applied !== null && <span className="text-muted"> {t.unit}</span>}
        </p>
        <p className="mt-0.5 text-[13px] text-ink-2">{limitReason(kind, l, s.ses_sender)}</p>
      </div>
      {s.ses_sender && l.failed_at && (
        <Note tone="amber" icon={<TriangleAlert />} title={unread ? 'The SES limit could not be read' : 'The last read from SES failed'}>
          {unread ? 'Check that the AWS credentials may call ses:GetAccount.' : 'The last value read stays in use.'} Last try{' '}
          {relative(l.failed_at)}.
        </Note>
      )}
      <dl className="divide-y divide-rule border-y border-rule">
        <Row label="SES limit">{l.ses_unlimited ? 'No limit' : l.ses === null ? 'Not read' : `${amount(l.ses)} ${t.unit}`}</Row>
        <Row label="Manual value">{l.manual === null ? 'None' : `${amount(l.manual)} ${t.unit}`}</Row>
        {kind === 'rate' && l.setting !== null && (
          <Row label="OPENOUTBOX_MAX_RATE">
            {amount(l.setting)} {t.unit}
          </Row>
        )}
        {kind === 'rate' && (
          <Row label="Now">
            {amount(s.rate_now)} {t.unit}
            {s.state !== 'normal' && <span className="text-muted"> · {sendStateLabel[s.state].toLowerCase()}</span>}
          </Row>
        )}
        {s.relay_enabled && (
          <Row label="Queue / relay">
            {l.queue === null ? 'No limit' : amount(l.queue)} <span className="text-muted">/</span> {amount(l.relay)}
          </Row>
        )}
        {s.ses_sender && <Row label="Read from SES">{l.read_at ? <span title={dateTime(l.read_at)}>{relative(l.read_at)}</span> : 'Never'}</Row>}
      </dl>
      <AdminOnly>
        <div className="flex flex-wrap gap-2">
          <Button className="h-10 sm:h-9" onClick={() => setOpen(true)} aria-label={`Change the limit ${t.title.toLowerCase()}`}>
            <Pencil /> Change
          </Button>
          {l.manual !== null && (
            <Button className="h-10 sm:h-9" variant="ghost" onClick={() => setReset(s.limits.revision)}>
              <RotateCcw /> Back to automatic
            </Button>
          )}
        </div>
      </AdminOnly>
      {open && <LimitDialog kind={kind} s={s} onClose={() => setOpen(false)} />}
      <Confirm
        open={reset !== null}
        onOpenChange={(o) => !o && setReset(null)}
        title={`${t.dialog}: back to automatic?`}
        description={
          kind === 'rate' && l.setting !== null
            ? `The manual value is removed, and OPENOUTBOX_MAX_RATE (${amount(l.setting)} ${t.unit}) applies, never above the SES limit.`
            : 'The manual value is removed, and the SES limit applies.'
        }
        confirmLabel="Back to automatic"
        success="The limit is automatic again"
        onConfirm={async () => {
          try {
            await apply((await save(kind, null, reset ?? 0)).limits)
          } catch (e) {
            if (e instanceof ApiError && e.code === 'concurrent_change') {
              const now = await reload() // refused once; the page now shows the other person's value
              if (now) setReset(now.revision)
            }
            throw e
          }
        }}
      />
    </div>
  )
}

/** The two sending limits: what SES allows, what an admin set, what applies and why, and when SES was last read. */
export function SendingLimits({ s }: { s: Sending }) {
  return (
    <Panel className="lg:col-span-2">
      <PanelHeader title="Limits" description="What Amazon SES allows this account, and what OpenOutbox applies to queue and relay together." />
      <div className="grid divide-y divide-rule sm:grid-cols-2 sm:divide-x sm:divide-y-0">
        <LimitCard kind="rate" s={s} />
        <LimitCard kind="daily" s={s} />
      </div>
      {s.relay_enabled && (
        <p className="flex items-start gap-1.5 border-t border-rule px-4 py-3 text-[12.5px] text-muted">
          <Info className="mt-0.5 size-3.5 shrink-0" aria-hidden />
          {relayNote(s.limits)}
        </p>
      )}
    </Panel>
  )
}
