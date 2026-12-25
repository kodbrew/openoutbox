import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { LimitFields, SendingLimits, limitProblem, limitReason, limitWarning, parseLimit, smallDailyWarning } from '@/components/sending-rate'
import { WithSession } from '@/lib/session'
import type { Sending, SendingLimit, Session } from '@/lib/types'

const limit = (over: Partial<SendingLimit> = {}): SendingLimit => ({
  ses: 14,
  ses_unlimited: false,
  manual: null,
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
  relay_daily: 5000,
  rate_now: 14,
  limits: { revision: 1, rate: limit(rate), daily: limit({ ses: 50000, applied: 50000, queue: 50000, ...daily }) },
  usage: { app_sent_24h: 0, relay_sent_24h: 0, app_window_frees_at: null, relay_window_frees_at: null },
  ...over,
})
const html = (s: Sending, role: 'admin' | 'viewer' = 'admin') =>
  renderToStaticMarkup(
    <QueryClientProvider client={new QueryClient()}>
      <WithSession session={{ user: { role } } as Session}>
        <SendingLimits s={s} />
      </WithSession>
    </QueryClientProvider>,
  )

describe('sending limits', () => {
  it('gives the reason for every source', () => {
    const r = (l: Partial<SendingLimit>, ses = true) => limitReason('rate', limit(l), ses)
    expect(r({})).toBe('The SES limit, as it is.')
    expect(r({ source: 'setting', setting: 12, applied: 12 })).toBe('Set by OPENOUTBOX_MAX_RATE.')
    expect(r({ source: 'setting', setting: 50, capped: true })).toContain('above the SES limit')
    expect(r({ source: 'manual', manual: 5, applied: 5 })).toBe('Set by hand.')
    expect(r({ source: 'manual', manual: 50, capped: true })).toContain('above the SES limit')
    expect(r({ source: 'manual', manual: 5, ses: null })).toBe('The SES limit was never read: the manual value is used as it is.')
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
    expect(html(sending({ queue: 12, relay: 2 }, {}, { relay_enabled: true }))).toContain('Queue / relay')
  })

  it('offers changes to admins only, and the way back only from a manual value', () => {
    expect(html(sending())).toContain('Change')
    expect(html(sending())).not.toContain('Back to automatic')
    expect(html(sending({ source: 'manual', manual: 5, applied: 5 }))).toContain('Back to automatic')
    const viewer = html(sending({ source: 'manual', manual: 5, applied: 5 }), 'viewer')
    expect(viewer).not.toContain('<button')
    expect(viewer).toContain('5 / s')
  })

  it('says in one sentence what the relay keeps, and nothing without the relay', () => {
    const on = html(sending({ queue: 12, relay: 2 }, { queue: 45000, relay: 5000 }, { relay_enabled: true }))
    expect(on).toContain('Up to 2/s and 5,000/day of this is kept for the SMTP relay.')
    expect(on).not.toContain('OPENOUTBOX_RELAY')
    expect(html(sending())).not.toContain('SMTP relay')
  })

  it('warns when a daily value leaves the queue or the relay less than the largest message needs', () => {
    const w = (value: number | null, over: Partial<Sending> = {}, daily: Partial<SendingLimit> = {}) => smallDailyWarning(sending({}, daily, over), value)
    expect(w(49)).toBe(
      'With this value the queue may send to 49 recipients in 24 hours, so a message to more recipients than that (up to 50 are allowed) waits until the limit is raised.',
    )
    expect(w(50)).toBeNull()
    expect(w(null)).toBeNull()
    expect(w(40, { relay_enabled: true })).toContain('the queue may send to 20 recipients and the relay to 20 in 24 hours')
    expect(w(99, { relay_enabled: true })).toContain('50 recipients and the relay to 49')
    expect(w(100, { relay_enabled: true })).toBeNull()
    expect(w(60, { relay_enabled: true, relay_daily: 0 })).toBeNull() // the relay is stopped by its setting, not by this value
    expect(w(500, {}, { ses: 30 })).toContain('30 recipients')
    const fields = renderToStaticMarkup(
      <LimitFields kind="daily" l={limit()} mode="manual" onMode={() => {}} text="49" onText={() => {}} small={w(49)} />,
    )
    expect(fields).toContain('up to 50 are allowed')
  })

  it('refuses a number that can be read in two ways', () => {
    for (const bad of ['0,500', '1,500', '50,000', '1,5', '1.500', '50.000', '1,234.5', '1.234.567']) {
      expect(parseLimit(bad), bad).toBeNull()
      expect(limitProblem(bad), bad).toContain('Write 1500')
    }
    for (const good of ['1500', '1.5', '0.125', '0.5', '14.25', '']) expect(limitProblem(good), good).toBeNull()
  })

  it('reads numbers and leaves the rest to the server', () => {
    expect(parseLimit('12')).toBe(12)
    expect(parseLimit(' 1.5 ')).toBe(1.5)
    expect(parseLimit('50000')).toBe(50000)
    expect(parseLimit('-3')).toBe(-3)
    for (const bad of ['', '1,5', '12/s', 'NaN', '1e3', 'Infinity']) expect(parseLimit(bad)).toBeNull()
  })

  it('warns about a value above the SES limit, and shows a field error instead of the warning', () => {
    expect(limitWarning('rate', limit(), 14)).toBeNull()
    expect(limitWarning('rate', limit({ ses: null }), 500)).toBeNull()
    expect(limitWarning('rate', limit(), 20)).toContain('14 applies until SES raises it')
    const fields = (text: string, error?: string) =>
      renderToStaticMarkup(
        <LimitFields kind="rate" l={limit()} mode="manual" onMode={() => {}} text={text} onText={() => {}} error={error} />,
      )
    expect(fields('20')).toContain('Above the SES limit')
    expect(fields('0', 'The rate must be a number')).toContain('aria-invalid="true"')
    expect(fields('20')).toMatch(/class="[^"]*text-base/) // 16 px: iOS does not zoom in
  })
})
