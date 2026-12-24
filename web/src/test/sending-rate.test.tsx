import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { SendingLimits, limitReason } from '@/components/sending-rate'
import type { Sending, SendingLimit } from '@/lib/types'

const limit = (over: Partial<SendingLimit> = {}): SendingLimit => ({
  ses: 14,
  ses_unlimited: false,
  setting: null,
  applied: 14,
  source: 'ses',
  capped: false,
  queue: 14,
  relay: 0,
  read_at: '2026-12-24T10:00:00Z',
  failed_at: null,
  ...over,
})

const sending = (rate: Partial<SendingLimit> = {}, daily: Partial<SendingLimit> = {}, over: Partial<Sending> = {}): Sending => ({
  state: 'normal',
  resume_at: null,
  warm_start: null,
  changed_at: '2026-12-24T10:00:00Z',
  manual_by: '',
  manual_reason: '',
  ses_sender: true,
  relay_enabled: false,
  rate_now: 14,
  limits: { rate: limit(rate), daily: limit({ ses: 50000, applied: 50000, queue: 50000, ...daily }) },
  usage: { app_sent_24h: 0, relay_sent_24h: 0, app_window_frees_at: null, relay_window_frees_at: null },
  ...over,
})
const html = (s: Sending) => renderToStaticMarkup(<SendingLimits s={s} />)

describe('sending limits', () => {
  it('gives the reason for every source', () => {
    const r = (l: Partial<SendingLimit>, ses = true) => limitReason('rate', limit(l), ses)
    expect(r({})).toBe('The SES limit, as it is.')
    expect(r({ source: 'setting', setting: 12, applied: 12 })).toBe('Set by OPENOUTBOX_MAX_RATE.')
    expect(r({ source: 'setting', setting: 50, capped: true })).toContain('above the SES limit')
    expect(r({ source: 'not_read', ses: null, applied: 1 })).toContain('1 per second until it is')
    expect(r({ source: 'setting', ses: null, setting: 12 })).toBe('The SES limit was never read: OPENOUTBOX_MAX_RATE is used as it is.')
    expect(r({ source: 'fixed', ses: null, applied: 12 }, false)).toContain('not sent through SES')
    expect(limitReason('daily', limit({ ses: null, ses_unlimited: true, applied: null }), true)).toContain('no daily limit')
    expect(limitReason('daily', limit({ source: 'setting', ses: null }), true)).toContain('OPENOUTBOX_ACCOUNT_DAILY applies until it is')
  })

  it('shows a failed read apart from a limit that was never read', () => {
    expect(html(sending({ failed_at: '2026-12-24T11:00:00Z' }))).toContain('The last value read stays in use.')
    const never = html(sending({ ses: null, source: 'not_read', applied: 1, read_at: null, failed_at: '2026-12-24T11:00:00Z' }))
    expect(never).toContain('ses:GetAccount')
    expect(never).toContain('Never')
    expect(html(sending())).not.toContain('failed')
  })

  it('shows the rate at this moment, and the relay only when it is on', () => {
    const warm = html(sending({}, {}, { state: 'warmup', rate_now: 4 }))
    expect(warm).toContain('4 / s')
    expect(warm).toContain('warming up')
    expect(warm).not.toContain('relay share')
    expect(html(sending({ queue: 12, relay: 2 }, {}, { relay_enabled: true }))).toContain('Queue and relay share it')
  })
})
