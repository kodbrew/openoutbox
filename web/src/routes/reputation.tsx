import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import { ShieldAlert, ShieldCheck, Trash2 } from 'lucide-react'
import { get, post, qs } from '@/lib/api'
import { AdminOnly } from '@/lib/session'
import { useReputation } from '@/lib/queries'
import type { FeedbackEvent, FeedbackSummary, Suppression } from '@/lib/types'
import { dateTime, number, percent, plural, relative } from '@/lib/format'
import { localToRFC3339 } from '@/lib/time'
import { PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { RateMeter } from '@/components/meter'
import { gateRule, snapshotRate, stopReason } from '@/lib/reputation'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Tabs } from '@/components/ui/tabs'
import { Address, Badge, Empty, Mono, Panel, PanelHeader, ReadError } from '@/components/ui/misc'

export function ReputationPage() {
  const search = useSearch({ from: '/app/reputation' })
  const navigate = useNavigate()
  const tab = search.tab ?? 'rates'
  return (
    <>
      <PageHeader
        title="Reputation and feedback"
        description="Bounces and complaints SES reports, per application and sender domain, and the addresses no longer mailed."
      />
      <Tabs
        label="Reputation views"
        value={tab}
        onChange={(t) => navigate({ to: '/reputation', search: { tab: t === 'rates' ? undefined : t } })}
        tabs={[
          { value: 'rates', label: 'Rates', content: <Rates /> },
          { value: 'events', label: 'Bounces and complaints', content: <Events /> },
          { value: 'suppressions', label: 'Suppressions', content: <Suppressions /> },
        ]}
      />
    </>
  )
}

function Rates() {
  const q = useReputation()
  const [days, setDays] = useState('30')
  const sum = useQuery({
    queryKey: ['feedback-summary', days],
    queryFn: () => get<FeedbackSummary>(`/feedback/summary?days=${days}`),
    placeholderData: keepPreviousData,
  })
  const t = q.data?.thresholds
  return (
    <div className="space-y-5">
      <Panel>
        <PanelHeader
          title="Applications, last 24 hours"
          description={
            t
              ? gateRule(t)
              : undefined
          }
        />
        <ReadError q={q} />
        {q.isLoadingError ? null : !q.data ? (
          <TableSkeleton
            columns={[
              { label: 'Application', cell: 'title', bar: 'w-24' },
              { label: 'State', cell: 'status', shape: 'badge' },
              { label: 'Sent', bar: 'w-12' },
              { label: 'Bounce rate', bar: 'w-36' },
              { label: 'Complaint rate', bar: 'w-36' },
            ]}
          />
        ) : q.data.apps.length === 0 ? (
          <Empty icon={<ShieldCheck />} title="No live mail in the last 24 hours" />
        ) : (
          <Table>
            <thead>
              <tr role="row">
                <Th>Application</Th>
                <Th>State</Th>
                <Th className="text-right">Sent</Th>
                <Th>Bounce rate</Th>
                <Th>Complaint rate</Th>
              </tr>
            </thead>
            <tbody>
              {q.data.apps.map((r) => {
                const judged = r.sent >= t!.min_sent
                return (
                  <Tr key={r.app}>
                    <Td cell="title">
                      <Link to="/apps/$slug" params={{ slug: r.app }} className="tap touch:inline-block font-medium hover:underline">
                        {r.app}
                      </Link>
                    </Td>
                    <Td cell="status" className="min-w-48">
                      {r.paused ? (
                        <Badge tone="rose">
                          <ShieldAlert /> stopped {relative(r.paused_at)}
                        </Badge>
                      ) : !judged ? (
                        <Badge>too few to judge</Badge>
                      ) : r.bounce_rate > t!.bounce_stop || r.complaint_rate > t!.complaint_stop ? (
                        <Badge tone="rose">over the stop line</Badge>
                      ) : (
                        <Badge tone="ok">healthy</Badge>
                      )}
                      {r.paused && r.reason && (
                        <div className="mt-0.5 text-[12px] text-muted" data-stop-reason>
                          {r.snapshot ? (
                            <>
                              Stopped{r.paused_at ? ` on ${dateTime(r.paused_at)}` : ''} at {snapshotRate(r.reason, r.snapshot)}. The
                              rates in this row are for the last 24 hours.
                            </>
                          ) : (
                            <>
                              Stopped{r.paused_at ? ` ${relative(r.paused_at)}` : ''} because {stopReason(r.reason, t)}. The rates in this
                              row are for the last 24 hours.
                            </>
                          )}
                        </div>
                      )}
                    </Td>
                    <Td label="Sent" className="text-right tabular">{number(r.sent)}</Td>
                    <Td label="Bounce rate">
                      <div className="flex items-center gap-3">
                        <span className="w-14 text-right tabular">{percent(r.bounce_rate)}</span>
                        <div className="min-w-36 @max-2xl/table:min-w-24">
                          <RateMeter rate={r.bounce_rate} resume={t!.bounce_resume} stop={t!.bounce_stop} judged={judged} label={`Bounce rate of ${r.app}`} />
                        </div>
                      </div>
                      <span className="text-[12px] text-muted">{number(r.bounced)} bounced</span>
                    </Td>
                    <Td label="Complaint rate">
                      <div className="flex items-center gap-3">
                        <span className="w-14 text-right tabular">{percent(r.complaint_rate)}</span>
                        <div className="min-w-36 @max-2xl/table:min-w-24">
                          <RateMeter
                            rate={r.complaint_rate}
                            resume={t!.complaint_resume}
                            stop={t!.complaint_stop}
                            judged={judged}
                            label={`Complaint rate of ${r.app}`}
                          />
                        </div>
                      </div>
                      <span className="text-[12px] text-muted">{plural(r.complained, 'complaint')}</span>
                    </Td>
                  </Tr>
                )
              })}
            </tbody>
          </Table>
        )}
      </Panel>

      <Panel>
        <PanelHeader
          title="Sender domains"
          description="Bounces, complaints and suppressions per sender domain."
          actions={
            <div className="w-36">
              <Select
                aria-label="Period"
                size="sm"
                value={days}
                onChange={setDays}
                options={[
                  { value: '1', label: 'Last day' },
                  { value: '7', label: 'Last 7 days' },
                  { value: '30', label: 'Last 30 days' },
                  { value: '90', label: 'Last 90 days' },
                ]}
              />
            </div>
          }
        />
        <ReadError q={sum} />
        {sum.isLoadingError ? null : !sum.data ? (
          <TableSkeleton columns={[{ label: 'Sender domain', cell: 'title', bar: 'w-32' }, { label: 'Bounces', className: 'text-right' }, { label: 'Complaints', className: 'text-right' }, { label: 'Suppressed addresses' }]} rows={3} />
        ) : sum.data.domains.length === 0 ? (
          <p className="px-4 py-4 text-[13px] text-muted">No bounces, complaints or suppressions in this period.</p>
        ) : (
          <Table>
            <thead>
              <tr role="row">
                <Th>Sender domain</Th>
                <Th className="text-right">Bounces</Th>
                <Th className="text-right">Complaints</Th>
                <Th>Suppressed addresses</Th>
              </tr>
            </thead>
            <tbody>
              {sum.data.domains.map((d) => (
                <Tr key={d.sender_domain}>
                  <Td cell="title">
                    <Mono className="text-ink">
                      <Address>{d.sender_domain}</Address>
                    </Mono>
                  </Td>
                  <Td label="Bounces" className="text-right tabular">{number(d.bounces)}</Td>
                  <Td label="Complaints" className="text-right tabular">{number(d.complaints)}</Td>
                  <Td label="Suppressed addresses">
                    <div className="flex flex-wrap gap-1">
                      {Object.entries(d.suppressions ?? {}).map(([reason, n]) => (
                        <Badge key={reason} tone={reason === 'complaint' ? 'rose' : reason === 'bounce' ? 'amber' : 'neutral'}>
                          {reason} {number(n)}
                        </Badge>
                      ))}
                      {Object.keys(d.suppressions ?? {}).length === 0 && <span className="text-muted">—</span>}
                    </div>
                  </Td>
                </Tr>
              ))}
            </tbody>
          </Table>
        )}
      </Panel>
    </div>
  )
}

const LIMIT = 50

function Pager({ offset, count, total, onChange }: { offset: number; count: number; total?: number; onChange: (o: number) => void }) {
  const more = total !== undefined ? offset + count < total : count === LIMIT
  return (
    <div className="flex items-center justify-between border-t border-rule px-4 py-2.5 text-[13px] text-muted">
      <span className="tabular">
        {count === 0 ? 'None' : `${number(offset + 1)}–${number(offset + count)}`}
        {total !== undefined && ` of ${number(total)}`}
      </span>
      <div className="flex gap-2">
        <Button size="sm" disabled={offset === 0} onClick={() => onChange(Math.max(0, offset - LIMIT))}>
          Previous
        </Button>
        <Button size="sm" disabled={!more} onClick={() => onChange(offset + LIMIT)}>
          Next
        </Button>
      </div>
    </div>
  )
}

function Events() {
  const [f, setF] = useState({ type: '', domain: '', from: '', to: '' })
  const [applied, setApplied] = useState(f)
  const [offset, setOffset] = useState(0)
  const q = useQuery({
    queryKey: ['feedback-events', applied, offset],
    queryFn: () =>
      get<{ events: FeedbackEvent[] }>(
        '/feedback/events' +
          qs({ type: applied.type, domain: applied.domain.trim(), from: localToRFC3339(applied.from), to: localToRFC3339(applied.to), offset, limit: LIMIT }),
      ),
    placeholderData: keepPreviousData,
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setApplied(f)
    setOffset(0)
  }
  return (
    <Panel>
      <form onSubmit={submit} className="grid grid-cols-1 gap-3 border-b border-rule p-4 sm:grid-cols-2 lg:grid-cols-[10rem_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]" aria-label="Filter events">
        <Field label="Type">
          {(id) => (
            <Select
              id={id}
              value={f.type}
              onChange={(v) => setF({ ...f, type: v })}
              options={[
                { value: '', label: 'Both' },
                { value: 'bounced', label: 'Bounces' },
                { value: 'complained', label: 'Complaints' },
              ]}
            />
          )}
        </Field>
        <Field label="Sender domain">
          {(id) => <Input id={id} placeholder="example.com" value={f.domain} onChange={(e) => setF({ ...f, domain: e.target.value })} />}
        </Field>
        <Field label="From">{(id) => <Input id={id} type="datetime-local" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />}</Field>
        <Field label="Before">{(id) => <Input id={id} type="datetime-local" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />}</Field>
        <div className="flex items-end">
          <Button type="submit">Filter</Button>
        </div>
      </form>
      <ReadError q={q} />
      {q.isLoadingError ? (
        // Another page could not be read: the way back stays.
        offset > 0 && <Pager offset={offset} count={0} onChange={setOffset} />
      ) : !q.data ? (
        <TableSkeleton columns={[{ label: 'When', bar: 'w-24' }, { label: 'Type', cell: 'status', shape: 'badge' }, { label: 'Application', cell: 'title' }, { label: 'Sender domain' }, { label: 'Detail', bar: 'w-48' }, { cell: 'actions', bar: 'w-16' }]} />
      ) : q.data.events.length === 0 ? (
        <Empty icon={<ShieldCheck />} title="No bounces or complaints match" />
      ) : (
        <>
          <Table>
            <thead>
              <tr role="row">
                <Th>When</Th>
                <Th>Type</Th>
                <Th>Application</Th>
                <Th>Sender domain</Th>
                <Th>Detail</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {q.data.events.map((e) => (
                <Tr key={e.id}>
                  <Td label="When" className="whitespace-nowrap">{dateTime(e.occurred_at)}</Td>
                  <Td cell="status">
                    <Badge tone={e.type === 'complained' ? 'rose' : 'amber'}>{e.type === 'complained' ? 'complaint' : 'bounce'}</Badge>
                  </Td>
                  <Td cell="title">{e.app}</Td>
                  <Td label="Sender domain" className="min-w-36 wrap-anywhere">
                    <Mono>
                      <Address>{e.sender_domain}</Address>
                    </Mono>
                  </Td>
                  <Td label="Detail" className="min-w-36 font-mono text-[12.5px] text-ink-2 wrap-anywhere">{e.detail || '—'}</Td>
                  <Td cell="actions" className="text-right">
                    <Link to="/messages/$id" params={{ id: e.message_id }} className="tap touch:inline-block text-[13px] whitespace-nowrap text-accent hover:underline">
                      Message →
                    </Link>
                  </Td>
                </Tr>
              ))}
            </tbody>
          </Table>
          <Pager offset={offset} count={q.data.events.length} onChange={setOffset} />
        </>
      )}
    </Panel>
  )
}

function Suppressions() {
  const qc = useQueryClient()
  const [f, setF] = useState({ domain: '', reason: '', address: '' })
  const [applied, setApplied] = useState(f)
  const [offset, setOffset] = useState(0)
  const [removing, setRemoving] = useState<{ domain: string; address: string; masked?: string } | null>(null)
  const q = useQuery({
    queryKey: ['suppressions', applied, offset],
    queryFn: () =>
      post<{ suppressions: Suppression[]; total: number }>('/suppressions/search', {
        domain: applied.domain.trim() || undefined,
        reason: applied.reason || undefined,
        address: applied.address.trim() || undefined,
        offset,
        limit: LIMIT,
      }),
    placeholderData: keepPreviousData,
    gcTime: 60_000,
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setApplied(f)
    setOffset(0)
  }
  return (
    <Panel>
      <form onSubmit={submit} className="grid grid-cols-1 gap-3 border-b border-rule p-4 sm:grid-cols-2 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_10rem_auto]" aria-label="Search suppressions">
        <Field label="Address" hint="An exact address; matched by its keyed hash.">
          {(id) => <Input id={id} type="email" placeholder="name@example.com" value={f.address} onChange={(e) => setF({ ...f, address: e.target.value })} />}
        </Field>
        <Field label="Sender domain">
          {(id) => <Input id={id} placeholder="example.com" value={f.domain} onChange={(e) => setF({ ...f, domain: e.target.value })} />}
        </Field>
        <Field label="Reason">
          {(id) => (
            <Select
              id={id}
              value={f.reason}
              onChange={(v) => setF({ ...f, reason: v })}
              options={[
                { value: '', label: 'Any' },
                { value: 'bounce', label: 'Bounce' },
                { value: 'complaint', label: 'Complaint' },
                { value: 'transient', label: 'Transient' },
                { value: 'manual', label: 'Manual' },
              ]}
            />
          )}
        </Field>
        <div className="flex items-end gap-2">
          <Button type="submit">Search</Button>
          <AdminOnly>
            <Button type="button" variant="ghost" onClick={() => setRemoving({ domain: f.domain.trim(), address: f.address.trim() })}>
              Remove…
            </Button>
          </AdminOnly>
        </div>
      </form>
      <ReadError q={q} />
      {q.isLoadingError ? (
        // Another page could not be read: the way back stays.
        offset > 0 && <Pager offset={offset} count={0} onChange={setOffset} />
      ) : !q.data ? (
        <TableSkeleton columns={[{ label: 'Address', cell: 'title', bar: 'w-32' }, { label: 'Reason', cell: 'status', shape: 'badge' }, { label: 'Sender domain' }, { label: 'Since' }, { label: 'Last event' }, { label: 'Ends' }, { cell: 'actions', bar: 'none' }]} />
      ) : q.data.suppressions.length === 0 ? (
        <Empty icon={<ShieldCheck />} title="No suppressions match">
          An address is suppressed after a hard bounce or a complaint, per sender domain.
        </Empty>
      ) : (
        <>
          <Table>
            <thead>
              <tr role="row">
                <Th>Address</Th>
                <Th>Reason</Th>
                <Th>Sender domain</Th>
                <Th>Since</Th>
                <Th>Last event</Th>
                <Th>Ends</Th>
                <Th />
              </tr>
            </thead>
            <tbody>
              {q.data.suppressions.map((s, i) => (
                <Tr key={s.sender_domain + s.masked + i}>
                  <Td cell="title">
                    <Mono className="text-ink">
                      <Address>{s.masked}</Address>
                    </Mono>
                  </Td>
                  <Td cell="status">
                    <Badge tone={s.reason === 'complaint' ? 'rose' : s.reason === 'bounce' ? 'amber' : 'neutral'}>{s.reason}</Badge>
                  </Td>
                  <Td label="Sender domain" className="min-w-36 wrap-anywhere">
                    <Mono>
                      <Address>{s.sender_domain}</Address>
                    </Mono>
                  </Td>
                  <Td label="Since" className="xl:whitespace-nowrap">{dateTime(s.created_at)}</Td>
                  <Td label="Last event" className="text-muted xl:whitespace-nowrap">{relative(s.last_at)}</Td>
                  <Td label="Ends" className="text-muted xl:whitespace-nowrap">{s.expires_at ? dateTime(s.expires_at) : 'permanent'}</Td>
                  <Td cell="actions" className="text-right">
                    <AdminOnly>
                      <Button
                        size="icon"
                        variant="ghost"
                        aria-label={`Remove suppression ${s.masked} for ${s.sender_domain}`}
                        onClick={() => setRemoving({ domain: s.sender_domain, address: applied.address.trim(), masked: s.masked })}
                      >
                        <Trash2 />
                      </Button>
                    </AdminOnly>
                  </Td>
                </Tr>
              ))}
            </tbody>
          </Table>
          <Pager offset={offset} count={q.data.suppressions.length} total={q.data.total} onChange={setOffset} />
        </>
      )}
      <RemoveSuppression
        value={removing}
        onClose={() => setRemoving(null)}
        onDone={() => qc.invalidateQueries({ queryKey: ['suppressions'] })}
      />
    </Panel>
  )
}

/** Removing needs the full address: the list shows masked addresses only. */
function RemoveSuppression({
  value,
  onClose,
  onDone,
}: {
  value: { domain: string; address: string; masked?: string } | null
  onClose: () => void
  onDone: () => void
}) {
  const [address, setAddress] = useState('')
  const [domain, setDomain] = useState('')
  const [key, setKey] = useState<typeof value>(null)
  if (value !== key) {
    setKey(value)
    setAddress(value?.address ?? '')
    setDomain(value?.domain ?? '')
  }
  return (
    <Confirm
      open={!!value}
      onOpenChange={(o) => !o && onClose()}
      title="Remove a suppression"
      description="OpenOutbox will mail this address again from this sender domain. A complaint suppression is there because the person asked not to get mail."
      confirmLabel="Remove suppression"
      danger
      disabled={!address.trim() || !domain.trim()}
      success="Suppression removed"
      onConfirm={async () => {
        await post('/suppressions/remove', { domain: domain.trim(), address: address.trim() })
        onDone()
      }}
    >
      {value?.masked && (
        <p className="text-ink-2">
          Selected: <Mono className="text-ink">{value.masked}</Mono>. Type the full address to confirm it.
        </p>
      )}
      <Field label="Address">
        {(id) => <Input id={id} type="email" required value={address} onChange={(e) => setAddress(e.target.value)} />}
      </Field>
      <Field label="Sender domain">
        {(id) => <Input id={id} required value={domain} onChange={(e) => setDomain(e.target.value)} />}
      </Field>
    </Confirm>
  )
}
