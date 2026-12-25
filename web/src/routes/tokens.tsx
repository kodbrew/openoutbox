import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { KeyRound, Plus } from 'lucide-react'
import { post, seg } from '@/lib/api'
import { AdminOnly, useIsAdmin } from '@/lib/session'
import { createToken } from '@/lib/secrets'
import { useApps, useTokens } from '@/lib/queries'
import { TOKEN_SCOPES, type Token } from '@/lib/types'
import { dateTime, relative } from '@/lib/format'
import { PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { SecretBox } from '@/components/copy'
import { Confirm } from '@/components/confirm'
import { ModeBadge } from '@/components/status'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Badge, Empty, ErrorNote, Mono, Panel, Segmented } from '@/components/ui/misc'

const scopeHint: Record<string, string> = {
  send: 'send mail',
  read: 'read message status',
  relay: 'SMTP relay',
  'domains:write': 'register sender addresses',
  'suppressions:write': 'remove suppressions',
}

export function TokensPage() {
  const search = useSearch({ from: '/app/tokens' })
  const navigate = useNavigate()
  const apps = useApps()
  const q = useTokens(search.app)
  const [creating, setCreating] = useState(false)
  const [revoking, setRevoking] = useState<Token | null>(null)
  const [showRevoked, setShowRevoked] = useState(false)
  const qc = useQueryClient()
  const rows = (q.data ?? []).filter((t) => showRevoked || !t.revoked_at)
  const revokedCount = (q.data ?? []).filter((t) => t.revoked_at).length
  return (
    <>
      <PageHeader
        title="API keys"
        description="Tokens applications use to send mail and read its status. A secret is shown once, when the key is created."
        actions={
          <AdminOnly>
            <Button variant="primary" onClick={() => setCreating(true)} disabled={!apps.data?.length}>
              <Plus /> New API key
            </Button>
          </AdminOnly>
        }
      />
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <div className="w-56">
          <Select
            aria-label="Application"
            size="sm"
            value={search.app ?? ''}
            onChange={(v) => navigate({ to: '/tokens', search: { app: v || undefined } })}
            options={[{ value: '', label: 'All applications' }, ...(apps.data ?? []).map((a) => ({ value: a.slug, label: a.name || a.slug }))]}
          />
        </div>
        {revokedCount > 0 && (
          <label className="inline-flex items-center gap-2 text-[13px] text-ink-2 touch:min-h-10">
            <input type="checkbox" className="size-4 accent-[var(--accent)]" checked={showRevoked} onChange={(e) => setShowRevoked(e.target.checked)} />
            Show {revokedCount} revoked
          </label>
        )}
      </div>
      <Panel>
        {q.isError ? (
          <div className="p-4">
            <ErrorNote error={q.error} />
          </div>
        ) : !q.data ? (
          <TableSkeleton
            columns={[
              { label: 'Key', cell: 'title', bar: 'w-40', sub: 'w-24' },
              { label: 'Mode', cell: 'status', shape: 'badge' },
              { label: 'Application', bar: 'w-20' },
              { label: 'Scopes', bar: 'w-28' },
              { label: 'Last used', bar: 'w-16' },
              { cell: 'actions', className: 'text-right', shape: 'control', bar: 'w-16' },
            ]}
          />
        ) : rows.length === 0 ? (
          <Empty
            icon={<KeyRound />}
            title="No API keys"
            action={
              <AdminOnly>
                <Button size="sm" variant="primary" onClick={() => setCreating(true)} disabled={!apps.data?.length}>
                  <Plus /> New API key
                </Button>
              </AdminOnly>
            }
          >
            An application needs a key to send. Start with a test key: it sends only to the SES simulator and allowed
            test addresses.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr role="row">
                <Th>Key</Th>
                <Th>Mode</Th>
                <Th>Application</Th>
                <Th>Scopes</Th>
                <Th>Last used</Th>
                <Th className="text-right" />
              </tr>
            </thead>
            <tbody>
              {rows.map((t) => (
                <Tr key={t.id} className={t.revoked_at ? 'opacity-60' : undefined}>
                  <Td cell="title">
                    <span className="font-medium">{t.label || <span className="text-muted">No label</span>}</span>
                    <div>
                      <Mono className="text-[12px] text-muted">{t.id}</Mono>
                    </div>
                  </Td>
                  <Td cell="status">
                    <div className="flex flex-wrap gap-1">
                      <ModeBadge mode={t.mode} />
                      {t.revoked_at && <Badge>revoked {relative(t.revoked_at)}</Badge>}
                    </div>
                  </Td>
                  <Td label="Application" className="min-w-32 wrap-anywhere">
                    <Link to="/apps/$slug" params={{ slug: t.app }} className="tap touch:inline-block hover:underline">
                      {t.app}
                    </Link>
                  </Td>
                  <Td label="Scopes">
                    <div className="flex flex-wrap gap-1">
                      {t.scopes.map((s) => (
                        <Badge key={s} className="font-mono">
                          {s}
                        </Badge>
                      ))}
                    </div>
                  </Td>
                  <Td label="Last used" className="whitespace-nowrap text-muted">
                    <span title={dateTime(t.last_used_at)}>{t.last_used_at ? relative(t.last_used_at) : 'never'}</span>
                    <div className="text-[12px]">created {relative(t.created_at)}</div>
                  </Td>
                  <Td cell="actions" className="text-right">
                    {!t.revoked_at && (
                      <AdminOnly>
                        <Button size="sm" variant="ghost" className="text-rose" onClick={() => setRevoking(t)}>
                          Revoke
                        </Button>
                      </AdminOnly>
                    )}
                  </Td>
                </Tr>
              ))}
            </tbody>
          </Table>
        )}
      </Panel>
      <CreateToken open={creating} onOpenChange={setCreating} defaultApp={search.app ?? apps.data?.[0]?.slug ?? ''} apps={apps.data?.map((a) => a.slug) ?? []} />
      <Confirm
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(null)}
        title="Revoke this API key?"
        description="Requests with it fail at once. This cannot be undone: create a new key instead."
        confirmLabel="Revoke key"
        danger
        success="Key revoked"
        onConfirm={async () => {
          await post(`/tokens/${seg(revoking!.id)}/revoke`)
          await qc.invalidateQueries({ queryKey: ['tokens'] })
        }}
      >
        {revoking && (
          <p className="text-ink-2">
            <span className="font-medium text-ink">{revoking.label || revoking.id}</span> of <Mono>{revoking.app}</Mono> ·{' '}
            last used {revoking.last_used_at ? relative(revoking.last_used_at) : 'never'}
          </p>
        )}
      </Confirm>
    </>
  )
}

/**
 * Creates a key and shows its secret once. The secret lives only in this component's state (never in the query or
 * mutation cache) and is dropped when the dialog closes, however it closes.
 */
export function CreateToken({
  open,
  onOpenChange,
  defaultApp,
  apps,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  defaultApp: string
  apps: string[]
}) {
  const qc = useQueryClient()
  const isAdmin = useIsAdmin()
  const [app, setApp] = useState(defaultApp)
  const [mode, setMode] = useState<'live' | 'test'>('test')
  const [label, setLabel] = useState('')
  const [scopes, setScopes] = useState<string[]>(['send', 'read'])
  const [secret, setSecret] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const reset = () => {
    setSecret(null)
    setLabel('')
    setScopes(['send', 'read'])
    setMode('test')
    setErr(null)
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      const r = await createToken(qc, { app: app || defaultApp, mode, scopes, label: label.trim() })
      setSecret(r.secret)
    } catch (e) {
      setErr(e)
    } finally {
      setBusy(false)
    }
  }
  if (!isAdmin) return null
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (o) setApp(defaultApp)
        onOpenChange(o)
      }}
      onClose={reset}
      title={secret ? 'Copy the secret now' : 'New API key'}
      description={secret ? 'It is shown only once. OpenOutbox keeps only a keyed hash of it.' : undefined}
      footer={
        secret ? (
          <Button variant="primary" onClick={() => { reset(); onOpenChange(false) }}>
            I have copied it
          </Button>
        ) : (
          <>
            <Button onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button variant="primary" type="submit" form="new-token" loading={busy} disabled={scopes.length === 0}>
              Create key
            </Button>
          </>
        )
      }
    >
      {secret ? (
        <SecretBox value={secret} label="Copy secret" note="Store it in your application's secret store. If it is lost, revoke the key and create a new one." />
      ) : (
        <form id="new-token" onSubmit={submit} className="space-y-4">
          <ErrorNote error={err} />
          <Field label="Application">
            {(id) => <Select id={id} value={app || defaultApp} onChange={setApp} options={apps.map((a) => ({ value: a, label: a }))} />}
          </Field>
          <Field label="Label" hint="Where the key is used, for example “billing service, production”.">
            {(id) => <Input id={id} maxLength={200} value={label} onChange={(e) => setLabel(e.target.value)} />}
          </Field>
          <div className="space-y-1.5">
            <p className="text-[13px] font-medium" id="mode-label">
              Mode
            </p>
            <Segmented
              aria-label="Mode"
              value={mode}
              onChange={setMode}
              options={[
                { value: 'test', label: 'Test' },
                { value: 'live', label: 'Live' },
              ]}
            />
            <p className="text-[13px] text-muted">
              {mode === 'live' ? 'Sends real mail to anyone.' : 'Sends only to the SES mailbox simulator and the allowed test addresses.'}
            </p>
          </div>
          <fieldset className="space-y-1.5">
            <legend className="text-[13px] font-medium">Scopes</legend>
            <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2 touch:grid-cols-1">
              {TOKEN_SCOPES.map((s) => (
                <label key={s} className="inline-flex items-center gap-2 text-[13px] touch:min-h-10">
                  <input
                    type="checkbox"
                    className="size-4 shrink-0 accent-[var(--accent)]"
                    checked={scopes.includes(s)}
                    onChange={(e) => setScopes((x) => (e.target.checked ? [...x, s] : x.filter((y) => y !== s)))}
                  />
                  <Mono className="text-ink">{s}</Mono>
                  <span className="text-muted">{scopeHint[s]}</span>
                </label>
              ))}
            </div>
          </fieldset>
        </form>
      )}
    </Dialog>
  )
}
