import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Globe, Pencil, Plus, Send, SlidersHorizontal, TriangleAlert } from 'lucide-react'
import { put, seg } from '@/lib/api'
import { AdminOnly, useIsAdmin } from '@/lib/session'
import { useApps, useDomains, domainOf } from '@/lib/queries'
import type { Domain, DomainDns, DomainStatus } from '@/lib/types'
import { dateTime, plural, relative } from '@/lib/format'
import { BackLink, PageHeader } from '@/components/shell'
import { Table, TableSkeleton, Td, Th, Tr } from '@/components/table'
import { DnsCard, dnsKey, useDomainDns } from '@/components/dns-card'
import { MailFromDialog, MailFromInfo, MailFromRetryDialog } from '@/components/mail-from'
import { DomainRatesPanel, PurposeAdvice, PurposeDialog } from '@/components/domain-purpose'
import { purposeLabel } from '@/lib/purpose'
import { TestSendDialog } from '@/components/test-send'
import { DomainStatusBadge } from '@/components/status'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { Dialog } from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/field'
import { Select } from '@/components/ui/select'
import { Address, Badge, Clamp, Empty, ErrorNote, Note, Panel, PanelHeader, ReadError, Skeleton } from '@/components/ui/misc'

/** A domain's status detail in plain words. */
/** brief: the reason alone, for a list; what to do about it is on the domain's page. */
export function explainDetail(detail: string, brief = false): string {
  if (!detail) return ''
  const [code, arg] = detail.split(/:(.*)/s)
  switch (code) {
    case 'dns_missing':
      return `DNS record missing: ${arg}`
    case 'dns_differs':
      return `DNS record has another value: ${arg}`
    case 'dns_conflict':
      return `A DNS record on Cloudflare has other content and was not overwritten: ${arg}`
    case 'dkim_pending':
      return 'Waiting for SES to see the DKIM records'
    case 'mail_from_pending':
      return 'Waiting for SES to see the MAIL FROM records'
    case 'verification_pending':
      return 'Waiting for SES to verify the domain'
    case 'mail_from_rejects':
      return (
        'SES refuses to send until the custom MAIL FROM succeeds' +
        (brief ? '' : ': its setting says REJECT_MESSAGE. Publish its MX record, or change the MAIL FROM behavior in SES to "use default MAIL FROM" (USE_DEFAULT_VALUE)')
      )
    case 'identity_missing':
      return 'SES has no identity for this domain or a parent domain, and OpenOutbox creates none for a domain it only checks'
    case 'not_in_cloudflare':
      return 'The domain is no longer in the Cloudflare account'
    case 'set by admin':
      return 'Status set by an admin'
    default:
      return detail
  }
}

/** What the DNS mode means here; checksOff: this server runs no domain checks (no SES sending), whatever the mode. */
export function explainMode(m: Domain['dns_mode'], checksOff: boolean): string {
  if (checksOff) {
    const off = 'This server runs no domain checks (they run with OPENOUTBOX_SENDER=ses)'
    if (m === 'auto') return `${off}: it writes no records in the Cloudflare zone, and the status stays as an admin sets it.`
    if (m === 'manual') return `You publish the records. ${off}, so the status stays as an admin sets it.`
    return `${off}: nothing decides the mode or writes records, and the status stays as an admin sets it.`
  }
  if (m === 'auto') return 'OpenOutbox writes the records in the Cloudflare zone.'
  if (m === 'manual') return 'You publish the records; OpenOutbox checks them.'
  return 'Decided at the first check: Cloudflare when the zone is in the account, manual otherwise.'
}

const modeLabel = (m: Domain['dns_mode']) => (m === 'auto' ? 'Cloudflare' : m === 'manual' ? 'Manual' : 'Not decided')

export function DomainsPage() {
  const q = useDomains()
  const apps = useApps()
  const navigate = useNavigate()
  const [adding, setAdding] = useState(false)
  const usedBy = (d: string) => (apps.data ?? []).filter((a) => (a.sender_rules ?? []).some((r) => domainOf(r) === d)).map((a) => a.slug)
  const needing = (q.data ?? []).filter((d) => d.dns_mode !== 'auto' && d.status !== 'ready' && d.status !== 'external')
  return (
    <>
      <PageHeader
        title="Domains"
        description="Sender domains and their SES identity. Mail goes out only from ready domains."
        actions={
          <AdminOnly>
            <Button variant="primary" onClick={() => setAdding(true)}>
              <Plus /> Add domain
            </Button>
          </AdminOnly>
        }
      />
      {needing.length > 0 && (
        <Note
          tone="amber"
          icon={<TriangleAlert />}
          className="mb-5"
          title={`${plural(needing.length, 'domain needs', 'domains need')} DNS records`}
          action={
            needing.length === 1 ? (
              <Button size="sm" variant="primary" asChild>
                <Link to="/domains/$domain" params={{ domain: needing[0].domain }}>
                  Open DNS setup
                </Link>
              </Button>
            ) : undefined
          }
        >
          These domains are not on Cloudflare: publish their records at your DNS provider. Each domain's page lists them.
        </Note>
      )}
      <Panel>
        <ReadError q={q} />
        {q.isLoadingError ? null : !q.data ? (
          <TableSkeleton
            columns={[
              { label: 'Domain', cell: 'title', bar: 'w-36' },
              { label: 'Status', cell: 'status', shape: 'badge' },
              { label: 'DNS', bar: 'w-16' },
              { label: 'Detail', bar: 'w-40' },
              { label: 'Used by', bar: 'w-20' },
              { label: 'Checked', bar: 'w-16' },
            ]}
          />
        ) : q.data.length === 0 ? (
          <Empty icon={<Globe />} title="No domains yet">
            A domain appears here when an admin adds it, or when an application registers a sender through the API.
          </Empty>
        ) : (
          <Table>
            <thead>
              <tr role="row">
                <Th>Domain</Th>
                <Th>Status</Th>
                <Th>DNS</Th>
                <Th>Detail</Th>
                <Th>Used by</Th>
                <Th>Checked</Th>
              </tr>
            </thead>
            <tbody>
              {q.data.map((d) => (
                <Tr key={d.domain} onClick={() => navigate({ to: '/domains/$domain', params: { domain: d.domain } })}>
                  <Td cell="title">
                    <Link to="/domains/$domain" params={{ domain: d.domain }} className="tap touch:inline-block font-mono text-[13px] font-medium hover:underline" onClick={(e) => e.stopPropagation()}>
                      <Address>{d.domain}</Address>
                    </Link>
                  </Td>
                  <Td cell="status">
                    <DomainStatusBadge status={d.status} />
                  </Td>
                  <Td label="DNS">
                    <div className="flex flex-wrap gap-x-2 gap-y-1 @5xl/table:flex-nowrap">
                      <span className="whitespace-nowrap">{modeLabel(d.dns_mode)}</span>
                      {d.dns_mode !== 'auto' && d.status !== 'ready' && d.status !== 'external' && <Badge tone="amber">DNS needed</Badge>}
                    </div>
                  </Td>
                  <Td label="Detail" className="min-w-44 text-[13px] text-muted wrap-anywhere">
                    {(d.detail || d.status === 'ready') && <Clamp className="line-clamp-3">{explainDetail(d.detail, true) || `Ready since ${relative(d.ready_since)}`}</Clamp>}
                  </Td>
                  <Td label="Used by" className="min-w-32 @5xl/table:min-w-44 text-[13px] text-ink-2 wrap-anywhere">
                    <Clamp>{usedBy(d.domain).join(', ') || <span className="text-muted">—</span>}</Clamp>
                  </Td>
                  <Td label="Checked" className="whitespace-nowrap text-muted">{relative(d.checked_at)}</Td>
                </Tr>
              ))}
            </tbody>
          </Table>
        )}
      </Panel>
      <AddDomain open={adding} onOpenChange={setAdding} />
    </>
  )
}

function AddDomain({ open, onOpenChange }: { open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const d = name.trim().toLowerCase().replace(/\.$/, '')
    setBusy(true)
    setErr(null)
    try {
      await put(`/domains/${seg(d)}/status`, { status: 'pending' })
      await qc.invalidateQueries({ queryKey: ['domains'] })
      onOpenChange(false)
      navigate({ to: '/domains/$domain', params: { domain: d }, search: { new: true } })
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
      onClose={() => {
        setName('')
        setErr(null)
      }}
      title="Add a sender domain"
      description="OpenOutbox sets up its SES identity at the first check. You then see the DNS records to publish."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="add-domain" loading={busy}>
            Add domain
          </Button>
        </>
      }
    >
      <form id="add-domain" onSubmit={submit} className="space-y-4">
        <ErrorNote error={err} />
        <Field label="Domain" hint="For example example.com or mail.example.com. An application also needs a sender rule for it.">
          {(id) => <Input id={id} required autoFocus placeholder="example.com" value={name} onChange={(e) => setName(e.target.value)} className="font-mono" />}
        </Field>
      </form>
    </Dialog>
  )
}

const statusOptions: { value: DomainStatus; label: string; hint: string }[] = [
  { value: 'pending', label: 'pending', hint: 'Not sending; the checks set it up and look again.' },
  { value: 'verifying', label: 'verifying', hint: 'Not sending; waiting for SES.' },
  { value: 'ready', label: 'ready', hint: 'Sending allowed.' },
  { value: 'broken', label: 'broken', hint: 'Not sending; something needs a person.' },
  { value: 'external', label: 'external', hint: 'Not sending; managed outside OpenOutbox.' },
]

export function DomainPage() {
  const { domain } = useParams({ from: '/app/domains/$domain' })
  const search = useSearch({ from: '/app/domains/$domain' })
  const q = useDomains()
  const apps = useApps()
  const qc = useQueryClient()
  const [statusOpen, setStatusOpen] = useState(false)
  const [mailFromOpen, setMailFromOpen] = useState(false)
  const [retryOpen, setRetryOpen] = useState(false)
  const [purposeOpen, setPurposeOpen] = useState(false)
  const [testing, setTesting] = useState(false)
  // false: this server runs no domain checks (no SES sending), so nothing decides the DNS mode or creates the identity.
  const checksOff = useDomainDns(domain).data?.automation === false
  const isAdmin = useIsAdmin()
  const [status, setStatus] = useState<DomainStatus>('pending')
  const d = q.data?.find((x) => x.domain === domain)
  const users = (apps.data ?? []).filter((a) => (a.sender_rules ?? []).some((r) => domainOf(r) === domain))
  const manualNotReady = d && d.dns_mode !== 'auto' && d.status !== 'ready'

  return (
    <>
      <PageHeader
        back={<BackLink to="/domains">Domains</BackLink>}
        title={<span className="font-mono">{domain}</span>}
        description={d ? explainDetail(d.detail) || (d.status === 'ready' ? `Ready since ${dateTime(d.ready_since)}` : undefined) : undefined}
        actions={
          <>
            {d && <DomainStatusBadge status={d.status} />}
            <AdminOnly>
              <Button disabled={!d || !apps.data} onClick={() => setTesting(true)}>
                <Send /> Send test email
              </Button>
              <Button
                disabled={!d}
                onClick={() => {
                  setStatus(d?.status ?? 'pending')
                  setStatusOpen(true)
                }}
              >
                <SlidersHorizontal /> Set status
              </Button>
            </AdminOnly>
          </>
        }
      />
      <ReadError q={q} className="p-0 pb-5" />
      {q.data && !d && <ErrorNote error="There is no domain with this name." />}
      {search.new && d && (
        <Note icon={<Globe />} className="mb-5" title={`${domain} was added`}>
          {d.dns_mode === 'auto'
            ? 'Its zone is on Cloudflare: OpenOutbox writes the records itself. Watch the status below.'
            : checksOff
              ? 'This server runs no domain checks, so it creates no SES identity and no DKIM records for it. Set the domain up from a server that sends through SES, or set its status by hand.'
              : 'Publish the records below at your DNS provider. The DKIM records appear after the first check, usually within a minute.'}
        </Note>
      )}
      <div className="grid grid-cols-1 gap-5 xl:grid-cols-[minmax(0,1fr)_300px]">
        <div className="min-w-0 space-y-5">
          {d ? <DnsCard domain={domain} highlight={search.new || manualNotReady} /> : !q.data ? <Skeleton className="h-64" /> : null}
          {d && apps.data && <PurposeAdvice d={d} apps={apps.data} />}
          {d && <DomainRatesPanel domain={domain} />}
        </div>
        <Panel className="self-start">
          <PanelHeader title="About this domain" />
          {d ? (
            <dl className="space-y-3 px-4 py-4 text-[13.5px]">
              <div>
                <dt className="text-xs text-muted">DNS mode</dt>
                <dd>
                  {checksOff && !d.dns_mode ? 'None' : modeLabel(d.dns_mode)}
                  <p className="text-[12.5px] text-muted">
                    {explainMode(d.dns_mode, checksOff)}
                  </p>
                </dd>
              </div>
              <div>
                <dt className="flex items-center justify-between text-xs text-muted">
                  Purpose
                  <AdminOnly>
                    <Button size="sm" variant="ghost" className="-my-1 h-6 px-1.5 touch:my-0" onClick={() => setPurposeOpen(true)}>
                      <Pencil /> Change
                    </Button>
                  </AdminOnly>
                </dt>
                <dd>
                  <span data-purpose={d.purpose || 'unset'}>{purposeLabel(d.purpose)}</span>
                  <p className="text-[12.5px] text-muted">A hint for the guidance on this page; sending does not change.</p>
                </dd>
              </div>
              <div>
                <dt className="text-xs text-muted">SES identity</dt>
                <dd>
                  {d.ses_identity ? (d.identity_existing ? 'Existed before; used as it is' : 'Created by OpenOutbox') : 'Not created yet'}
                </dd>
              </div>
              <div>
                <dt className="flex items-center justify-between text-xs text-muted">
                  MAIL FROM domain
                  <AdminOnly>
                    <Button size="sm" variant="ghost" className="-my-1 h-6 px-1.5 touch:my-0" onClick={() => setMailFromOpen(true)}>
                      <Pencil /> Change
                    </Button>
                  </AdminOnly>
                </dt>
                <dd>
                  <MailFromInfo d={d} onRetry={isAdmin ? () => setRetryOpen(true) : undefined} />
                </dd>
              </div>
              <div>
                <dt className="text-xs text-muted">Last check</dt>
                <dd>{dateTime(d.checked_at)}</dd>
              </div>
              <div>
                <dt className="text-xs text-muted">Used by</dt>
                <dd>
                  {users.length === 0 ? (
                    <span className="text-muted">No application has a sender rule for it.</span>
                  ) : (
                    users.map((a) => (
                      <Link key={a.slug} to="/apps/$slug" params={{ slug: a.slug }} className="mr-2 text-accent hover:underline touch:inline-block touch:py-2.5">
                        {a.name || a.slug}
                      </Link>
                    ))
                  )}
                </dd>
              </div>
            </dl>
          ) : (
            <div className="p-4">
              <Skeleton className="h-40" />
            </div>
          )}
        </Panel>
      </div>
      {d && <MailFromRetryDialog d={d} open={retryOpen} onOpenChange={setRetryOpen} />}
      {d && <PurposeDialog d={d} open={purposeOpen} onOpenChange={setPurposeOpen} />}
      {d && apps.data && <TestSendDialog apps={users} domain={domain} open={testing} onOpenChange={setTesting} />}
      {d && (
        <MailFromDialog
          d={d}
          open={mailFromOpen}
          onOpenChange={setMailFromOpen}
          mxHost={qc.getQueryData<DomainDns>(dnsKey(domain))?.records.find((r) => r.type === 'MX')?.value}
        />
      )}
      <Confirm
        open={statusOpen}
        onOpenChange={setStatusOpen}
        title={`Set the status of ${domain}`}
        description="Only ready domains send. Use this to stop sending from a domain, or to mark a domain you manage by hand."
        confirmLabel="Set status"
        danger={status !== 'ready'}
        success="Status changed"
        disabled={status === d?.status}
        onConfirm={async () => {
          await put(`/domains/${seg(domain)}/status`, { status })
          await qc.invalidateQueries({ queryKey: ['domains'] })
          await qc.invalidateQueries({ queryKey: ['domain-dns', domain] })
          toast.message('The next automatic check may change the status again.')
        }}
      >
        <Field label="Status">
          {(id) => <Select id={id} value={status} onChange={setStatus} options={statusOptions} />}
        </Field>
        <p className="text-[13px] text-muted">
          While the domain checks run, the next check sets the status from SES and DNS again (within minutes while it is
          not ready, every 6 hours once ready). To stop an application for good, remove its sender rule.
        </p>
      </Confirm>
    </>
  )
}
