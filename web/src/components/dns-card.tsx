import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { CircleCheck, Info, RefreshCw, TriangleAlert } from 'lucide-react'
import { ApiError, get, post, seg } from '@/lib/api'
import type { DnsRecord, Domain, DomainDns } from '@/lib/types'
import { relative } from '@/lib/format'
import { useIsAdmin } from '@/lib/session'
import { cn } from '@/lib/utils'
import { CopyButton } from './copy'
import { DomainStatusBadge, RecordStateBadge } from './status'
import { Button } from './ui/button'
import { Badge, ErrorNote, Note, Panel, PanelHeader, Skeleton } from './ui/misc'

export const dnsKey = (domain: string) => ['domain-dns', domain] as const

/** The domain's DNS lookup (records, and whether this server runs the domain checks). Shared by the card and the page. */
export const useDomainDns = (domain: string) =>
  useQuery({
    queryKey: dnsKey(domain),
    queryFn: () => get<DomainDns>(`/domains/${seg(domain)}/dns`),
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })

/**
 * The DNS setup card of one domain: every record it needs, with copy buttons and what public DNS has now.
 * The lookup is live DNS on the server, so it runs when the card opens and on "Check now" only (no polling).
 */
export function DnsCard({ domain, highlight }: { domain: string; highlight?: boolean }) {
  const isAdmin = useIsAdmin()
  const qc = useQueryClient()
  const q = useDomainDns(domain)
  const [checking, setChecking] = useState(false)
  const [checkError, setCheckError] = useState<unknown>(null)
  const [automationOff, setAutomationOff] = useState(false)

  const check = async () => {
    setChecking(true)
    setCheckError(null)
    try {
      const r = await post<{ domain: Domain }>(`/domains/${seg(domain)}/dns/check`)
      void qc.invalidateQueries({ queryKey: ['domains'] })
      await q.refetch()
      toast.success(r.domain.status === 'ready' ? `${domain} is ready` : `Checked ${domain}: ${r.domain.status}`)
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setAutomationOff(true)
      else setCheckError(e)
    } finally {
      setChecking(false)
    }
  }

  return (
    <DnsCardView
      domain={domain}
      data={q.data}
      error={q.error}
      loading={q.isFetching}
      highlight={highlight}
      canCheck={isAdmin}
      checking={checking}
      checkError={checkError}
      automationOff={automationOff || q.data?.automation === false}
      onCheck={check}
      onLookup={() => void q.refetch()}
    />
  )
}

function hostPart(name: string, domain: string) {
  if (name === domain) return '@'
  return name.endsWith('.' + domain) ? name.slice(0, -domain.length - 1) : name
}

function Value({ label, value, copyLabel }: { label: string; value: string; copyLabel: string }) {
  return (
    <div className="flex min-w-0 items-start gap-1">
      <div className="min-w-0 flex-1">
        <span className="sr-only">{label}: </span>
        <code className="font-mono text-[12.5px] break-all text-ink">{value}</code>
      </div>
      <CopyButton value={value} label={copyLabel} />
    </div>
  )
}

export function RecordRow({ r, domain }: { r: DnsRecord; domain: string }) {
  const host = hostPart(r.name, domain)
  return (
    <li className="grid grid-cols-1 gap-x-4 gap-y-2 px-4 py-3 sm:grid-cols-[4.5rem_minmax(0,1.1fr)_minmax(0,1.4fr)_6.5rem]" data-record={r.type + ' ' + r.name} data-state={r.status}>
      <div className="flex items-center gap-2 sm:block">
        <Badge tone="ink" className="font-mono">
          {r.type}
        </Badge>
        {r.purpose === 'mail_from' ? (
          <span className="text-xs text-muted sm:mt-1 sm:block">MAIL FROM</span>
        ) : (
          !r.required && <span className="text-xs text-muted sm:mt-1 sm:block">recommended</span>
        )}
      </div>
      <div className="min-w-0">
        <p className="mb-0.5 text-xs text-muted">Name</p>
        <Value label="Name" value={r.name} copyLabel={`Copy name of the ${r.type} record ${r.name}`} />
        {host !== r.name && <p className="mt-0.5 text-xs text-muted">Host only: <code className="font-mono">{host}</code></p>}
      </div>
      <div className="min-w-0">
        <p className="mb-0.5 text-xs text-muted">{r.type === 'MX' ? `Value · priority ${r.priority ?? 10}` : 'Value'}</p>
        <Value label="Value" value={r.value} copyLabel={`Copy value of the ${r.type} record ${r.name}`} />
        {r.status === 'differs' && r.current && r.current.length > 0 && (
          <p className="mt-1 text-xs text-rose" data-found>
            Found instead: <code className="font-mono break-all">{r.current.join(', ')}</code>
          </p>
        )}
        {r.status === 'in_use' && r.current && r.current.length > 0 && (
          <p className="mt-1 text-xs text-rose" data-in-use>
            Already at this name: <code className="font-mono break-all">{r.current.join(', ')}</code>
          </p>
        )}
      </div>
      <div className="sm:text-right">
        <RecordStateBadge state={r.status} />
      </div>
    </li>
  )
}

/** The MAIL FROM name already has records OpenOutbox does not own: another MX, or another SPF record. */
export function MailFromInUseNote({ d }: { d: Domain }) {
  const name = d.mail_from || (d.mail_from_label ? `${d.mail_from_label}.${d.domain}` : '')
  return (
    <Note tone="amber" icon={<TriangleAlert />} title={`${name} is already in use`}>
      <span data-mail-from-in-use>
        It has <code className="font-mono break-all">{d.mail_from_conflict}</code>. A MAIL FROM domain needs exactly one MX
        record, SES&apos;s, and one SPF record, and must not receive mail
        {d.dns_mode === 'auto' ? ', so OpenOutbox writes no record there' : ''}. Mail goes out with SES&apos;s default bounce
        domain meanwhile. Pick another MAIL FROM label, or remove those records.
      </span>
    </Note>
  )
}

export function DnsCardView({
  domain,
  data,
  error,
  loading,
  highlight,
  canCheck,
  checking,
  checkError,
  automationOff,
  onCheck,
  onLookup,
}: {
  domain: string
  data?: DomainDns
  error?: unknown
  loading?: boolean
  highlight?: boolean
  canCheck: boolean
  checking?: boolean
  checkError?: unknown
  automationOff?: boolean
  onCheck?: () => void
  onLookup?: () => void
}) {
  const recs = data?.records ?? []
  const required = recs.filter((r) => r.required)
  const okCount = required.filter((r) => r.status === 'ok').length
  const d = data?.domain
  const ready = d?.status === 'ready'
  // An admin set the status by hand (Set status, admin domain-set) while the records or SES say otherwise.
  const unchecked = ready && d?.detail === 'set by admin' && (!d.ses_identity || required.length === 0 || okCount < required.length)
  return (
    <Panel className={cn(highlight && 'border-accent/50 shadow-[0_0_0_3px_var(--accent-wash)]')}>
      <PanelHeader
        title={<span id={`dns-${domain}`}>DNS setup</span>}
        description={
          d ? (
            <>
              {required.length > 0 ? `${okCount} of ${required.length} required records found` : 'No records yet'}
              {data && <> · looked up {relative(data.checked_now)}</>}
            </>
          ) : (
            'Records to publish at your DNS provider'
          )
        }
        actions={
          <>
            {d && <DomainStatusBadge status={d.status} />}
            {canCheck && !automationOff ? (
              <Button size="sm" variant="primary" onClick={onCheck} loading={checking} disabled={!data}>
                <RefreshCw />
                Check now
              </Button>
            ) : (
              <Button size="sm" onClick={onLookup} loading={loading} disabled={!data && !error}>
                <RefreshCw />
                Look up again
              </Button>
            )}
          </>
        }
      />
      <div className="space-y-3 p-4" aria-labelledby={`dns-${domain}`}>
        <ErrorNote error={checkError} />
        {error ? (
          <ErrorNote error={error} />
        ) : !data ? (
          <div className="space-y-2" aria-busy="true">
            <Skeleton className="h-14" />
            <Skeleton className="h-14" />
            <Skeleton className="h-14" />
          </div>
        ) : (
          <>
            {ready && !unchecked && (
              <Note tone="ok" icon={<CircleCheck />} title="This domain is ready">
                Every required record is in place and SES has verified the domain. Applications can send from it.
              </Note>
            )}
            {unchecked && d && (
              <Note tone="amber" icon={<TriangleAlert />} title="Status set by admin; checks not passed">
                <span data-status-by-admin>
                  An admin set this domain to ready by hand, and applications send from it.{' '}
                  {!d.ses_identity ? 'There is no SES identity for it yet' : `${okCount} of ${required.length} required records are in place`}
                  .{' '}
                  {automationOff
                    ? 'This server runs no domain checks, so the status stays until an admin changes it.'
                    : d.check_only
                      ? 'The automatic checks set the status from SES; they never create or change its identity or records.'
                      : 'The next automatic check sets the status from SES and DNS again.'}
                </span>
              </Note>
            )}
            {d?.check_only && (
              <Note icon={<Info />} title="Only checked, never changed">
                <span data-check-only>
                  This domain was ready before OpenOutbox ran domain checks, or an admin set it ready. OpenOutbox only
                  checks it: it never creates or changes its SES identity and writes no DNS record for it, and its
                  status follows what SES reports.
                </span>
              </Note>
            )}
            {d?.identity_parent && (
              <Note icon={<Info />} title="Sends with its parent domain's identity">
                SES has verified a parent domain, and this domain sends under that identity. It needs no records of its
                own.
              </Note>
            )}
            {d?.dkim_external && (
              <Note icon={<Info />} title="Its own DKIM key">
                The identity signs with its own DKIM key (BYODKIM). SES checks its TXT record, so no DKIM CNAME is listed
                here.
              </Note>
            )}
            {d?.mail_from_conflict && <MailFromInUseNote d={d} />}
            {d?.identity_existing && (
              <Note icon={<Info />} title="This identity already existed in SES">
                OpenOutbox uses its current settings and changes them only when an admin changes the MAIL FROM setting
                of this domain
                {d.mail_from ? (
                  <>
                    : the MX and SPF records are for its MAIL FROM domain <code className="font-mono">{d.mail_from}</code>.
                  </>
                ) : (
                  <>. It has no custom MAIL FROM domain, so no MX or SPF record is needed.</>
                )}
              </Note>
            )}
            {d && !d.ses_identity && automationOff && !unchecked && (
              <Note tone="amber" icon={<Info />} title="No DKIM records yet">
                This server runs no domain checks, so it creates no SES identity. The three DKIM records (CNAME) appear
                here once a server that sends through SES has checked the domain.
              </Note>
            )}
            {d && !d.ses_identity && !automationOff && !d.check_only && !d.identity_parent && (
              <Note tone="amber" icon={<Info />} title="DKIM records come after the first check">
                OpenOutbox creates the SES identity at the domain's first check, usually within a minute. Its three DKIM
                records (CNAME) appear here then.
              </Note>
            )}
            <ul className="divide-y divide-rule rounded-md border border-rule" aria-label={`DNS records for ${domain}`}>
              {recs.map((r) => (
                <RecordRow key={r.type + r.name + r.value} r={r} domain={domain} />
              ))}
            </ul>
            {!ready && (
              <div className="rounded-md bg-wash px-4 py-3 text-[13px] text-ink-2">
                <p className="font-medium text-ink">What happens next</p>
                <ol className="mt-1 list-decimal space-y-0.5 pl-5">
                  <li>
                    Add each record at your DNS provider. Some providers want the host only (for example{' '}
                    <code className="font-mono">send</code>) instead of the full name.
                  </li>
                  {automationOff ? (
                    <li data-step="manual">
                      This server does not run domain checks (it does not send through SES). When every required record
                      shows <strong className="font-medium">ok</strong> here, an admin sets the status to{' '}
                      <strong className="font-medium">ready</strong> with <strong className="font-medium">Set status</strong>.
                      DNS changes can take minutes to a few hours to show; use <strong className="font-medium">Look up again</strong>.
                    </li>
                  ) : (
                    <li data-step="auto">
                      OpenOutbox looks the records up and asks SES about the domain about once a minute while it is
                      pending. When every required record shows <strong className="font-medium">ok</strong> and SES has
                      verified the domain, the status turns from <strong className="font-medium">pending</strong> to{' '}
                      <strong className="font-medium">ready</strong> by itself. DNS changes can take minutes to a few hours
                      to show.
                    </li>
                  )}
                </ol>
              </div>
            )}
          </>
        )}
      </div>
    </Panel>
  )
}
