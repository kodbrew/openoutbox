import { useMemo, useState } from 'react'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { Gauge, OctagonPause, Play } from 'lucide-react'
import { polled, post, qs } from '@/lib/api'
import { AdminOnly } from '@/lib/session'
import { useApps, useSending } from '@/lib/queries'
import type { Volume } from '@/lib/types'
import { dateTime, number, percent, relative } from '@/lib/format'
import { toRFC3339 } from '@/lib/time'
import { PageHeader } from '@/components/shell'
import { Table, Td, Th, Tr } from '@/components/table'
import { SendStateBadge, sendStateLabel } from '@/components/status'
import { UsageBar } from '@/components/meter'
import { VolumeChart, bucketize, groups } from '@/components/volume-chart'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Field, Textarea } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { ErrorNote, Note, Panel, PanelHeader, Segmented, Skeleton } from '@/components/ui/misc'

const ranges = {
  '24h': { label: 'Last 24 hours', hours: 24, bucket: 'hour' },
  '7d': { label: 'Last 7 days', hours: 24 * 7, bucket: 'hour' },
  '30d': { label: 'Last 30 days', hours: 24 * 30, bucket: 'day' },
  '90d': { label: 'Last 90 days', hours: 24 * 90, bucket: 'day' },
} as const
type Range = keyof typeof ranges

const stateText: Record<string, string> = {
  normal: 'Mail goes out at the full rate.',
  warmup: 'Sending again after a pause, at a rate that rises step by step.',
  paused: 'SES throttled the account; sending waits and then warms up again by itself.',
  paused_quota: 'The 24-hour SES quota is used up; sending resumes as the window frees up.',
  manual: 'An admin stopped all sending, queue and relay, on every replica.',
}

function SendingState() {
  const q = useSending()
  const qc = useQueryClient()
  const [op, setOp] = useState<'pause' | 'resume' | null>(null)
  const [reason, setReason] = useState('')
  const s = q.data
  return (
    <Panel>
      <PanelHeader
        title="Sending"
        actions={
          s && (
            <AdminOnly>
              {s.state === 'manual' ? (
                <Button variant="primary" onClick={() => setOp('resume')}>
                  <Play /> Resume sending
                </Button>
              ) : (
                <Button variant="dangerOutline" onClick={() => setOp('pause')}>
                  <OctagonPause /> Pause all sending
                </Button>
              )}
            </AdminOnly>
          )
        }
      />
      {q.isError ? (
        <div className="p-4">
          <ErrorNote error={q.error} />
        </div>
      ) : !s ? (
        <div className="p-4">
          <Skeleton className="h-20" />
        </div>
      ) : (
        <div className="space-y-3 px-4 py-4">
          <div className="flex flex-wrap items-center gap-3">
            <SendStateBadge state={s.state} />
            <span className="text-[13.5px] text-ink-2">{stateText[s.state]}</span>
          </div>
          {s.state === 'manual' && (
            <Note tone="rose" icon={<OctagonPause />} title={`Paused ${relative(s.changed_at)}`}>
              {s.manual_reason || 'No reason given.'}
            </Note>
          )}
          <dl className="grid grid-cols-2 gap-4 text-[13.5px] sm:grid-cols-4">
            <div>
              <dt className="text-xs text-muted">Rate now</dt>
              <dd className="tabular">
                {number(Math.round(s.max_rate * s.rate_factor * 10) / 10)} / s <span className="text-muted">of {number(s.max_rate)}</span>
              </dd>
            </div>
            <div>
              <dt className="text-xs text-muted">Since</dt>
              <dd>{dateTime(s.changed_at)}</dd>
            </div>
            {s.resume_at && (
              <div>
                <dt className="text-xs text-muted">Resumes</dt>
                <dd>{relative(s.resume_at)}</dd>
              </div>
            )}
            {s.state === 'warmup' && s.warm_start && (
              <div>
                <dt className="text-xs text-muted">Warm-up started</dt>
                <dd>{relative(s.warm_start)}</dd>
              </div>
            )}
          </dl>
        </div>
      )}
      <Confirm
        open={!!op}
        onOpenChange={(o) => {
          if (!o) {
            setOp(null)
            setReason('')
          }
        }}
        title={op === 'pause' ? 'Pause all sending?' : 'Resume sending?'}
        description={
          op === 'pause'
            ? 'Queued mail waits and the SMTP relay refuses new mail, on every replica, until someone resumes. Applications can still queue mail.'
            : 'Sending starts again with a warm-up: the rate rises step by step.'
        }
        confirmLabel={op === 'pause' ? 'Pause sending' : 'Resume sending'}
        danger={op === 'pause'}
        disabled={!reason.trim()}
        success={op === 'pause' ? 'Sending paused' : 'Sending resumed'}
        onConfirm={async () => {
          await post(`/sending/${op}`, { reason: reason.trim() })
          await qc.invalidateQueries({ queryKey: ['sending'] })
          setReason('')
        }}
      >
        <Field label="Reason" hint="Shown to other operators and kept in the audit log. Up to 200 characters, no personal data.">
          {(id) => <Textarea id={id} required maxLength={200} value={reason} onChange={(e) => setReason(e.target.value)} />}
        </Field>
        {s && op && <p className="text-[13px] text-muted">Now: {sendStateLabel[s.state]}</p>}
      </Confirm>
    </Panel>
  )
}

function Quota() {
  const q = useSending()
  const s = q.data
  return (
    <Panel>
      <PanelHeader
        title="SES quota, rolling 24 hours"
        description={
          s
            ? s.quota.from_ses
              ? `Read from SES ${relative(s.quota.read_at)}.`
              : 'Not read from SES yet: the configured fallback is used.'
            : undefined
        }
      />
      {!s ? (
        <div className="p-4">
          <Skeleton className="h-28" />
        </div>
      ) : (
        <div className="space-y-4 px-4 py-4 text-[13.5px]">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <span className="text-muted">Account quota</span>
            <span className="text-[18px] font-semibold tabular">{number(s.quota.account_daily)}</span>
          </div>
          {(
            [
              ['API and SMTP submission', s.quota.app_sent_24h, s.quota.app_daily, s.quota.app_window_frees_at],
              ['SMTP relay', s.quota.relay_sent_24h, s.quota.relay_daily, s.quota.relay_window_frees_at],
            ] as const
          ).map(([label, used, of, frees]) => (
            <div key={label}>
              <div className="mb-1 flex flex-wrap items-baseline justify-between gap-2">
                <span>{label}</span>
                <span className="tabular text-ink-2">
                  {number(used)} <span className="text-muted">of {number(of)} · {percent(of > 0 ? used / of : 0)}</span>
                </span>
              </div>
              <UsageBar used={used} of={of} label={`${label}: ${number(used)} of ${number(of)}`} />
              {frees && used >= of && <p className="mt-1 text-[12.5px] text-amber">Frees up {relative(frees)}</p>}
            </div>
          ))}
          <p className="text-[12.5px] text-muted">
            The relay has a fixed daily share of {number(s.quota.relay_daily)} recipients (OPENOUTBOX_RELAY_DAILY). API and SMTP
            submission get the account quota less that share and a {percent(s.quota.margin)} safety margin.
          </p>
        </div>
      )}
    </Panel>
  )
}

function VolumePanel() {
  const apps = useApps()
  const [range, setRange] = useState<Range>('24h')
  const [app, setApp] = useState('')
  const [bucket, setBucket] = useState<'hour' | 'day' | ''>('')
  const r = ranges[range]
  const b = bucket || r.bucket
  // The window ends at the next full bucket, so the newest bucket is included.
  const [to, from] = useMemo(() => {
    const now = Date.now()
    const step = b === 'hour' ? 3600_000 : 86400_000
    const end = Math.ceil(now / step) * step
    return [new Date(end), new Date(end - r.hours * 3600_000)]
  }, [range, b, r.hours])
  const q = useQuery({
    queryKey: ['volume', range, app, b],
    queryFn: polled<Volume>(() => '/stats/volume' + qs({ from: toRFC3339(from), to: toRFC3339(to), bucket: b, app })),
    placeholderData: keepPreviousData,
    refetchInterval: 60_000,
  })
  const totals = useMemo(() => {
    const t = { delivered: 0, inflight: 0, held: 0, problem: 0, all: 0 }
    for (const x of q.data ? bucketize(q.data) : []) {
      for (const g of groups) t[g.key] += x.parts[g.key]
      t.all += x.total
    }
    return t
  }, [q.data])
  const byApp = useMemo(() => {
    const m = new Map<string, { messages: number; recipients: number; problem: number }>()
    for (const row of q.data?.rows ?? []) {
      const e = m.get(row.app) ?? { messages: 0, recipients: 0, problem: 0 }
      e.messages += row.messages
      e.recipients += row.recipients
      if (row.status === 'bounced' || row.status === 'complained' || row.status === 'failed') e.problem += row.messages
      m.set(row.app, e)
    }
    return [...m.entries()].sort((a, b) => b[1].messages - a[1].messages)
  }, [q.data])
  return (
    <Panel className="lg:col-span-2">
      <PanelHeader
        title="Volume"
        description="Messages created, by outcome."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <div className="w-40 max-sm:grow sm:touch:w-48">
              <Select
                aria-label="Application"
                size="sm"
                value={app}
                onChange={setApp}
                options={[{ value: '', label: 'All applications' }, ...(apps.data ?? []).map((a) => ({ value: a.slug, label: a.name || a.slug }))]}
              />
            </div>
            <div className="w-36 max-sm:grow sm:touch:w-44">
              <Select
                aria-label="Time range"
                size="sm"
                value={range}
                onChange={(v) => {
                  setRange(v)
                  if (ranges[v].hours > 24 * 7) setBucket('')
                }}
                options={Object.entries(ranges).map(([k, v]) => ({ value: k as Range, label: v.label }))}
              />
            </div>
            <Segmented
              aria-label="Bucket size"
              value={b}
              onChange={(v) => setBucket(v)}
              options={
                r.hours > 24 * 7
                  ? [{ value: 'day', label: 'Day' }]
                  : [
                      { value: 'hour', label: 'Hour' },
                      { value: 'day', label: 'Day' },
                    ]
              }
            />
          </div>
        }
      />
      <div className="px-4 pt-3 pb-4">
        {q.isError ? (
          <ErrorNote error={q.error} />
        ) : !q.data ? (
          <Skeleton className="h-[250px]" />
        ) : (
          <>
            <dl className="mb-4 grid grid-cols-2 gap-3 sm:grid-cols-5">
              <div>
                <dt className="text-xs text-muted">Messages</dt>
                <dd className="text-[18px] font-semibold tabular">{number(totals.all)}</dd>
              </div>
              {groups.map((g) => (
                <div key={g.key}>
                  <dt className="flex items-center gap-1.5 text-xs text-muted">
                    <span className="size-2 rounded-sm" style={{ background: g.color }} aria-hidden />
                    {g.label}
                  </dt>
                  <dd className="text-[15px] tabular">
                    {number(totals[g.key])}
                    {totals.all > 0 && <span className="ml-1 text-[12px] text-muted">{percent(totals[g.key] / totals.all)}</span>}
                  </dd>
                </div>
              ))}
            </dl>
            <VolumeChart data={q.data} />
          </>
        )}
      </div>
      {byApp.length > 0 && (
        <Table className="border-t border-rule">
          <thead>
            <tr role="row">
              <Th>Application</Th>
              <Th className="text-right">Messages</Th>
              <Th className="text-right">Recipients</Th>
              <Th className="text-right">Bounced, complained or failed</Th>
            </tr>
          </thead>
          <tbody>
            {byApp.map(([a, e]) => (
              <Tr key={a}>
                <Td cell="title">{a}</Td>
                <Td label="Messages" className="text-right tabular">{number(e.messages)}</Td>
                <Td label="Recipients" className="text-right tabular">{number(e.recipients)}</Td>
                <Td label="Bounced, complained or failed" className="text-right tabular">
                  {number(e.problem)} <span className="text-muted">{e.messages ? percent(e.problem / e.messages) : ''}</span>
                </Td>
              </Tr>
            ))}
          </tbody>
        </Table>
      )}
    </Panel>
  )
}

export function SendingPage() {
  return (
    <>
      <PageHeader title="Sending and limits" description="The shared sending state, the SES quota, and how much mail went out." />
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
        <SendingState />
        <Quota />
        <VolumePanel />
      </div>
      <p className="mt-4 flex items-center gap-1.5 text-[12.5px] text-muted">
        <Gauge className="size-3.5" aria-hidden /> Per-application limits are on each application's page.
      </p>
    </>
  )
}
