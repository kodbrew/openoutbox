import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MailFromConsequences, MailFromInfo, MailFromStateBadge } from '@/components/mail-from'
import { mailFromDiffers, mailFromFor, mailFromLabelError } from '@/lib/mailfrom'
import type { Domain } from '@/lib/types'

const dom = (over: Partial<Domain> = {}): Domain => ({
  domain: 'acme.example',
  status: 'pending',
  detail: '',
  dns_mode: 'manual',
  checked_at: null,
  ready_since: null,
  ses_identity: true,
  mail_from: 'send.acme.example',
  mail_from_label: 'send',
  identity_existing: false,
  mail_from_status: 'success',
  mail_from_conflict: '',
  ...over,
})

describe('MAIL FROM label', () => {
  it('accepts one DNS label', () => {
    for (const l of ['send', 'bounce', 'mail-from', 'b1', 'a'.repeat(63)]) expect(mailFromLabelError('acme.example', l)).toBe('')
  })

  it('refuses the apex, dots, other characters and long names', () => {
    expect(mailFromLabelError('acme.example', '')).toContain('turn the custom MAIL FROM off')
    expect(mailFromLabelError('acme.example', 'a.b')).toContain('without dots')
    expect(mailFromLabelError('acme.example', '-x')).toContain('hyphen')
    expect(mailFromLabelError('acme.example', 'x-')).toContain('hyphen')
    expect(mailFromLabelError('acme.example', '_dmarc')).toContain('Lowercase letters')
    expect(mailFromLabelError('acme.example', 'Send')).toContain('Lowercase letters')
    expect(mailFromLabelError('acme.example', 'a'.repeat(64))).toContain('63')
    expect(mailFromLabelError('d'.repeat(250) + '.ex', 'ab')).toContain('253')
  })

  it('builds the MAIL FROM domain, none when off', () => {
    expect(mailFromFor('acme.example', 'bounce')).toBe('bounce.acme.example')
    expect(mailFromFor('acme.example', '')).toBe('')
  })
})

describe('MAIL FROM on the domain screen', () => {
  it('shows the identity value and explains it', () => {
    const html = renderToStaticMarkup(<MailFromInfo d={dom()} />)
    expect(html).toContain('send.acme.example')
    expect(html).toContain('Return-Path')
    expect(html).not.toContain('data-mail-from-differs')
  })

  it('says none when off', () => {
    expect(renderToStaticMarkup(<MailFromInfo d={dom({ mail_from: '', mail_from_label: '' })} />)).toContain('none (SES default)')
  })

  it('warns when an existing identity has another MAIL FROM than the setting', () => {
    const d = dom({ identity_existing: true, mail_from: 'bounce.acme.example' })
    expect(mailFromDiffers(d)).toBe(true)
    const html = renderToStaticMarkup(<MailFromInfo d={d} />)
    expect(html).toContain('data-mail-from-differs')
    expect(html).toContain('Saving the setting changes the identity')
    expect(mailFromDiffers(dom({ ses_identity: false, mail_from: 'send.acme.example', mail_from_label: 'rp' }))).toBe(false)
  })

  it('lists the records to publish for a manual domain', () => {
    const html = renderToStaticMarkup(
      <MailFromConsequences d={dom()} mode="custom" label="bounce" mxHost="feedback-smtp.eu-west-1.amazonses.com" />,
    )
    expect(html).toContain('Publish these records at your DNS provider first')
    expect(html).toContain('bounce.acme.example')
    expect(html).toContain('10 feedback-smtp.eu-west-1.amazonses.com')
    expect(html).toContain('v=spf1 include:amazonses.com ~all')
  })

  it('says Cloudflare writes them in auto mode, and that an existing identity is changed', () => {
    expect(renderToStaticMarkup(<MailFromConsequences d={dom({ dns_mode: 'auto' })} mode="custom" label="rp" />)).toContain(
      'writes these records in the Cloudflare zone',
    )
    expect(renderToStaticMarkup(<MailFromConsequences d={dom({ identity_existing: true })} mode="custom" label="rp" />)).toContain(
      'only thing OpenOutbox changes on it',
    )
  })

  it('explains turning it off, and that a new custom domain falls back to SES until verified', () => {
    const off = renderToStaticMarkup(<MailFromConsequences d={dom({ status: 'ready' })} mode="off" label="" />)
    expect(off).toContain('DMARC relies on DKIM alone')
    expect(off).not.toContain('default bounce domain')
    const custom = renderToStaticMarkup(<MailFromConsequences d={dom({ status: 'ready' })} mode="custom" label="rp" />)
    expect(custom).toContain("Until SES verifies the new MAIL FROM, mail uses SES&#x27;s default bounce domain.")
    expect(custom).not.toContain('stops sending')
    expect(custom).not.toContain('queue')
  })

  it('shows the SES state as a badge only, and offers a retry once SES gave up', () => {
    expect(renderToStaticMarkup(<MailFromStateBadge status="pending" />)).toContain('pending')
    expect(renderToStaticMarkup(<MailFromStateBadge status="failed" />)).toContain('failed')
    expect(renderToStaticMarkup(<MailFromStateBadge status="" />)).toBe('')
    const pending = renderToStaticMarkup(<MailFromInfo d={dom({ status: 'ready', mail_from_status: 'pending' })} />)
    expect(pending).toContain('data-mail-from-status="pending"')
    expect(pending).toContain('default bounce domain')
    expect(pending).not.toContain('Retry MAIL FROM setup')
    const failed = renderToStaticMarkup(<MailFromInfo d={dom({ status: 'ready', mail_from_status: 'failed' })} onRetry={() => {}} />)
    expect(failed).toContain('data-mail-from-failed')
    expect(failed).toContain('72 hours')
    expect(failed).toContain('Retry MAIL FROM setup')
    // A viewer sees the state but no retry.
    expect(renderToStaticMarkup(<MailFromInfo d={dom({ mail_from_status: 'failed' })} />)).not.toContain('Retry MAIL FROM setup')
    // No custom MAIL FROM: no state.
    expect(renderToStaticMarkup(<MailFromInfo d={dom({ mail_from: '', mail_from_label: '', mail_from_status: '' })} />)).not.toContain('pending')
  })

  it('shows no records for an invalid label', () => {
    expect(renderToStaticMarkup(<MailFromConsequences d={dom()} mode="custom" label="a.b" />)).not.toContain('Records for')
  })
})
