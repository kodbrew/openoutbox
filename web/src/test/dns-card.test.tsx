import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { DnsCardView } from '@/components/dns-card'
import { explainMode } from '@/routes/domains'
import type { DnsRecord, DomainDns } from '@/lib/types'

const rec = (r: Partial<DnsRecord> & Pick<DnsRecord, 'type' | 'name' | 'value' | 'status'>): DnsRecord => ({
  required: r.purpose === undefined || r.purpose === 'dkim',
  purpose: 'dkim',
  ...r,
})

function dns(over: Partial<DomainDns['domain']> = {}, records?: DnsRecord[], automation = true): DomainDns {
  return {
    domain: {
      domain: 'mail.example',
      status: 'pending',
      detail: '',
      dns_mode: 'manual',
      checked_at: null,
      ready_since: null,
      ses_identity: true,
      mail_from: 'send.mail.example',
      mail_from_label: 'send',
      identity_existing: false,
      mail_from_status: 'success',
      mail_from_conflict: '',
      ...over,
    },
    records: records ?? [
      rec({ type: 'CNAME', name: 'a._domainkey.mail.example', value: 'a.dkim.amazonses.com', status: 'ok' }),
      rec({ type: 'CNAME', name: 'b._domainkey.mail.example', value: 'b.dkim.amazonses.com', status: 'missing' }),
      rec({ type: 'CNAME', name: 'c._domainkey.mail.example', value: 'c.dkim.amazonses.com', status: 'ok' }),
      rec({ type: 'MX', name: 'send.mail.example', value: 'feedback-smtp.eu-central-1.amazonses.com', priority: 10, status: 'ok', purpose: 'mail_from' }),
      rec({
        type: 'TXT',
        name: 'send.mail.example',
        value: 'v=spf1 include:amazonses.com ~all',
        status: 'differs',
        purpose: 'mail_from',
        current: ['v=spf1 include:_spf.example.net ~all'],
      }),
      rec({ type: 'TXT', name: '_dmarc.mail.example', value: 'v=DMARC1; p=none;', status: 'missing', purpose: 'dmarc' }),
    ],
    automation,
    checked_now: new Date().toISOString(),
  }
}

const render = (props: Partial<Parameters<typeof DnsCardView>[0]> = {}) =>
  renderToStaticMarkup(<DnsCardView domain="mail.example" data={dns()} canCheck {...props} />)

const rowOf = (html: string, record: string) => {
  const i = html.indexOf(`data-record="${record}"`)
  expect(i).toBeGreaterThan(-1)
  return html.slice(i, html.indexOf('</li>', i))
}

describe('DNS setup card', () => {
  it('lists every record with its own state', () => {
    const html = render()
    expect(rowOf(html, 'CNAME a._domainkey.mail.example')).toContain('data-state="ok"')
    expect(rowOf(html, 'CNAME b._domainkey.mail.example')).toContain('data-state="missing"')
    expect(rowOf(html, 'MX send.mail.example')).toContain('priority 10')
    expect(rowOf(html, 'TXT _dmarc.mail.example')).toContain('recommended')
    // Only the DKIM records are required: the MAIL FROM ones never hold the domain back.
    expect(rowOf(html, 'MX send.mail.example')).toContain('MAIL FROM')
    expect(rowOf(html, 'MX send.mail.example')).not.toContain('recommended')
    expect(html).toContain('2 of 3 required records found')
  })

  it('shows the found value of a record that differs', () => {
    const row = rowOf(render(), 'TXT send.mail.example')
    expect(row).toContain('data-state="differs"')
    expect(row).toContain('data-found')
    expect(row).toContain('v=spf1 include:_spf.example.net ~all')
  })

  it('has a copy button for the name and the value of every record', () => {
    const row = rowOf(render(), 'CNAME b._domainkey.mail.example')
    expect(row).toContain('Copy name of the CNAME record b._domainkey.mail.example')
    expect(row).toContain('Copy value of the CNAME record b._domainkey.mail.example')
  })

  it('explains what happens next while pending, and says ready when ready', () => {
    expect(render()).toContain('What happens next')
    const ready = render({ data: dns({ status: 'ready' }) })
    expect(ready).toContain('This domain is ready')
    expect(ready).not.toContain('What happens next')
  })

  it('offers Check now to admins and only a new lookup to viewers', () => {
    expect(render()).toContain('Check now')
    const viewer = render({ canCheck: false })
    expect(viewer).not.toContain('Check now')
    expect(viewer).toContain('Look up again')
  })

  it('without domain checks (log sender), says an admin sets the status, not that it turns ready by itself', () => {
    const html = render({ automationOff: true })
    expect(html).not.toContain('Check now')
    expect(html).toContain('data-step="manual"')
    expect(html).not.toContain('data-step="auto"')
    expect(html).not.toContain('by itself')
  })

  it('with domain checks (SES), says the status turns ready by itself', () => {
    const html = render()
    expect(html).toContain('data-step="auto"')
    expect(html).not.toContain('data-step="manual"')
    expect(html).not.toContain('does not run domain checks')
  })

  it('notes an identity that already existed in SES', () => {
    const html = render({ data: dns({ identity_existing: true, mail_from: 'bounce.mail.example' }) })
    expect(html).toContain('This identity already existed in SES')
    expect(html).toContain('bounce.mail.example')
    const none = render({ data: dns({ identity_existing: true, mail_from: '' }) })
    expect(none).toContain('no custom MAIL FROM domain')
  })

  it('notes a check-only domain, a parent identity and BYODKIM, and promises no identity for them', () => {
    const kept = render({ data: dns({ check_only: true, ses_identity: false }, []) })
    expect(kept).toContain('data-check-only')
    expect(kept).not.toContain('DKIM records come after the first check')
    const parent = render({ data: dns({ identity_parent: true, ses_identity: false }, []) })
    expect(parent).toContain("Sends with its parent domain&#x27;s identity")
    expect(parent).not.toContain('DKIM records come after the first check')
    expect(render({ data: dns({ dkim_external: true }) })).toContain('Its own DKIM key')
  })

  it('says the DKIM records come after the first check when there is no identity yet', () => {
    expect(render({ data: dns({ ses_identity: false }, []) })).toContain('DKIM records come after the first check')
    // Without domain checks no identity is ever created here: do not promise one.
    const off = render({ data: dns({ ses_identity: false }, []), automationOff: true })
    expect(off).not.toContain('DKIM records come after the first check')
    expect(off).toContain('No DKIM records yet')
  })

  it('shows a loading state before the lookup answers', () => {
    expect(render({ data: undefined })).toContain('aria-busy="true"')
  })

  it('warns when the MAIL FROM name is already in use, and marks its records', () => {
    const recs = [
      rec({ type: 'CNAME', name: 'a._domainkey.mail.example', value: 'a.dkim.amazonses.com', status: 'ok' }),
      rec({
        type: 'MX',
        name: 'send.mail.example',
        value: 'feedback-smtp.eu-central-1.amazonses.com',
        priority: 10,
        status: 'in_use',
        purpose: 'mail_from',
        current: ['aspmx.l.google.com'],
      }),
    ]
    const conflict = 'MX aspmx.l.google.com'
    const manual = render({ data: dns({ mail_from_conflict: conflict }, recs) })
    expect(manual).toContain('send.mail.example is already in use')
    expect(manual).toContain('data-mail-from-in-use')
    expect(manual).toContain(conflict)
    expect(manual).not.toContain('writes no record there')
    expect(rowOf(manual, 'MX send.mail.example')).toContain('data-in-use')
    expect(rowOf(manual, 'MX send.mail.example')).toContain('in use')
    expect(render({ data: dns({ mail_from_conflict: conflict, dns_mode: 'auto' }, recs) })).toContain('writes no record there')
    expect(render()).not.toContain('data-mail-from-in-use')
  })

  it('does not call a domain an admin set to ready checked when the checks say otherwise', () => {
    const byAdmin = render({ data: dns({ status: 'ready', detail: 'set by admin' }) })
    expect(byAdmin).toContain('Status set by admin; checks not passed')
    expect(byAdmin).toContain('2 of 3 required records are in place')
    expect(byAdmin).not.toContain('This domain is ready')
    expect(byAdmin).toContain('The next automatic check')
    const noIdentity = render({ data: dns({ status: 'ready', detail: 'set by admin', ses_identity: false }, []), automationOff: true })
    expect(noIdentity).toContain('There is no SES identity for it yet')
    expect(noIdentity).toContain('runs no domain checks')
    expect(noIdentity).not.toContain('DKIM records come after the first check')
    // Every check passed: the plain ready note, whoever set it.
    const ok = [rec({ type: 'CNAME', name: 'a._domainkey.mail.example', value: 'a.dkim.amazonses.com', status: 'ok' })]
    expect(render({ data: dns({ status: 'ready', detail: 'set by admin' }, ok) })).toContain('This domain is ready')
    expect(render({ data: dns({ status: 'ready', detail: '' }, ok) })).not.toContain('data-status-by-admin')
  })
})

describe('the DNS mode line of the domain page', () => {
  it('does not promise a first check on a server that runs none', () => {
    expect(explainMode('', false)).toContain('Decided at the first check')
    expect(explainMode('', true)).not.toContain('first check')
    expect(explainMode('', true)).toContain('runs no domain checks')
    expect(explainMode('manual', true)).not.toContain('OpenOutbox checks them')
    expect(explainMode('auto', true)).toContain('writes no records')
  })
})
