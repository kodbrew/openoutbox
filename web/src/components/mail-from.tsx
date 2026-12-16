import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { TriangleAlert } from 'lucide-react'
import { put, seg } from '@/lib/api'
import type { Domain } from '@/lib/types'
import { DEFAULT_MAIL_FROM_LABEL, mailFromDiffers, mailFromFor, mailFromLabelError } from '@/lib/mailfrom'
import { dnsKey } from './dns-card'
import { Confirm } from './confirm'
import { Field, Input } from './ui/field'
import { Mono, Note, Segmented } from './ui/misc'

/** The MAIL FROM row of the "About this domain" panel: what SES uses now, the setting, and what it is for. */
export function MailFromInfo({ d }: { d: Domain }) {
  const wanted = mailFromFor(d.domain, d.mail_from_label)
  return (
    <>
      {d.mail_from ? <Mono className="text-ink">{d.mail_from}</Mono> : <span className="text-muted">none (SES default)</span>}
      <p className="text-[12.5px] text-muted">
        The bounce address domain (Return-Path). Receivers check SPF on it, and SES takes bounces and complaints there. It
        is always a subdomain, never {d.domain} itself.
      </p>
      {mailFromDiffers(d) && (
        <p className="mt-1 text-[12.5px] text-amber" data-mail-from-differs>
          The setting asks for {wanted ? <Mono>{wanted}</Mono> : 'none'}, but the SES identity has{' '}
          {d.mail_from ? <Mono>{d.mail_from}</Mono> : 'none'}. Saving the setting changes the identity.
        </p>
      )}
    </>
  )
}

type Mode = 'custom' | 'off'

/** The records a MAIL FROM domain needs (the MX value comes from the DNS card when it is loaded). */
export function MailFromRecords({ name, mxHost }: { name: string; mxHost?: string }) {
  return (
    <ul className="divide-y divide-rule rounded-md border border-rule font-mono text-[12.5px]" aria-label={`Records for ${name}`}>
      <li className="flex flex-wrap gap-x-3 px-3 py-2">
        <span className="w-10 text-muted">MX</span>
        <span className="text-ink">{name}</span>
        <span className="text-ink-2">10 {mxHost || 'feedback-smtp.<region>.amazonses.com'}</span>
      </li>
      <li className="flex flex-wrap gap-x-3 px-3 py-2">
        <span className="w-10 text-muted">TXT</span>
        <span className="text-ink">{name}</span>
        <span className="text-ink-2">v=spf1 include:amazonses.com ~all</span>
      </li>
    </ul>
  )
}

/** What saving the setting does, in the domain's DNS mode. */
export function MailFromConsequences({ d, mode, label, mxHost }: { d: Domain; mode: Mode; label: string; mxHost?: string }) {
  const next = mode === 'custom' && !mailFromLabelError(d.domain, label) ? mailFromFor(d.domain, label) : ''
  const auto = d.dns_mode === 'auto'
  return (
    <div className="space-y-3">
      {mode === 'custom' ? (
        next && (
          <>
            <p className="text-ink-2">
              {auto
                ? 'OpenOutbox writes these records in the Cloudflare zone:'
                : 'Publish these records at your DNS provider first; SES looks for the MX record:'}
            </p>
            <MailFromRecords name={next} mxHost={mxHost} />
          </>
        )
      ) : (
        <p className="text-ink-2">
          Mail then leaves with SES's own MAIL FROM domain (amazonses.com). SPF passes for amazonses.com, not for{' '}
          {d.domain}, so DMARC relies on DKIM alone. No MX or SPF record is needed.
        </p>
      )}
      <p className="text-[13px] text-muted">
        {auto
          ? 'Saving changes the SES identity at once and checks the domain. '
          : d.identity_existing
            ? 'Saving changes the SES identity at once, although it existed before OpenOutbox: this setting is the only thing OpenOutbox changes on it. '
            : 'Saving changes the SES identity at once. '}
        Records of the previous MAIL FROM domain are not removed.
      </p>
      {d.status === 'ready' && mode === 'custom' && (
        <Note tone="amber" icon={<TriangleAlert />} title="The domain stops sending until SES sees the new setting">
          SES checks the MAIL FROM domain again. Until it passes, the domain is not ready and its mail waits in the queue.
        </Note>
      )}
    </div>
  )
}

/** Changes a domain's MAIL FROM setting (admins). */
export function MailFromDialog({ d, open, onOpenChange, mxHost }: { d: Domain; open: boolean; onOpenChange: (o: boolean) => void; mxHost?: string }) {
  const qc = useQueryClient()
  const [mode, setMode] = useState<Mode>(d.mail_from_label ? 'custom' : 'off')
  const [label, setLabel] = useState(d.mail_from_label || DEFAULT_MAIL_FROM_LABEL)
  const clean = label.trim().toLowerCase()
  const err = mode === 'custom' ? mailFromLabelError(d.domain, clean) : ''
  const unchanged = mode === 'custom' ? clean === d.mail_from_label && !mailFromDiffers(d) : d.mail_from_label === '' && !mailFromDiffers(d)
  return (
    <Confirm
      open={open}
      onOpenChange={(o) => {
        if (o) {
          setMode(d.mail_from_label ? 'custom' : 'off')
          setLabel(d.mail_from_label || DEFAULT_MAIL_FROM_LABEL)
        }
        onOpenChange(o)
      }}
      title={`MAIL FROM domain of ${d.domain}`}
      description="The domain in the bounce address of every message. A custom one lets SPF align with your From domain."
      confirmLabel="Save MAIL FROM"
      success="MAIL FROM saved"
      disabled={!!err || unchanged}
      onConfirm={async () => {
        await put(`/domains/${seg(d.domain)}/mail-from`, mode === 'custom' ? { enabled: true, label: clean } : { enabled: false })
        await Promise.all([qc.invalidateQueries({ queryKey: ['domains'] }), qc.invalidateQueries({ queryKey: dnsKey(d.domain) })])
      }}
    >
      <Segmented
        aria-label="Custom MAIL FROM"
        value={mode}
        onChange={setMode}
        options={[
          { value: 'custom', label: 'Custom MAIL FROM' },
          { value: 'off', label: 'Off (SES default)' },
        ]}
      />
      {mode === 'custom' && (
        <Field label="Label" error={err || undefined} hint="One DNS label. The default is send.">
          {(id) => (
            <div className="flex items-center gap-2">
              <Input
                id={id}
                value={label}
                onChange={(e) => setLabel(e.target.value)}
                aria-invalid={!!err}
                className="w-40 font-mono"
                autoComplete="off"
                spellCheck={false}
              />
              <Mono className="text-ink-2">.{d.domain}</Mono>
            </div>
          )}
        </Field>
      )}
      <MailFromConsequences d={d} mode={mode} label={clean} mxHost={mxHost} />
    </Confirm>
  )
}
