import type { ReactNode } from 'react'
import { Info, TriangleAlert } from 'lucide-react'
import type { Sending, SendingLimit } from '@/lib/types'
import { dateTime, number, relative } from '@/lib/format'
import { sendStateLabel } from './status'
import { Note, Panel, PanelHeader } from './ui/misc'

type Kind = 'rate' | 'daily'

const texts = {
  rate: { title: 'Per second', unit: '/ s', env: 'OPENOUTBOX_MAX_RATE' },
  daily: { title: 'Per 24 hours', unit: '/ 24 h', env: 'OPENOUTBOX_ACCOUNT_DAILY' },
}

/** Up to two decimals: a small rate may be a fraction. */
const amount = (n: number) => number(Math.round(n * 100) / 100)

/** Why the applied value is what it is, in one sentence. */
export function limitReason(kind: Kind, l: SendingLimit, sesSender: boolean): string {
  const env = texts[kind].env
  if (!sesSender) return l.source === 'fixed' ? 'Mail is not sent through SES: a fixed rate.' : `Mail is not sent through SES: ${env} applies.`
  if (l.source === 'not_read') return 'The SES limit was never read: 1 per second until it is.'
  if (l.source === 'ses') return l.ses_unlimited ? 'SES sets no daily limit for this account.' : 'The SES limit, as it is.'
  if (kind === 'daily') return `The SES limit was never read: ${env} applies until it is.`
  if (l.ses === null) return `The SES limit was never read: ${env} is used as it is.`
  return l.capped ? `${env} is above the SES limit, so the SES limit applies.` : `Set by ${env}.`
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
  const unread = s.ses_sender && l.read_at === null
  return (
    <div className="space-y-3 px-4 py-4 text-[13.5px]" data-limit={kind} data-source={l.source}>
      <div>
        <h3 className="text-[13px] font-medium">{t.title}</h3>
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
        {kind === 'rate' && l.setting !== null && (
          <Row label="Environment setting">
            {amount(l.setting)} {t.unit}
          </Row>
        )}
        {kind === 'rate' && (
          <Row label="Now">
            {s.state === 'normal' ? (
              `${amount(s.rate_now)} ${t.unit}`
            ) : (
              <>
                {amount(s.rate_now)} {t.unit} <span className="text-muted">· {sendStateLabel[s.state].toLowerCase()}</span>
              </>
            )}
          </Row>
        )}
        {s.relay_enabled && (
          <Row label="Queue and relay share it">
            {l.queue === null ? 'No limit' : amount(l.queue)} <span className="text-muted">and</span> {amount(l.relay)}
          </Row>
        )}
        {s.ses_sender && <Row label="Read from SES">{l.read_at ? <span title={dateTime(l.read_at)}>{relative(l.read_at)}</span> : 'Never'}</Row>}
      </dl>
    </div>
  )
}

/** The two sending limits: what SES allows, what applies, why, and when SES was last read. */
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
          The relay gets OPENOUTBOX_RELAY_RATE and OPENOUTBOX_RELAY_DAILY, at most half of each limit.
        </p>
      )}
    </Panel>
  )
}
