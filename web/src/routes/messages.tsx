import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Eye, EyeOff, Inbox, Paperclip, Search, ShieldCheck, TriangleAlert } from 'lucide-react'
import { ApiError, get, post, seg } from '@/lib/api'
import { useIsAdmin } from '@/lib/session'
import { useApps } from '@/lib/queries'
import { MESSAGE_STATUSES, type Message, type MessageContent } from '@/lib/types'
import { dateTime, dateTimeFull, number, priorityLabel } from '@/lib/format'
import { compact, localToRFC3339, rfc3339ToLocal } from '@/lib/time'
import { cn } from '@/lib/utils'
import { TAGS_HINT, hiddenDetailNote } from '@/lib/messages'
import { BackLink, PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { MessageStatusBadge, ModeBadge } from '@/components/status'
import { SubjectCell, SubjectHeader, messagesIntro } from '@/components/subject'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Address, Badge, Empty, ErrorNote, Mono, Note, Panel, PanelHeader, ReadError, Segmented, Skeleton } from '@/components/ui/misc'

export interface MessageSearch {
  app?: string
  status?: string
  kind?: string
  priority?: number
  from?: string // RFC 3339
  to?: string
}

const PAGE = 50

export function MessagesPage() {
  const search = useSearch({ from: '/app/messages' })
  const navigate = useNavigate()
  const apps = useApps()
  const isAdmin = useIsAdmin()
  // The recipient stays out of the URL (and so out of history and access logs): it is personal data.
  const [recipient, setRecipient] = useState('')
  const [form, setForm] = useState({
    app: search.app ?? '',
    status: search.status ?? '',
    kind: search.kind ?? '',
    priority: search.priority ? String(search.priority) : '',
    from: rfc3339ToLocal(search.from),
    to: rfc3339ToLocal(search.to),
    recipient: '',
  })
  const filters = compact({ ...search, recipient })
  const q = useInfiniteQuery({
    queryKey: ['messages', filters],
    queryFn: ({ pageParam }) =>
      post<{ messages: Message[]; next_cursor: string }>('/messages/search', { ...filters, cursor: pageParam || undefined, limit: PAGE }),
    initialPageParam: '',
    getNextPageParam: (last) => last.next_cursor || undefined,
    gcTime: 60_000,
  })
  const rows = q.data?.pages.flatMap((p) => p.messages) ?? []
  const submit = (e: FormEvent) => {
    e.preventDefault()
    setRecipient(form.recipient.trim())
    navigate({
      to: '/messages',
      search: {
        app: form.app || undefined,
        status: form.status || undefined,
        kind: form.kind || undefined,
        priority: form.priority ? Number(form.priority) : undefined,
        from: localToRFC3339(form.from),
        to: localToRFC3339(form.to),
      },
    })
  }
  const clear = () => {
    setForm({ app: '', status: '', kind: '', priority: '', from: '', to: '', recipient: '' })
    setRecipient('')
    navigate({ to: '/messages', search: {} })
  }
  const set = (k: keyof typeof form) => (v: string) => setForm((f) => ({ ...f, [k]: v }))
  const anyFilter = Object.keys(filters).length > 0

  return (
    <>
      <PageHeader title="Messages" description={messagesIntro(isAdmin)} />
      <Panel className="mb-4">
        <form onSubmit={submit} className="grid grid-cols-1 gap-3 p-4 sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-[repeat(4,minmax(0,1fr))_auto]" aria-label="Search messages">
          <Field label="Recipient" hint="One exact address.">
            {(id) => <Input id={id} type="email" placeholder="name@example.com" value={form.recipient} onChange={(e) => set('recipient')(e.target.value)} />}
          </Field>
          <Field label="Application">
            {(id) => (
              <Select
                id={id}
                value={form.app}
                onChange={set('app')}
                options={[{ value: '', label: 'Any' }, ...(apps.data ?? []).map((a) => ({ value: a.slug, label: a.name || a.slug }))]}
              />
            )}
          </Field>
          <Field label="Status">
            {(id) => (
              <Select id={id} value={form.status} onChange={set('status')} options={[{ value: '', label: 'Any' }, ...MESSAGE_STATUSES.map((s) => ({ value: s, label: s }))]} />
            )}
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Priority">
              {(id) => (
                <Select
                  id={id}
                  value={form.priority}
                  onChange={set('priority')}
                  options={[{ value: '', label: 'Any' }, ...[1, 2, 3].map((p) => ({ value: String(p), label: `${p} · ${priorityLabel[p]}` }))]}
                />
              )}
            </Field>
            <Field label="Path">
              {(id) => (
                <Select
                  id={id}
                  value={form.kind}
                  onChange={set('kind')}
                  options={[
                    { value: '', label: 'Any' },
                    { value: 'app', label: 'API' },
                    { value: 'relay', label: 'SMTP relay' },
                  ]}
                />
              )}
            </Field>
          </div>
          <Field label="Created from">
            {(id) => <Input id={id} type="datetime-local" value={form.from} onChange={(e) => set('from')(e.target.value)} />}
          </Field>
          <Field label="Created before">
            {(id) => <Input id={id} type="datetime-local" value={form.to} onChange={(e) => set('to')(e.target.value)} />}
          </Field>
          <div className="flex items-end gap-2 sm:col-span-2 lg:col-span-2 xl:col-span-3">
            <Button type="submit" variant="primary">
              <Search /> Search
            </Button>
            {anyFilter && (
              <Button type="button" variant="ghost" onClick={clear}>
                Clear
              </Button>
            )}
          </div>
        </form>
      </Panel>
      <Panel>
        <ReadError q={q} />
        {q.isLoadingError ? null : !q.data ? (
          <TableSkeleton
            rows={8}
            columns={[
              { label: 'Created', bar: 'w-24', ...(!isAdmin && { cell: 'title' as const }) },
              { label: 'Status', cell: 'status', shape: 'badge' },
              { label: 'Application', bar: 'w-16' },
              ...(isAdmin ? [{ label: 'Subject', cell: 'title' as const, bar: 'w-44' }] : []),
              { label: 'From', bar: 'w-40' },
              { label: 'To', bar: 'w-28' },
              { label: 'Priority', bar: 'w-12' },
            ]}
          />
        ) : rows.length === 0 ? (
          <Empty icon={<Inbox />} title={anyFilter ? 'No messages match' : 'No messages yet'}>
            {anyFilter ? 'Change the filters or the time range.' : 'Messages appear here as applications send them.'}
          </Empty>
        ) : (
          <>
            <Table className="@2xl/table:[&_:is(th,td)+:is(th,td)]:px-3">
              <thead>
                <tr role="row">
                  <Th>Created</Th>
                  <Th>Status</Th>
                  <Th>Application</Th>
                  <SubjectHeader />
                  <Th>From</Th>
                  <Th>To</Th>
                  <Th>Priority</Th>
                </tr>
              </thead>
              <tbody>
                {rows.map((m) => {
                  // The row's title is its link: the subject for admins, the time for viewers.
                  const link = (text: ReactNode) => (
                    <Link to="/messages/$id" params={{ id: m.id }} className="tap touch:inline-block hover:underline" onClick={(e) => e.stopPropagation()}>
                      {text}
                    </Link>
                  )
                  return (
                    <Tr key={m.id} onClick={() => navigate({ to: '/messages/$id', params: { id: m.id } })}>
                      {isAdmin ? (
                        <Td label="Created" className="whitespace-nowrap">{dateTime(m.created_at)}</Td>
                      ) : (
                        <Td cell="title" className="min-w-0 whitespace-nowrap">{link(dateTime(m.created_at))}</Td>
                      )}
                      <Td cell="status" className="@5xl/table:min-w-48">
                        <div className="flex flex-wrap gap-1">
                          <MessageStatusBadge status={m.status} />
                          {m.mode === 'test' && <Badge>test</Badge>}
                          {m.kind === 'relay' && <Badge>relay</Badge>}
                        </div>
                      </Td>
                      <Td label="Application" className="min-w-30 wrap-anywhere">
                        {m.app}
                        {m.caller_app !== m.app && <div className="text-[12px] text-muted">via {m.caller_app}</div>}
                      </Td>
                      <SubjectCell m={m} link={link} />
                      <Td label="From" className="min-w-36 font-mono text-[12.5px] wrap-anywhere">
                        <Address>{m.from}</Address>
                      </Td>
                      <Td label="To" className="min-w-36 font-mono text-[12.5px] wrap-anywhere">
                        <Address>{`*@${m.recipient_domain}`}</Address>
                        {m.recipient_count > 1 && <span className="font-sans text-muted"> +{number(m.recipient_count - 1)}</span>}
                      </Td>
                      <Td label="Priority" className="text-[13px] text-ink-2">{priorityLabel[m.priority] ?? m.priority}</Td>
                    </Tr>
                  )
                })}
              </tbody>
            </Table>
            {q.isFetchNextPageError && (
              <div className="border-t border-rule p-4">
                <ErrorNote error={q.error} />
              </div>
            )}
            <div className="flex items-center justify-between border-t border-rule px-4 py-2.5 text-[13px] text-muted">
              <span>{number(rows.length)} shown</span>
              {q.hasNextPage ? (
                <Button size="sm" onClick={() => q.fetchNextPage()} loading={q.isFetchingNextPage}>
                  Load older
                </Button>
              ) : (
                <span>End of the list</span>
              )}
            </div>
          </>
        )}
      </Panel>
    </>
  )
}

function Meta({ label, children, className }: { label: string; children: React.ReactNode; className?: string }) {
  return (
    <div className={className}>
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="mt-0.5 text-[13.5px] break-words">{children}</dd>
    </div>
  )
}

const eventTone = (t: string) =>
  t === 'delivered' ? 'bg-ok' : t === 'bounced' || t === 'complained' || t === 'failed' ? 'bg-rose' : t === 'rejected' || t === 'suppressed' || t === 'delivery_delay' ? 'bg-amber' : 'bg-accent'

export function MessagePage() {
  const { id } = useParams({ from: '/app/messages/$id' })
  const isAdmin = useIsAdmin()
  const q = useQuery({ queryKey: ['message', id], queryFn: () => get<{ message: Message }>(`/messages/${seg(id)}`).then((r) => r.message) })
  const m = q.data
  return (
    <>
      <PageHeader
        back={<BackLink to="/messages">Messages</BackLink>}
        title="Message"
        description={<Mono>{id}</Mono>}
        actions={m && <MessageStatusBadge status={m.status} />}
      />
      {m && <ReadError q={q} className="p-0 pb-5" />}
      {q.isLoadingError ? (
        <ErrorNote error={q.error instanceof ApiError && q.error.status === 404 ? 'There is no message with this id (it may be past its retention period).' : q.error} />
      ) : (
        <div className="grid grid-cols-1 gap-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
          {m && <DailyLimitNote m={m} />}
          <Panel>
            <PanelHeader title="Details" />
            {m ? (
              <dl className="grid grid-cols-2 gap-4 px-4 py-4">
                <Meta label="Application">
                  <Link to="/apps/$slug" params={{ slug: m.app }} className="tap touch:inline-block text-accent hover:underline">
                    {m.app}
                  </Link>
                  {m.caller_app !== m.app && <span className="text-muted"> via {m.caller_app}</span>}
                </Meta>
                <Meta label="Mode and path">
                  <ModeBadge mode={m.mode} /> <Badge>{m.kind === 'relay' ? 'SMTP relay' : 'API'}</Badge>
                </Meta>
                <Meta label="From" className="col-span-2">
                  <Mono className="text-ink">{m.from}</Mono>
                </Meta>
                <Meta label="Recipients">
                  {number(m.recipient_count)} at <Mono className="text-ink">{m.recipient_domain}</Mono>
                </Meta>
                <Meta label="Priority">
                  {m.priority} · {priorityLabel[m.priority]}
                </Meta>
                <Meta label="Created">{dateTimeFull(m.created_at)}</Meta>
                <Meta label="Sent">{m.sent_at ? dateTimeFull(m.sent_at) : '—'}</Meta>
                <Meta label="Attempts">{number(m.attempts)}</Meta>
                <Meta label="API key">
                  <Mono>{m.token_id || '—'}</Mono>
                </Meta>
                <Meta label="SES message id" className="col-span-2">
                  <Mono className="break-all">{m.ses_message_id || '—'}</Mono>
                </Meta>
                {m.tags && Object.keys(m.tags).length > 0 && (
                  <Meta label="Tags" className="col-span-2">
                    <div className="flex flex-wrap gap-1">
                      {Object.entries(m.tags).map(([k, v]) => (
                        <Badge key={k} wrap className="font-mono">
                          {k}={v}
                        </Badge>
                      ))}
                    </div>
                    <p className="mt-1 text-[12px] text-muted">{TAGS_HINT}</p>
                  </Meta>
                )}
                {(m.bypass_suppression || m.content_purged || m.addresses_reduced) && (
                  <Meta label="Notes" className="col-span-2">
                    <div className="flex flex-wrap gap-1">
                      {m.bypass_suppression && <Badge tone="amber">bypassed suppression</Badge>}
                      {m.content_purged && <Badge>body purged</Badge>}
                      {m.addresses_reduced && <Badge>addresses hashed</Badge>}
                    </div>
                  </Meta>
                )}
              </dl>
            ) : (
              <div className="p-4">
                <Skeleton className="h-48" />
              </div>
            )}
          </Panel>
          <Panel>
            <PanelHeader title="Events" description="What happened to the message, oldest first." />
            {m ? (
              m.events && m.events.length > 0 ? (
                <ol className="space-y-0 px-4 py-4">
                  {m.events.map((e, i) => (
                    <li key={e.id} className="relative flex gap-3 pb-4 last:pb-0">
                      {i < m.events!.length - 1 && <span className="absolute top-3 left-[5px] h-full w-px bg-rule" aria-hidden />}
                      <span className={cn('relative mt-1.5 size-[11px] shrink-0 rounded-full ring-2 ring-sheet', eventTone(e.type))} aria-hidden />
                      <div className="min-w-0 flex-1">
                        <p className="flex flex-wrap items-baseline justify-between gap-x-3">
                          <span className="font-medium">{e.type}</span>
                          <span className="text-[12.5px] text-muted" title={dateTimeFull(e.occurred_at)}>
                            {dateTimeFull(e.occurred_at)}
                          </span>
                        </p>
                        {e.detail && <p className="mt-0.5 font-mono text-[12.5px] break-words text-ink-2">{e.detail}</p>}
                        {e.detail_hidden && <p className="mt-0.5 text-[12.5px] text-muted">{hiddenDetailNote(isAdmin)}</p>}
                      </div>
                    </li>
                  ))}
                </ol>
              ) : (
                <p className="px-4 py-4 text-[13px] text-muted">No events.</p>
              )
            ) : (
              <div className="p-4">
                <Skeleton className="h-32" />
              </div>
            )}
          </Panel>
          <div className="min-w-0 lg:col-span-2">{isAdmin ? <ContentPanel id={id} message={m} /> : <ViewerContentNote />}</div>
        </div>
      )}
    </>
  )
}

/** Why a message with more recipients than the queue's daily share stays queued; nothing for any other message. */
export function DailyLimitNote({ m }: { m: Message }) {
  if (m.daily_share === undefined) return null
  return (
    <Note className="lg:col-span-2" tone="amber" icon={<TriangleAlert />} title="Waiting for the daily limit">
      This message goes to {m.recipient_count} recipients, and the queue may send to {number(m.daily_share)} in 24 hours. It stays queued and goes out once the
      limit is high enough.
    </Note>
  )
}

function ViewerContentNote() {
  return (
    <Note icon={<EyeOff />} title="Content is for admins only">
      The subject, the full addresses and the body are shown to admins, and each view is written to the audit log.
    </Note>
  )
}

/**
 * The message's content (admin only). Every load is written to the audit log, so it loads only after the admin
 * confirms; it is held in this component's state, not in the query cache, and dropped when the page is left.
 */
function ContentPanel({ id, message }: { id: string; message?: Message }) {
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const [content, setContent] = useState<MessageContent | null>(null)
  const [gone, setGone] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const [view, setView] = useState<'text' | 'html' | 'source'>('text')
  const load = async () => {
    setBusy(true)
    setErr(null)
    try {
      const r = await post<{ content: MessageContent }>(`/messages/${seg(id)}/content`)
      setContent(r.content)
      setView(r.content.text ? 'text' : r.content.html ? 'html' : 'text')
      setAsking(false)
    } catch (e) {
      if (e instanceof ApiError && e.status === 410) {
        setGone(true)
        setAsking(false)
      } else setErr(e)
    } finally {
      setBusy(false)
    }
  }
  const purgedBoth = message?.content_purged && message?.addresses_reduced
  return (
    <Panel>
      <PanelHeader
        title="Content"
        description="Subject, addresses and body, as far as retention kept them."
        actions={
          content ? (
            <Button size="sm" variant="ghost" onClick={() => setContent(null)}>
              <EyeOff /> Hide
            </Button>
          ) : !gone && !purgedBoth ? (
            <Button size="sm" onClick={() => setAsking(true)}>
              <Eye /> Show content
            </Button>
          ) : undefined
        }
      />
      <div className="p-4">
        {gone || (purgedBoth && !content) ? (
          <p className="text-[13px] text-muted">The content is past its retention period and was deleted.</p>
        ) : !content ? (
          <p className="flex items-center gap-2 text-[13px] text-muted">
            <ShieldCheck className="size-4" aria-hidden /> Hidden until you open it. Opening it is written to the audit log with your name.
          </p>
        ) : (
          <div className="space-y-4">
            <dl className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <Meta label="Subject" className="sm:col-span-2">
                {content.subject || <span className="text-muted">{content.addresses_reduced ? 'cleared by retention' : '(none)'}</span>}
              </Meta>
              <Meta label="Sender name">{content.from_name || <span className="text-muted">—</span>}</Meta>
              <Meta label="Reply-To">{content.reply_to ? <Mono className="text-ink">{content.reply_to}</Mono> : <span className="text-muted">—</span>}</Meta>
              <Meta label="Recipients" className="sm:col-span-2">
                {content.addresses_reduced ? (
                  <span className="text-muted">Replaced by keyed hashes by retention.</span>
                ) : (
                  <Mono className="text-ink">{(content.recipients ?? []).join(', ')}</Mono>
                )}
              </Meta>
              {content.last_error && (
                <Meta label="Last error" className="sm:col-span-2">
                  <Mono className="text-rose">{content.last_error}</Mono>
                </Meta>
              )}
              {content.event_details.length > 0 && (
                <Meta label="Error details" className="sm:col-span-2">
                  <ul className="space-y-1">
                    {content.event_details.map((e) => (
                      <li key={e.id} className="text-[13px]">
                        <span className="font-medium">{e.type}</span>{' '}
                        <span className="text-muted">{dateTimeFull(e.occurred_at)}</span>
                        <Mono className="block break-words text-rose">{e.detail}</Mono>
                      </li>
                    ))}
                  </ul>
                </Meta>
              )}
              {content.headers && Object.keys(content.headers).length > 0 && (
                <Meta label="Extra headers" className="sm:col-span-2">
                  {Object.entries(content.headers).map(([k, v]) => (
                    <div key={k} className="font-mono text-[12.5px]">
                      <span className="text-muted">{k}:</span> {v}
                    </div>
                  ))}
                </Meta>
              )}
              {content.attachments.length > 0 && (
                <Meta label="Attachments" className="sm:col-span-2">
                  {content.attachments.map((a) => (
                    <div key={a.filename} className="flex items-center gap-2 text-[13px]">
                      <Paperclip className="size-3.5 shrink-0 text-muted" aria-hidden />
                      <span className="min-w-0">
                        {a.filename} <span className="text-muted">· {a.content_type} · {number(Math.ceil(a.size / 1024))} KB</span>
                      </span>
                    </div>
                  ))}
                </Meta>
              )}
            </dl>
            {content.content_purged ? (
              <p className="rounded-md bg-wash px-3 py-2 text-[13px] text-muted">The body was purged by retention.</p>
            ) : (
              <div>
                <Segmented
                  aria-label="Body view"
                  value={view}
                  onChange={setView}
                  options={[
                    { value: 'text', label: 'Text' },
                    { value: 'html', label: 'HTML preview' },
                    { value: 'source', label: 'HTML source' },
                  ]}
                />
                <div className="mt-3 overflow-hidden rounded-md border border-rule">
                  {view === 'html' && content.html ? (
                    // No scripts, no forms, no navigation; the page's CSP blocks remote images too.
                    <iframe title="HTML body" sandbox="" srcDoc={content.html} className="h-96 w-full bg-white" />
                  ) : (
                    <pre className="max-h-96 overflow-auto bg-wash p-3 font-mono text-[12.5px] whitespace-pre-wrap">
                      {(view === 'source' ? content.html : content.text) || '(empty)'}
                    </pre>
                  )}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
      <Dialog
        open={asking}
        onOpenChange={setAsking}
        onClose={() => setErr(null)}
        title="Open the message content?"
        description="It contains personal data."
        footer={
          <>
            <Button onClick={() => setAsking(false)}>Cancel</Button>
            <Button variant="primary" onClick={load} loading={busy}>
              Open and log it
            </Button>
          </>
        }
      >
        <div className="space-y-3 text-[13.5px] text-ink-2">
          <ErrorNote error={err} />
          <p>
            <strong className="font-medium text-ink">This view is logged.</strong> Opening the content writes an entry to the audit
            log with your account and this message's id.
          </p>
          <p>Open it only when you need it, for example to answer a support request about this message.</p>
        </div>
      </Dialog>
    </Panel>
  )
}
