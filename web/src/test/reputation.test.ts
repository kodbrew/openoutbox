import { describe, expect, it } from 'vitest'
import { duration, gateRule, resumeRule, snapshotRate, snapshotStopLine, stopReason } from '@/lib/reputation'
import type { Thresholds } from '@/lib/types'

const t: Thresholds = {
  min_sent: 100,
  bounce_stop: 0.04,
  complaint_stop: 0.0008,
  bounce_resume: 0.02,
  complaint_resume: 0.0005,
  min_paused_minutes: 120,
  auto_resume_every_hours: 168,
}

describe('reputation gate wording', () => {
  it('states the stop as "over" the stop lines and has no warning level', () => {
    const s = gateRule(t)
    expect(s).toContain('bounce rate is over 4%')
    expect(s).toContain('complaint rate over 0.08%')
    expect(s).toContain('resume lines (2% bounces, 0.05% complaints)')
    expect(s).toContain('at least 2 hours')
    expect(s).toContain('once in 7 days')
    expect(s.toLowerCase()).not.toContain('warn')
  })

  it('puts the stored reason codes in words', () => {
    expect(stopReason('bounce_rate', t)).toBe('the bounce rate was over 4%')
    expect(stopReason('complaint_rate', t)).toBe('the complaint rate was over 0.08%')
    expect(stopReason('bounce_rate_repeat', t)).toBe('the bounce rate was over 4%, again within 7 days of an automatic resume')
  })

  it('says a repeat stop waits for an admin', () => {
    expect(resumeRule('bounce_rate_repeat', t)).toMatch(/an admin resets it/)
    expect(resumeRule('bounce_rate', t)).toMatch(/resumes by itself after at least 2 hours/)
  })

  it('formats durations', () => {
    expect(duration(120)).toBe('2 hours')
    expect(duration(60)).toBe('1 hour')
    expect(duration(45)).toBe('45 minutes')
    expect(duration(7 * 24 * 60)).toBe('7 days')
  })
})

describe('stop snapshot', () => {
  const s = {
    sent: 820,
    bounced: 50,
    complained: 1,
    bounce_rate: 0.061,
    complaint_rate: 0.00122,
    window_hours: 24,
    min_sent: 100,
    bounce_stop: 0.04,
    complaint_stop: 0.0008,
  }
  it('names the rate that stopped it, as it was', () => {
    expect(snapshotRate('bounce_rate', s)).toBe('bounce rate 6.1% of 820 sent')
    expect(snapshotRate('complaint_rate_repeat', s)).toBe('complaint rate 0.12% of 820 sent')
    expect(snapshotStopLine('bounce_rate', s)).toBe('4%')
    expect(snapshotStopLine('complaint_rate', s)).toBe('0.08%')
  })
})
