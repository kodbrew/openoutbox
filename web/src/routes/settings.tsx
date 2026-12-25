import { useState, type FormEvent } from 'react'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Link2, Lock, Plus, RotateCcw, ScrollText, UserPlus, Users } from 'lucide-react'
import { get, patch, qs } from '@/lib/api'
import { useIsAdmin, useMe } from '@/lib/session'
import { inviteUser, passwordLink } from '@/lib/secrets'
import type { AuditEntry, Role, Setting, User } from '@/lib/types'
import { dateTime, dateTimeFull, days, number, relative } from '@/lib/format'
import { localToRFC3339 } from '@/lib/time'
import { PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { SecretBox } from '@/components/copy'
import { Confirm } from '@/components/confirm'
import { RoleBadge } from '@/components/status'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Tabs } from '@/components/ui/tabs'
import { Address, Badge, Empty, ErrorNote, Mono, Note, Panel, PanelHeader, ReadError, Skeleton } from '@/components/ui/misc'

export function SettingsPage() {
  const search = useSearch({ from: '/app/settings' })
  const navigate = useNavigate()
  const isAdmin = useIsAdmin()
  const adminOnly = (what: string) => (
    <Note icon={<Lock />} title={`Only admins can see ${what}`}>
      Ask an admin if you need access.
    </Note>
  )
  return (
    <>
      <PageHeader title="Settings" description="Data retention, the people who can sign in here, and the record of every change." />
      <Tabs
        label="Settings sections"
        value={search.tab ?? 'retention'}
        onChange={(t) => navigate({ to: '/settings', search: { tab: t === 'retention' ? undefined : t } })}
        tabs={[
          { value: 'retention', label: 'Data retention', content: <Retention /> },
          { value: 'users', label: 'Users', content: isAdmin ? <UsersPanel /> : adminOnly('users') },
          { value: 'audit', label: 'Audit log', content: isAdmin ? <Audit /> : adminOnly('the audit log') },
        ]}
      />
    </>
  )
}

// ---- retention ----

const settingText: Record<string, { label: string; what: string }> = {
  'retention.mode': {
    label: 'Retention job',
    what: 'Off keeps everything. Dry run counts what would go and deletes nothing. On deletes.',
  },
  'retention.content_days': { label: 'Message bodies', what: 'Bodies, extra headers and attachments are purged after this.' },
  'retention.hash_days': {
    label: 'Addresses and subject',
    what: 'Recipient and reply-to addresses become keyed hashes, and the subject and last error are cleared.',
  },
  'retention.rows_days': { label: 'Message history', what: 'The message row and its events are deleted after this.' },
  'retention.suppression_days': {
    label: 'Suppressions',
    what: 'A suppression goes when the address had no bounce or complaint for this long.',
  },
}

const modeLabel: Record<string, string> = { off: 'Off', 'dry-run': 'Dry run', on: 'On' }

function SourceBadge({ s }: { s: Setting }) {
  return s.source === 'db' ? <Badge tone="accent">set here</Badge> : <Badge>environment</Badge>
}

function SettingRow({ s, hashDays }: { s: Setting; hashDays?: number }) {
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const [v, setV] = useState(s.value)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const [resetting, setResetting] = useState(false)
  const text = settingText[s.key] ?? { label: s.key, what: '' }
  const isDays = s.unit === 'days'
  const n = Number(v)
  const valid = !isDays || (Number.isInteger(n) && n >= (s.min ?? 1) && n <= (s.max ?? Infinity))
  const save = async (value: string | number | null) => {
    setBusy(true)
    setErr(null)
    try {
      const r = await patch<{ settings: Setting[] }>('/settings', { [s.key]: value })
      qc.setQueryData(['settings'], r)
      const after = r.settings.find((x) => x.key === s.key)
      if (after) setV(after.value)
      toast.success(value === null ? `${text.label}: back to the environment value` : `${text.label} saved`)
    } catch (e) {
      setErr(e)
    } finally {
      setBusy(false)
    }
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void save(isDays ? n : v)
  }
  return (
    <li className="grid grid-cols-1 gap-3 px-4 py-4 md:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)]">
      <div className="min-w-0">
        <p className="flex flex-wrap items-center gap-2 font-medium">
          {text.label} <SourceBadge s={s} />
        </p>
        <p className="mt-0.5 text-[13px] text-muted">{text.what}</p>
        {s.key === 'retention.content_days' && hashDays !== undefined && (
          <p className="mt-1 text-[13px] text-ink-2" data-subject-note>
            The subject is kept until addresses are hashed ({days(hashDays)}), visible to admins only.
          </p>
        )}
        {s.key === 'retention.hash_days' && (
          <p className="mt-1 text-[13px] text-ink-2">
            The subject stays until then so operators can recognise a message in the history.
          </p>
        )}
        <p className="mt-1 text-[12.5px] text-muted">
          Environment value: <Mono>{isDays ? `${number(Number(s.env_value))} days` : modeLabel[s.env_value] ?? s.env_value}</Mono>
          {s.source === 'db' && s.updated_at && <> · changed here {relative(s.updated_at)}</>}
        </p>
      </div>
      <form onSubmit={submit} className="space-y-1.5" aria-label={text.label}>
        <div className="flex flex-wrap items-center gap-2">
          {isDays ? (
            <div className="flex items-center gap-2">
              <Input
                aria-label={`${text.label}, in days`}
                type="number"
                min={s.min}
                max={s.max}
                step={1}
                required
                disabled={!isAdmin}
                value={v}
                onChange={(e) => setV(e.target.value)}
                aria-invalid={!valid || undefined}
                className="w-24 text-right tabular"
              />
              <span className="text-[13px] text-muted">days{valid && n > 0 ? ` · ${days(n)}` : ''}</span>
            </div>
          ) : (
            <div className="w-36">
              <Select
                aria-label={text.label}
                disabled={!isAdmin}
                value={v}
                onChange={setV}
                options={(s.options ?? []).map((o) => ({ value: o, label: modeLabel[o] ?? o }))}
              />
            </div>
          )}
          {isAdmin && (
            <>
              <Button type="submit" size="sm" variant="primary" disabled={!valid || v === s.value} loading={busy}>
                Save
              </Button>
              {s.source === 'db' && (
                <Button type="button" size="sm" variant="ghost" onClick={() => setResetting(true)}>
                  <RotateCcw /> Use environment value
                </Button>
              )}
            </>
          )}
        </div>
        {isDays && (
          <p className={valid ? 'text-[12.5px] text-muted' : 'text-[12.5px] text-rose'}>
            Allowed: {number(s.min ?? 1)} to {number(s.max ?? 1)} days ({days(s.min ?? 1)} to {days(s.max ?? 1)}).
          </p>
        )}
        <ErrorNote error={err} />
      </form>
      <Confirm
        open={resetting}
        onOpenChange={setResetting}
        title={`Use the environment value for ${text.label.toLowerCase()}?`}
        confirmLabel="Use environment value"
        onConfirm={() => save(null)}
      >
        <p className="text-ink-2">
          The value set here is removed and{' '}
          <Mono className="text-ink">{isDays ? `${number(Number(s.env_value))} days` : modeLabel[s.env_value] ?? s.env_value}</Mono> applies again from the
          next run of the retention job.
        </p>
      </Confirm>
    </li>
  )
}

function Retention() {
  const q = useQuery({ queryKey: ['settings'], queryFn: () => get<{ settings: Setting[] }>('/settings') })
  const isAdmin = useIsAdmin()
  const settings = q.data?.settings ?? []
  const hash = settings.find((s) => s.key === 'retention.hash_days')
  const mode = settings.find((s) => s.key === 'retention.mode')
  return (
    <div className="space-y-4">
      {mode && mode.value !== 'on' && (
        <Note tone="amber" title={mode.value === 'off' ? 'The retention job is off' : 'The retention job only counts (dry run)'}>
          Nothing is deleted until the job is set to On. The periods below apply from then on.
        </Note>
      )}
      <Panel>
        <PanelHeader
          title="Retention periods"
          description={`Values set here override the environment (OPENOUTBOX_RETENTION_*); the job reads them at its next hourly run.${isAdmin ? '' : ' Read only.'}`}
        />
        <ReadError q={q} />
        {q.isLoadingError ? null : !q.data ? (
          <div className="space-y-3 p-4">
            <Skeleton className="h-16" />
            <Skeleton className="h-16" />
            <Skeleton className="h-16" />
          </div>
        ) : (
          <ul className="divide-y divide-rule">
            {settings.map((s) => (
              <SettingRow key={s.key + s.value + s.source} s={s} hashDays={hash ? Number(hash.value) : undefined} />
            ))}
          </ul>
        )}
      </Panel>
    </div>
  )
}

// ---- users ----

function UsersPanel() {
  const me = useMe()
  const qc = useQueryClient()
  const q = useQuery({ queryKey: ['users'], queryFn: () => get<{ users: User[] }>('/users').then((r) => r.users) })
  const [inviting, setInviting] = useState(false)
  const [linkFor, setLinkFor] = useState<User | null>(null)
  const [toggling, setToggling] = useState<User | null>(null)
  const [roleChange, setRoleChange] = useState<{ user: User; role: Role } | null>(null)
  const refresh = () => qc.invalidateQueries({ queryKey: ['users'] })
  return (
    <Panel>
      <PanelHeader
        title="Users"
        description="Admins change things; viewers only read and never see message content."
        actions={
          <Button size="sm" variant="primary" onClick={() => setInviting(true)}>
            <UserPlus /> Invite user
          </Button>
        }
      />
      <ReadError q={q} />
      {q.isLoadingError ? null : !q.data ? (
        <TableSkeleton columns={[{ label: 'User', cell: 'title', bar: 'w-32', sub: 'w-40' }, { label: 'Role', shape: 'badge' }, { label: 'Sign-in' }, { label: 'Last sign-in' }, { label: '', cell: 'actions' }]} />
      ) : q.data.length === 0 ? (
        <Empty icon={<Users />} title="No users" />
      ) : (
        <Table>
          <thead>
            <tr role="row">
              <Th>User</Th>
              <Th>Role</Th>
              <Th>Sign-in</Th>
              <Th>Last sign-in</Th>
              <Th className="text-right" />
            </tr>
          </thead>
          <tbody>
            {q.data.map((u) => {
              const self = u.id === me.user.id
              return (
                <Tr key={u.id} className={u.disabled_at ? 'opacity-60' : undefined}>
                  <Td cell="title">
                    <span className="font-medium">{u.name || u.email}</span>
                    {self && <Badge className="ml-2">you</Badge>}
                    {u.disabled_at && (
                      <Badge tone="rose" className="ml-2">
                        disabled
                      </Badge>
                    )}
                    {u.name && (
                      <div className="text-[12.5px] text-muted">
                        <Address>{u.email}</Address>
                      </div>
                    )}
                  </Td>
                  <Td label="Role">
                    {self || u.disabled_at ? (
                      <RoleBadge role={u.role} />
                    ) : (
                      <div className="w-28">
                        <Select
                          aria-label={`Role of ${u.email}`}
                          size="sm"
                          value={u.role}
                          onChange={(role) => role !== u.role && setRoleChange({ user: u, role })}
                          options={[
                            { value: 'viewer', label: 'viewer' },
                            { value: 'admin', label: 'admin' },
                          ]}
                        />
                      </div>
                    )}
                  </Td>
                  <Td label="Sign-in" className="text-[13px] text-ink-2">
                    {u.sso ? 'Single sign-on' : u.has_password ? 'Password' : <span className="text-amber">Not set up yet</span>}
                  </Td>
                  <Td label="Last sign-in" className="whitespace-nowrap text-muted">{u.last_login_at ? relative(u.last_login_at) : 'never'}</Td>
                  <Td cell="actions" className="text-right whitespace-nowrap">
                    {!self && (
                      <div className="inline-flex">
                        {me.local_auth && !u.sso && !u.disabled_at && (
                          <Button size="sm" variant="ghost" onClick={() => setLinkFor(u)}>
                            <Link2 /> Password link
                          </Button>
                        )}
                        <Button size="sm" variant="ghost" className={u.disabled_at ? undefined : 'text-rose'} onClick={() => setToggling(u)}>
                          {u.disabled_at ? 'Enable' : 'Disable'}
                        </Button>
                      </div>
                    )}
                  </Td>
                </Tr>
              )
            })}
          </tbody>
        </Table>
      )}
      <InviteUser open={inviting} onOpenChange={setInviting} localAuth={me.local_auth} />
      <PasswordLink user={linkFor} onClose={() => setLinkFor(null)} />
      <Confirm
        open={!!roleChange}
        onOpenChange={(o) => !o && setRoleChange(null)}
        title={`Make ${roleChange?.user.email} ${roleChange?.role === 'admin' ? 'an admin' : 'a viewer'}?`}
        description={
          roleChange?.role === 'admin'
            ? 'Admins can change every setting, create API keys, pause sending and read message content.'
            : 'Viewers only read. They do not see message content, users or the audit log.'
        }
        confirmLabel="Change role"
        danger={roleChange?.role === 'admin'}
        success="Role changed"
        onConfirm={async () => {
          await patch(`/users/${roleChange!.user.id}`, { role: roleChange!.role })
          await refresh()
        }}
      />
      <Confirm
        open={!!toggling}
        onOpenChange={(o) => !o && setToggling(null)}
        title={toggling?.disabled_at ? `Enable ${toggling?.email}?` : `Disable ${toggling?.email}?`}
        description={
          toggling?.disabled_at ? 'They can sign in again.' : 'They are signed out everywhere and cannot sign in until enabled again.'
        }
        confirmLabel={toggling?.disabled_at ? 'Enable' : 'Disable'}
        danger={!toggling?.disabled_at}
        success={toggling?.disabled_at ? 'User enabled' : 'User disabled'}
        onConfirm={async () => {
          await patch(`/users/${toggling!.id}`, { disabled: !toggling!.disabled_at })
          await refresh()
        }}
      />
    </Panel>
  )
}

/** The setup link of a new user is shown once and dropped when the dialog closes. */
function InviteUser({ open, onOpenChange, localAuth }: { open: boolean; onOpenChange: (o: boolean) => void; localAuth: boolean }) {
  const qc = useQueryClient()
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [role, setRole] = useState<Role>('viewer')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const [done, setDone] = useState<{ email: string; link?: string; expires?: string } | null>(null)
  const reset = () => {
    setEmail('')
    setName('')
    setRole('viewer')
    setErr(null)
    setDone(null)
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      const r = await inviteUser(qc, { email: email.trim(), name: name.trim(), role })
      setDone({ email: r.user.email, link: r.setup_link, expires: r.link_expires_at })
    } catch (e) {
      setErr(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      onClose={reset}
      title={done ? `${done.email} is invited` : 'Invite a user'}
      footer={
        done ? (
          <Button variant="primary" onClick={() => { reset(); onOpenChange(false) }}>
            Done
          </Button>
        ) : (
          <>
            <Button onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button variant="primary" type="submit" form="invite" loading={busy}>
              <Plus /> Invite
            </Button>
          </>
        )
      }
    >
      {done ? (
        done.link ? (
          <div className="space-y-3 text-[13.5px]">
            <p className="text-ink-2">Send them this link over a private channel. It sets their password and works once, until {dateTime(done.expires)}.</p>
            <SecretBox value={done.link} label="Copy setup link" note="The link is shown only now. If it is lost, create a new password link from the user list." />
          </div>
        ) : (
          <p className="text-[13.5px] text-ink-2">They sign in with single sign-on, matched by their verified email address.</p>
        )
      ) : (
        <form id="invite" onSubmit={submit} className="space-y-4">
          <ErrorNote error={err} />
          <Field label="Email">{(id) => <Input id={id} type="email" required autoFocus value={email} onChange={(e) => setEmail(e.target.value)} />}</Field>
          <Field label="Name" hint="Optional.">
            {(id) => <Input id={id} value={name} onChange={(e) => setName(e.target.value)} />}
          </Field>
          <Field label="Role">
            {(id) => (
              <Select
                id={id}
                value={role}
                onChange={setRole}
                options={[
                  { value: 'viewer', label: 'viewer', hint: 'Reads everything except message content, users and the audit log.' },
                  { value: 'admin', label: 'admin', hint: 'Changes settings, keys and sending; reads message content.' },
                ]}
              />
            )}
          </Field>
          {!localAuth && <p className="text-[13px] text-muted">Password sign-in is off: the user signs in with single sign-on.</p>}
        </form>
      )}
    </Dialog>
  )
}

function PasswordLink({ user, onClose }: { user: User | null; onClose: () => void }) {
  const [link, setLink] = useState<{ link: string; expires_at: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const close = () => {
    setLink(null)
    setErr(null)
    onClose()
  }
  return (
    <Dialog
      open={!!user}
      onOpenChange={(o) => !o && close()}
      onClose={() => {
        setLink(null)
        setErr(null)
      }}
      title={link ? 'Copy the link now' : `New password link for ${user?.email}`}
      footer={
        link ? (
          <Button variant="primary" onClick={close}>
            Done
          </Button>
        ) : (
          <>
            <Button onClick={close}>Cancel</Button>
            <Button
              variant="primary"
              loading={busy}
              onClick={async () => {
                setBusy(true)
                setErr(null)
                try {
                  setLink(await passwordLink(user!.id))
                } catch (e) {
                  setErr(e)
                } finally {
                  setBusy(false)
                }
              }}
            >
              Create link
            </Button>
          </>
        )
      }
    >
      <div className="space-y-3 text-[13.5px] text-ink-2">
        <ErrorNote error={err} />
        {link ? (
          <SecretBox value={link.link} label="Copy password link" note={`Shown only now. It works once, until ${dateTime(link.expires_at)}.`} />
        ) : (
          <p>The link lets {user?.email} choose a new password. Any earlier link stops working. It is valid for 7 days.</p>
        )}
      </div>
    </Dialog>
  )
}

// ---- audit log ----

function Json({ v }: { v: unknown }) {
  if (v === null || v === undefined) return <span className="text-muted">—</span>
  return <pre className="max-h-48 overflow-auto rounded bg-wash p-2 font-mono text-[12px] whitespace-pre-wrap">{JSON.stringify(v, null, 2)}</pre>
}

function Audit() {
  const users = useQuery({ queryKey: ['users'], queryFn: () => get<{ users: User[] }>('/users').then((r) => r.users) })
  const [f, setF] = useState({ action: '', target: '', user_id: '', from: '', to: '' })
  const [applied, setApplied] = useState(f)
  const q = useInfiniteQuery({
    queryKey: ['audit', applied],
    queryFn: ({ pageParam }) =>
      get<{ entries: AuditEntry[] | null; next_before: number }>(
        '/audit' +
          qs({
            action: applied.action.trim(),
            target: applied.target.trim(),
            user_id: applied.user_id,
            from: localToRFC3339(applied.from),
            to: localToRFC3339(applied.to),
            before: pageParam || undefined,
            limit: 50,
          }),
      ),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_before || undefined,
    placeholderData: keepPreviousData,
  })
  const rows = q.data?.pages.flatMap((p) => p.entries ?? []) ?? []
  const [open, setOpen] = useState<number | null>(null)
  return (
    <Panel>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          setApplied(f)
        }}
        className="grid grid-cols-1 gap-3 border-b border-rule p-4 sm:grid-cols-2 lg:grid-cols-[repeat(5,minmax(0,1fr))_auto]"
        aria-label="Filter the audit log"
      >
        <Field label="Action">{(id) => <Input id={id} placeholder="app.update" value={f.action} onChange={(e) => setF({ ...f, action: e.target.value })} />}</Field>
        <Field label="Target">{(id) => <Input id={id} placeholder="billing" value={f.target} onChange={(e) => setF({ ...f, target: e.target.value })} />}</Field>
        <Field label="User">
          {(id) => (
            <Select
              id={id}
              value={f.user_id}
              onChange={(v) => setF({ ...f, user_id: v })}
              options={[{ value: '', label: 'Anyone' }, ...(users.data ?? []).map((u) => ({ value: u.id, label: u.email }))]}
            />
          )}
        </Field>
        <Field label="From">{(id) => <Input id={id} type="datetime-local" value={f.from} onChange={(e) => setF({ ...f, from: e.target.value })} />}</Field>
        <Field label="Before">{(id) => <Input id={id} type="datetime-local" value={f.to} onChange={(e) => setF({ ...f, to: e.target.value })} />}</Field>
        <div className="flex items-end">
          <Button type="submit">Filter</Button>
        </div>
      </form>
      <ReadError q={q} />
      {q.isLoadingError ? null : !q.data ? (
        <TableSkeleton columns={[{ label: 'When', bar: 'w-28' }, { label: 'Who', bar: 'w-32' }, { label: 'Action', cell: 'title', bar: 'w-28' }, { label: 'Target', bar: 'w-32' }, { label: '', cell: 'actions' }]} />
      ) : rows.length === 0 ? (
        <Empty icon={<ScrollText />} title="No entries match" />
      ) : (
        <>
          <Table>
            <thead>
              <tr role="row">
                <Th>When</Th>
                <Th>Who</Th>
                <Th>Action</Th>
                <Th>Target</Th>
                <Th className="text-right" />
              </tr>
            </thead>
            <tbody>
              {rows.map((e) => (
                <AuditRow key={e.id} e={e} open={open === e.id} onToggle={() => setOpen(open === e.id ? null : e.id)} />
              ))}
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
              <span>End of the log</span>
            )}
          </div>
        </>
      )}
    </Panel>
  )
}

function AuditRow({ e, open, onToggle }: { e: AuditEntry; open: boolean; onToggle: () => void }) {
  const has = e.before !== null || e.after !== null
  return (
    <>
      <Tr>
        <Td label="When" className="whitespace-nowrap">
          <span title={dateTimeFull(e.at)}>{dateTime(e.at)}</span>
        </Td>
        <Td label="Who" className="min-w-40 wrap-anywhere">
          <Address>{e.actor}</Address>
        </Td>
        <Td cell="title" className="xl:min-w-52">
          <Mono className="text-ink">{e.action}</Mono>
        </Td>
        <Td label="Target" className="min-w-40 wrap-anywhere">
          <Mono>{e.target || '—'}</Mono>
        </Td>
        <Td cell="actions" className="text-right">
          {has && (
            <Button size="sm" variant="ghost" aria-expanded={open} onClick={onToggle}>
              {open ? 'Hide' : 'Changes'}
            </Button>
          )}
        </Td>
      </Tr>
      {open && (
        <tr role="row" className="@max-2xl/table:block">
          <td role="cell" colSpan={5} aria-colspan={5} className="border-b border-rule bg-paper px-4 py-3 @max-2xl/table:block">
            <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
              <div>
                <p className="mb-1 text-xs text-muted">Before</p>
                <Json v={e.before} />
              </div>
              <div>
                <p className="mb-1 text-xs text-muted">After</p>
                <Json v={e.after} />
              </div>
            </div>
          </td>
        </tr>
      )}
    </>
  )
}
