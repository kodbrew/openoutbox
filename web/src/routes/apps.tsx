import { Fragment, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { AppWindow, AtSign, Gauge, Globe, KeyRound, Lock, Pencil, Plus, RotateCcw, Send, ShieldAlert, Trash2 } from 'lucide-react'
import { ApiError, errorMessage, patch, post, del, put, seg } from '@/lib/api'
import { AdminOnly, useIsAdmin } from '@/lib/session'
import { domainOf, useApp, useApps, useDomains, useReputation, useTokens } from '@/lib/queries'
import type { App, Domain, ReputationSnapshot } from '@/lib/types'
import { dateTime, number, percent, priorityLabel } from '@/lib/format'
import { cn } from '@/lib/utils'
import { BackLink, PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { Confirm } from '@/components/confirm'
import { DomainStatusBadge } from '@/components/status'
import { RateMeter } from '@/components/meter'
import { isRepeat, resumeRule, snapshotRate, snapshotStopLine, stopReason } from '@/lib/reputation'
import { defaultFromWarning, describeRule, reservedOverlaps, ruleError, shadowedRules } from '@/lib/senders'
import { OverlapNote } from '@/components/sender-overlaps'
import { RulePrioritiesDialog, RulePriorityBadge } from '@/components/rule-priorities'
import { TestSendDialog } from '@/components/test-send'
import { ReplyToDialog, ReplyToView, SendingDefaultsView, SendingDialog } from '@/components/app-sending'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Address, Badge, Clamp, Empty, ErrorNote, Mono, Note, Panel, PanelHeader, ReadError, Skeleton } from '@/components/ui/misc'

export function AppsPage() {
  const q = useApps()
  const rep = useReputation()
  const navigate = useNavigate()
  const [creating, setCreating] = useState(false)
  const repOf = (slug: string) => rep.data?.apps.find((a) => a.app === slug)
  return (
    <>
      <PageHeader
        title="Applications"
        description="Each application sends with its own tokens, sender rules, limits and reputation."
        actions={
          <AdminOnly>
            <Button variant="primary" onClick={() => setCreating(true)}>
              <Plus /> New application
            </Button>
          </AdminOnly>
        }
      />
      <Panel>
        <ReadError q={q} />
        {q.isLoadingError ? null : !q.data ? (
          <TableSkeleton
            columns={[
              { label: 'Application', cell: 'title', bar: 'w-28', sub: 'w-16' },
              { label: 'Reputation (24 h)', shape: 'badge' },
              { label: 'Senders', bar: 'w-32' },
              { label: 'Limits (hour / day)', bar: 'w-24', className: 'text-right' },
              { label: 'Priority', bar: 'w-20' },
            ]}
          />
        ) : q.data.length === 0 ? (
          <Empty
            icon={<AppWindow />}
            title="No applications yet"
            action={
              <AdminOnly>
                <Button size="sm" variant="primary" onClick={() => setCreating(true)}>
                  <Plus /> New application
                </Button>
              </AdminOnly>
            }
          >
            Create one for each service that sends mail, then give it sender rules and an API key.
          </Empty>
        ) : (
          <Table className="@2xl/table:[&_:is(th,td)+:is(th,td)]:px-3">
            <thead>
              <tr role="row">
                <Th>Application</Th>
                <Th>Reputation (24 h)</Th>
                <Th>Senders</Th>
                <Th className="text-right">Limits (hour / day)</Th>
                <Th>Priority</Th>
              </tr>
            </thead>
            <tbody>
              {q.data.map((a) => {
                const r = repOf(a.slug)
                return (
                  <Tr key={a.slug} onClick={() => navigate({ to: '/apps/$slug', params: { slug: a.slug } })}>
                    <Td cell="title" className="@5xl/table:min-w-72">
                      <Link to="/apps/$slug" params={{ slug: a.slug }} className="tap touch:inline-block font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                        {a.name || a.slug}
                      </Link>
                      <div className="flex flex-wrap items-center gap-2">
                        <Mono className="text-[12px] text-muted">{a.slug}</Mono>
                        {defaultFromWarning(a) && (
                          <span title={defaultFromWarning(a)}>
                            <Badge tone="rose">Default From not allowed</Badge>
                          </span>
                        )}
                        {a.reply_to_mode === 'any' && (
                          <span title="Any Reply-To address is accepted. Open the application to choose a stricter mode.">
                            <Badge tone="amber">Reply-To: any</Badge>
                          </span>
                        )}
                      </div>
                    </Td>
                    <Td label="Reputation (24 h)" className="@5xl/table:whitespace-nowrap">
                      {a.reputation_paused ? (
                        <Badge tone="rose">
                          <ShieldAlert /> stopped
                        </Badge>
                      ) : r ? (
                        <span className="text-[12.5px] text-muted tabular">
                          {number(r.sent)} sent · {percent(r.bounce_rate)} bounced
                        </span>
                      ) : (
                        <span className="text-muted">—</span>
                      )}
                    </Td>
                    <Td label="Senders" className="min-w-36 wrap-anywhere">
                      <Clamp className="line-clamp-6 font-mono text-[12.5px] text-ink-2">
                        {(a.sender_rules ?? []).map((rule, i, all) => (
                          // A block, so a rule that does not fit beside the one before it starts a line.
                          <Fragment key={rule}>
                            <span className="inline-block max-w-full">
                              <Address>{rule}</Address>
                              {i < all.length - 1 && ','}
                            </span>{' '}
                          </Fragment>
                        ))}
                        {!a.sender_rules?.length && <span className="font-sans text-muted">none</span>}
                      </Clamp>
                    </Td>
                    <Td label="Limits (hour / day)" className="text-right tabular">
                      {number(a.hourly_limit)} / {number(a.daily_limit)}
                    </Td>
                    <Td label="Priority" className="text-[13px] whitespace-nowrap text-ink-2">
                      up to {priorityLabel[a.max_priority]?.toLowerCase()}
                    </Td>
                  </Tr>
                )
              })}
            </tbody>
          </Table>
        )}
      </Panel>
      <AppDialog open={creating} onOpenChange={setCreating} apps={q.data ?? []} />
    </>
  )
}

const priorityOptions = [1, 2, 3].map((p) => ({ value: String(p), label: `${p} · ${priorityLabel[p]}` }))

/** Create (app undefined) or edit an application. */
function AppDialog({ open, onOpenChange, app, apps }: { open: boolean; onOpenChange: (o: boolean) => void; app?: App; apps: App[] }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const init = () => ({
    slug: app?.slug ?? '',
    name: app?.name ?? '',
    max_priority: String(app?.max_priority ?? 2),
    default_priority: String(app?.default_priority ?? 2),
    weight: String(app?.weight ?? 1),
    hourly_limit: String(app?.hourly_limit ?? 1000),
    daily_limit: String(app?.daily_limit ?? 10000),
    acts_for: app?.acts_for ?? [],
  })
  const [f, setF] = useState(init)
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const set = (k: keyof ReturnType<typeof init>) => (v: string) => setF((x) => ({ ...x, [k]: v }))
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    const body = {
      name: f.name.trim(),
      max_priority: Number(f.max_priority),
      default_priority: Number(f.default_priority),
      weight: Number(f.weight),
      hourly_limit: Number(f.hourly_limit),
      daily_limit: Number(f.daily_limit),
      acts_for: f.acts_for,
    }
    try {
      if (app) {
        await patch(`/apps/${seg(app.slug)}`, body)
        toast.success('Application saved')
      } else {
        await post('/apps', { slug: f.slug.trim(), ...body })
        toast.success('Application created')
      }
      await qc.invalidateQueries({ queryKey: ['apps'] })
      onOpenChange(false)
      if (!app) navigate({ to: '/apps/$slug', params: { slug: f.slug.trim() } })
    } catch (e) {
      setErr(e)
    } finally {
      setBusy(false)
    }
  }
  const others = apps.filter((a) => a.slug !== app?.slug)
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (o) setF(init())
        onOpenChange(o)
      }}
      onClose={() => {
        setErr(null)
        setF(init())
      }}
      title={app ? `Edit ${app.name || app.slug}` : 'New application'}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="app-form" loading={busy}>
            {app ? 'Save' : 'Create'}
          </Button>
        </>
      }
    >
      <form id="app-form" onSubmit={submit} className="grid grid-cols-1 gap-4 sm:grid-cols-2">
        <ErrorNote error={err} className="sm:col-span-2" />
        <Field label="Slug" hint={app ? 'The slug cannot be changed.' : 'Lowercase letters, digits and dashes. Used in logs and metrics.'}>
          {(id) => (
            <Input
              id={id}
              required
              disabled={!!app}
              pattern="[a-z0-9][a-z0-9\-]*"
              value={f.slug}
              onChange={(e) => set('slug')(e.target.value)}
              autoFocus={!app}
            />
          )}
        </Field>
        <Field label="Name">{(id) => <Input id={id} value={f.name} onChange={(e) => set('name')(e.target.value)} />}</Field>
        <Field label="Highest priority" hint="A request above it is lowered to it.">
          {(id) => <Select id={id} value={f.max_priority} onChange={set('max_priority')} options={priorityOptions} />}
        </Field>
        <Field label="Default priority" hint="Used when a request names none.">
          {(id) => <Select id={id} value={f.default_priority} onChange={set('default_priority')} options={priorityOptions} />}
        </Field>
        <Field label="Hourly limit" hint="Messages per hour.">
          {(id) => <Input id={id} type="number" min={1} required value={f.hourly_limit} onChange={(e) => set('hourly_limit')(e.target.value)} />}
        </Field>
        <Field label="Daily limit" hint="Messages per day.">
          {(id) => <Input id={id} type="number" min={1} required value={f.daily_limit} onChange={(e) => set('daily_limit')(e.target.value)} />}
        </Field>
        <Field label="Weight" hint="Share in the fair queue among applications of the same priority.">
          {(id) => <Input id={id} type="number" min={1} max={100} required value={f.weight} onChange={(e) => set('weight')(e.target.value)} />}
        </Field>
        <fieldset className="space-y-1.5 sm:col-span-2">
          <legend className="text-[13px] font-medium">Acts for</legend>
          <p className="text-[13px] text-muted">Applications this one may send on behalf of (a platform application).</p>
          {others.length === 0 ? (
            <p className="text-[13px] text-muted">No other applications.</p>
          ) : (
            <div className="flex flex-wrap gap-x-4 gap-y-1.5 pt-1">
              {others.map((o) => (
                <label key={o.slug} className="inline-flex max-w-full items-center gap-2 text-[13px] touch:min-h-10">
                  <input
                    type="checkbox"
                    className="size-4 shrink-0 accent-[var(--accent)]"
                    checked={f.acts_for.includes(o.slug)}
                    onChange={(e) =>
                      setF((x) => ({
                        ...x,
                        acts_for: e.target.checked ? [...x.acts_for, o.slug] : x.acts_for.filter((s) => s !== o.slug),
                      }))
                    }
                  />
                  <Mono className="min-w-0">{o.slug}</Mono>
                </label>
              ))}
            </div>
          )}
        </fieldset>
      </form>
    </Dialog>
  )
}

/** Adds one value (a rule, an address) with a small inline form. validate returns why a value is refused, or ''. */
function AddInline({
  label,
  placeholder,
  onAdd,
  hint,
  validate,
}: {
  label: string
  placeholder: string
  onAdd: (v: string) => Promise<void>
  hint?: string
  validate?: (v: string) => string
}) {
  const [v, setV] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  return (
    <form
      className="space-y-1.5 border-t border-rule px-4 py-3"
      onSubmit={async (e) => {
        e.preventDefault()
        const invalid = validate?.(v.trim())
        if (invalid) {
          setErr(invalid)
          return
        }
        setBusy(true)
        setErr(null)
        try {
          await onAdd(v.trim())
          setV('')
        } catch (e) {
          setErr(e)
        } finally {
          setBusy(false)
        }
      }}
    >
      <label className="sr-only" htmlFor={'add-' + label}>
        {label}
      </label>
      <div className="flex gap-2">
        <Input id={'add-' + label} required placeholder={placeholder} value={v} onChange={(e) => setV(e.target.value)} className="h-8 font-mono text-[13px]" />
        <Button size="sm" type="submit" loading={busy}>
          <Plus /> Add
        </Button>
      </div>
      {err ? <ErrorNote error={err} /> : hint ? <p className="text-xs text-muted">{hint}</p> : null}
    </form>
  )
}

function ValueList({
  values,
  empty,
  onRemove,
  removeLabel,
  icon,
  describe,
  aside,
}: {
  values: string[]
  empty: string
  onRemove?: (v: string) => void
  removeLabel: string
  icon: React.ReactNode
  describe?: (v: string) => string
  /** Shown between the value and its remove button. */
  aside?: (v: string) => React.ReactNode
}) {
  if (values.length === 0) return <p className="px-4 py-3 text-[13px] text-muted">{empty}</p>
  return (
    <ul className="divide-y divide-rule">
      {values.map((v) => (
        <li key={v} className={cn('flex items-center gap-2 px-4 py-2', aside && 'max-sm:flex-wrap')}>
          <span className="text-muted [&_svg]:size-3.5">{icon}</span>
          <span className={cn('min-w-0 flex-1', aside && 'max-sm:basis-[calc(100%-1.5rem)]')}>
            <Mono className="break-all text-ink">{v}</Mono>
            {describe && <span className="block text-[12px] text-muted">{describe(v)}</span>}
          </span>
          {aside?.(v)}
          {onRemove && (
            <Button size="icon" variant="ghost" aria-label={`${removeLabel} ${v}`} onClick={() => onRemove(v)}>
              <Trash2 />
            </Button>
          )}
        </li>
      ))}
    </ul>
  )
}

/** The counts and lines at the moment of the stop, as the gate saw them (not the rates now). */
function StopSnapshot({ s }: { s: ReputationSnapshot }) {
  return (
    <dl className="mt-3 grid grid-cols-2 gap-x-6 gap-y-2 border-t border-rose/20 pt-3 sm:grid-cols-4" data-stop-snapshot>
      <div>
        <dt className="text-xs text-muted">Sent ({s.window_hours} h, at the stop)</dt>
        <dd className="tabular text-ink">{number(s.sent)}</dd>
      </div>
      <div>
        <dt className="text-xs text-muted">Bounce rate · stop {percent(s.bounce_stop)}</dt>
        <dd className="tabular text-ink">
          {percent(s.bounce_rate)} <span className="text-muted">({number(s.bounced)})</span>
        </dd>
      </div>
      <div>
        <dt className="text-xs text-muted">Complaint rate · stop {percent(s.complaint_stop)}</dt>
        <dd className="tabular text-ink">
          {percent(s.complaint_rate)} <span className="text-muted">({number(s.complained)})</span>
        </dd>
      </div>
      <div>
        <dt className="text-xs text-muted">Judged from</dt>
        <dd className="tabular text-ink">{number(s.min_sent)} sent</dd>
      </div>
    </dl>
  )
}

function Setting({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="mt-0.5 text-[13.5px]">{children}</dd>
    </div>
  )
}

/** Short values beside each other; one that does not fit goes to a line of its own. */
function Values({ values }: { values: string[] }) {
  return (
    <span className="flex flex-wrap gap-x-2">
      {values.map((v) => (
        <Mono key={v} className="max-w-full">
          {v}
        </Mono>
      ))}
    </span>
  )
}

export function AppPage() {
  const { slug } = useParams({ from: '/app/apps/$slug' })
  const q = useApp(slug)
  const all = useApps()
  const doms = useDomains()
  const rep = useReputation()
  const tokens = useTokens(slug)
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [editing, setEditing] = useState(false)
  const [sendingOpen, setSendingOpen] = useState(false)
  const [replyToOpen, setReplyToOpen] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [removing, setRemoving] = useState<{ kind: 'rule' | 'reserved'; value: string } | null>(null)
  const [prioRule, setPrioRule] = useState<string | null>(null)
  const [testing, setTesting] = useState(false)

  const refresh = () => qc.invalidateQueries({ queryKey: ['apps'] })

  if (q.isLoadingError) {
    return (
      <>
        <PageHeader title={slug} back={<BackLink to="/apps">Applications</BackLink>} />
        <ErrorNote error={q.error instanceof ApiError && q.error.status === 404 ? 'There is no application with this slug.' : q.error} />
      </>
    )
  }
  const a = q.data
  const r = rep.data?.apps.find((x) => x.app === slug)
  const t = rep.data?.thresholds
  const ruleDomains = [...new Set((a?.sender_rules ?? []).map(domainOf))]
  const domainRow = (d: string): Domain | undefined => doms.data?.find((x) => x.domain === d)
  const activeTokens = (tokens.data ?? []).filter((x) => !x.revoked_at).length

  return (
    <>
      <PageHeader
        back={<BackLink to="/apps">Applications</BackLink>}
        title={a ? a.name || a.slug : <Skeleton className="h-7 w-48" />}
        description={a && <Mono>{a.slug}</Mono>}
        actions={
          <AdminOnly>
            <Button onClick={() => setTesting(true)} disabled={!a}>
              <Send /> Send test email
            </Button>
            <Button onClick={() => setEditing(true)} disabled={!a}>
              <Pencil /> Edit
            </Button>
          </AdminOnly>
        }
      />
      <ReadError q={q} className="p-0 pb-5" />
      {a?.reputation_paused && (
        <Note
          tone="rose"
          icon={<ShieldAlert />}
          className="mb-5"
          title="Sending is stopped for this application by the reputation gate"
          action={
            <AdminOnly>
              <Button size="sm" variant="dangerOutline" onClick={() => setResetting(true)}>
                <RotateCcw /> Reset reputation
              </Button>
            </AdminOnly>
          }
        >
          {a.reputation_snapshot ? (
            <>
              Stopped on {dateTime(a.reputation_paused_at)} at {snapshotRate(a.reputation_reason, a.reputation_snapshot)} in{' '}
              {a.reputation_snapshot.window_hours} hours (stop line {snapshotStopLine(a.reputation_reason, a.reputation_snapshot)}
              {isRepeat(a.reputation_reason) ? ', again soon after an automatic resume' : ''}).{' '}
            </>
          ) : (
            <>Stopped {dateTime(a.reputation_paused_at)} because {stopReason(a.reputation_reason, t)}. </>
          )}
          {resumeRule(a.reputation_reason, t)}
          {a.reputation_snapshot && <StopSnapshot s={a.reputation_snapshot} />}
        </Note>
      )}
      <div className="grid grid-cols-1 gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <Panel>
          <PanelHeader title="Limits and priority" />
          {a ? (
            <dl className="grid grid-cols-2 gap-4 px-4 py-4 sm:grid-cols-3">
              <Setting label="Hourly limit">{number(a.hourly_limit)}</Setting>
              <Setting label="Daily limit">{number(a.daily_limit)}</Setting>
              <Setting label="Weight">{a.weight}</Setting>
              <Setting label="Highest priority">
                {a.max_priority} · {priorityLabel[a.max_priority]}
              </Setting>
              <Setting label="Default priority">
                {a.default_priority} · {priorityLabel[a.default_priority]}
              </Setting>
              <Setting label="Acts for">
                {(a.acts_for ?? []).length ? <Values values={a.acts_for ?? []} /> : <span className="text-muted">none</span>}
              </Setting>
              <Setting label="Created">{dateTime(a.created_at)}</Setting>
              {(a.sender_zones ?? []).length > 0 && (
                <Setting label="Sender zones">
                  <Values values={a.sender_zones ?? []} />
                </Setting>
              )}
            </dl>
          ) : (
            <div className="p-4">
              <Skeleton className="h-24" />
            </div>
          )}
        </Panel>
        <Panel>
          <PanelHeader
            title="Reputation, last 24 hours"
            description={t ? `Judged from ${number(t.min_sent)} sent messages. Each bar marks the stop line and, lighter, the resume line.` : undefined}
            actions={
              a &&
              !a.reputation_paused && (
                <AdminOnly>
                  <Button size="sm" variant="ghost" onClick={() => setResetting(true)}>
                    <RotateCcw /> Reset
                  </Button>
                </AdminOnly>
              )
            }
          />
          <ReadError q={rep} />
          {r && t ? (
            <dl className="grid grid-cols-1 gap-4 px-4 py-4 sm:grid-cols-3">
              <Setting label="Sent">{number(r.sent)}</Setting>
              <Setting label={`Bounce rate · stop ${percent(t.bounce_stop)}`}>
                <span className="tabular">{percent(r.bounce_rate)}</span>
                <RateMeter rate={r.bounce_rate} resume={t.bounce_resume} stop={t.bounce_stop} judged={r.sent >= t.min_sent} label="Bounce rate" />
              </Setting>
              <Setting label={`Complaint rate · stop ${percent(t.complaint_stop)}`}>
                <span className="tabular">{percent(r.complaint_rate)}</span>
                <RateMeter
                  rate={r.complaint_rate}
                  resume={t.complaint_resume}
                  stop={t.complaint_stop}
                  judged={r.sent >= t.min_sent}
                  label="Complaint rate"
                />
              </Setting>
            </dl>
          ) : rep.isLoadingError ? null : (
            <p className="px-4 py-4 text-[13px] text-muted">{rep.data ? 'No live mail in the last 24 hours.' : ''}</p>
          )}
          <div className="border-t border-rule px-4 py-2.5 text-[13px]">
            <Link to="/reputation" className="tap touch:inline-block text-accent hover:underline">
              All applications and feedback events →
            </Link>
          </div>
        </Panel>

        <Panel>
          <PanelHeader
            title="Sender rules"
            description="Addresses this application may send from: local@domain, *@domain for the whole domain, or prefix*@domain for the addresses that start with a prefix."
          />
          <ValueList
            values={a?.sender_rules ?? []}
            empty="No rules: this application cannot send yet."
            icon={<AtSign />}
            removeLabel="Remove rule"
            describe={describeRule}
            aside={(v) =>
              a && (
                <span className="flex items-center gap-1 max-sm:grow max-sm:justify-between max-sm:pl-5.5">
                  <RulePriorityBadge app={a} rule={v} />
                  <AdminOnly>
                    <Button size="icon" variant="ghost" aria-label={`Priorities of ${v}`} title="Priorities" onClick={() => setPrioRule(v)}>
                      <Gauge />
                    </Button>
                  </AdminOnly>
                </span>
              )
            }
            onRemove={isAdmin ? (v) => setRemoving({ kind: 'rule', value: v }) : undefined}
          />
          {a && <OverlapNote overlaps={shadowedRules(a.slug, a.overlaps)} side="rules" />}
          <AdminOnly>
            <AddInline
              label="New sender rule"
              placeholder="*@example.com, noreply-*@example.com or no-reply@example.com"
              validate={ruleError}
              onAdd={async (rule) => {
                await post(`/apps/${seg(slug)}/rules`, { rule })
                await refresh()
                toast.success('Rule added')
              }}
            />
          </AdminOnly>
        </Panel>

        <Panel>
          <PanelHeader title="Reserved addresses" description="Addresses only this application may use, even where another application's rule matches." />
          <ValueList
            values={a?.reserved_addresses ?? []}
            empty="None reserved."
            icon={<Lock />}
            removeLabel="Release address"
            onRemove={isAdmin ? (v) => setRemoving({ kind: 'reserved', value: v }) : undefined}
          />
          {a && <OverlapNote overlaps={reservedOverlaps(a.slug, a.overlaps)} side="reserved" />}
          <AdminOnly>
            <AddInline
              label="Address to reserve"
              placeholder="billing@example.com"
              onAdd={async (address) => {
                await post(`/apps/${seg(slug)}/reserved`, { address })
                await refresh()
                toast.success('Address reserved')
              }}
            />
          </AdminOnly>
        </Panel>

        <Panel>
          <PanelHeader
            title="Sending defaults"
            description="What a request leaves out."
            actions={
              <AdminOnly>
                <Button size="sm" variant="ghost" onClick={() => setSendingOpen(true)} disabled={!a}>
                  <Pencil /> Edit
                </Button>
              </AdminOnly>
            }
          />
          {a ? (
            <SendingDefaultsView app={a} />
          ) : (
            <div className="p-4">
              <Skeleton className="h-16" />
            </div>
          )}
        </Panel>

        <Panel>
          <PanelHeader
            title="Reply-To"
            description="Which Reply-To addresses requests may set."
            actions={
              <AdminOnly>
                <Button size="sm" variant="ghost" onClick={() => setReplyToOpen(true)} disabled={!a}>
                  <Pencil /> Edit
                </Button>
              </AdminOnly>
            }
          />
          {a ? (
            <ReplyToView app={a} onChange={isAdmin ? () => setReplyToOpen(true) : undefined} />
          ) : (
            <div className="p-4">
              <Skeleton className="h-16" />
            </div>
          )}
        </Panel>

        <Panel className="lg:col-span-2">
          <PanelHeader
            title="Sender domains"
            description="A domain must be ready before mail can be sent from it."
            actions={
              <Button size="sm" asChild>
                <Link to="/tokens" search={{ app: slug }}>
                  <KeyRound /> API keys ({activeTokens})
                </Link>
              </Button>
            }
          />
          {ruleDomains.length === 0 ? (
            <p className="px-4 py-3 text-[13px] text-muted">Add a sender rule to see its domain here.</p>
          ) : (
            <Table>
              <thead>
                <tr role="row">
                  <Th>Domain</Th>
                  <Th>Status</Th>
                  <Th>DNS</Th>
                  <Th className="text-right" />
                </tr>
              </thead>
              <tbody>
                {ruleDomains.map((d) => {
                  const row = domainRow(d)
                  const needsDns = row && row.dns_mode !== 'auto' && row.status !== 'ready'
                  return (
                    <Tr key={d}>
                      <Td cell="title">
                        <span className="inline-flex items-center gap-2">
                          <Globe className="size-3.5 shrink-0 text-muted" aria-hidden />
                          <Mono className="text-ink">{d}</Mono>
                        </span>
                      </Td>
                      <Td cell="status">{row ? <DomainStatusBadge status={row.status} /> : doms.data ? <Badge>not set up</Badge> : null}</Td>
                      <Td label="DNS" className="text-[13px] text-muted">
                        {row ? (row.dns_mode === 'auto' ? 'Cloudflare (automatic)' : row.dns_mode === 'manual' ? 'Manual' : 'Not decided') : '—'}
                      </Td>
                      <Td cell="actions" className="text-right">
                        {row ? (
                          <Button size="sm" variant={needsDns ? 'primary' : 'ghost'} asChild>
                            <Link to="/domains/$domain" params={{ domain: d }}>
                              {needsDns ? 'DNS setup' : 'Open'}
                            </Link>
                          </Button>
                        ) : (
                          <AdminOnly fallback={<span className="text-[12.5px] text-muted">An admin can set it up</span>}>
                            <Button
                              size="sm"
                              variant="primary"
                              onClick={async () => {
                                try {
                                  await put(`/domains/${seg(d)}/status`, { status: 'pending' })
                                  await qc.invalidateQueries({ queryKey: ['domains'] })
                                  navigate({ to: '/domains/$domain', params: { domain: d }, search: { new: true } })
                                } catch (e) {
                                  toast.error(errorMessage(e))
                                }
                              }}
                            >
                              Set up domain
                            </Button>
                          </AdminOnly>
                        )}
                      </Td>
                    </Tr>
                  )
                })}
              </tbody>
            </Table>
          )}
        </Panel>
      </div>

      {a && <AppDialog open={editing} onOpenChange={setEditing} app={a} apps={all.data ?? []} />}
      {a && <SendingDialog open={sendingOpen} onOpenChange={setSendingOpen} app={a} />}
      {a && <ReplyToDialog open={replyToOpen} onOpenChange={setReplyToOpen} app={a} />}
      {a && <TestSendDialog apps={[a]} open={testing} onOpenChange={setTesting} />}
      {a && prioRule && (
        <RulePrioritiesDialog app={a} rule={prioRule} open={!!prioRule} onOpenChange={(o) => !o && setPrioRule(null)} />
      )}
      <Confirm
        open={resetting}
        onOpenChange={setResetting}
        title={`Reset the reputation of ${a?.name || slug}?`}
        description="The application can send again at once, and its bounce and complaint counts start from zero."
        confirmLabel="Reset reputation"
        danger
        success="Reputation reset"
        onConfirm={async () => {
          await post(`/apps/${seg(slug)}/reputation/reset`)
          await Promise.all([refresh(), qc.invalidateQueries({ queryKey: ['reputation'] })])
        }}
      >
        <p className="text-ink-2">
          Reset only after you fixed the cause (a bad list, a broken form). If the rates stay high, the gate stops the
          application again.
        </p>
      </Confirm>
      <Confirm
        open={!!removing}
        onOpenChange={(o) => !o && setRemoving(null)}
        title={removing?.kind === 'rule' ? 'Remove this sender rule?' : 'Release this address?'}
        confirmLabel={removing?.kind === 'rule' ? 'Remove rule' : 'Release'}
        danger
        success={removing?.kind === 'rule' ? 'Rule removed' : 'Address released'}
        onConfirm={async () => {
          if (!removing) return
          await del(`/apps/${seg(slug)}/${removing.kind === 'rule' ? 'rules' : 'reserved'}/${seg(removing.value)}`)
          await refresh()
        }}
      >
        <p className="text-ink-2">
          <Mono className="text-ink">{removing?.value}</Mono>{' '}
          {removing?.kind === 'rule'
            ? 'will no longer be allowed as a sender for this application. Mail already queued is not affected.'
            : 'will no longer be reserved: other applications whose rules match may use it.'}
        </p>
      </Confirm>
    </>
  )
}
