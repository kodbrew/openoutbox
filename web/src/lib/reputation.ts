// The reputation gate in plain words, matching internal/store/events.go (Reputation):
// - stop: over the last 24 hours, with at least min_sent live messages sent, the bounce rate is more than bounce_stop or
//   the complaint rate more than complaint_stop;
// - resume by itself: stopped for at least min_paused, the 24-hour rates are back at or under the stop lines, and the two
//   hourly windows before the last hour were under the resume lines; at most once per auto_resume_every, after that
//   (reason "..._repeat") an admin resets it.
// There is no warning state: below the stop line an application sends normally.

import { number, percent } from './format'
import type { ReputationSnapshot, Thresholds } from './types'

export function duration(minutes: number) {
  if (minutes % (24 * 60) === 0 && minutes >= 24 * 60) {
    const d = minutes / (24 * 60)
    return `${d} day${d === 1 ? '' : 's'}`
  }
  if (minutes % 60 === 0 && minutes >= 60) {
    const h = minutes / 60
    return `${h} hour${h === 1 ? '' : 's'}`
  }
  return `${minutes} minutes`
}

export const isRepeat = (reason: string) => reason.endsWith('_repeat')

/** The stored stop reason (bounce_rate, complaint_rate, either with _repeat) in words. Other text is shown as is. */
export function stopReason(reason: string, t?: Thresholds): string {
  const base = reason.replace(/_repeat$/, '')
  let s: string
  if (base === 'bounce_rate') s = t ? `the bounce rate was over ${percent(t.bounce_stop)}` : 'the bounce rate was over the stop line'
  else if (base === 'complaint_rate')
    s = t ? `the complaint rate was over ${percent(t.complaint_stop)}` : 'the complaint rate was over the stop line'
  else s = reason || 'its bounce or complaint rate was over the stop line'
  if (isRepeat(reason))
    s += `, again within ${t ? duration(t.auto_resume_every_hours * 60) : 'a week'} of an automatic resume`
  return s
}

/** What happens next for a stopped application. */
export function resumeRule(reason: string, t?: Thresholds): string {
  if (isRepeat(reason)) return 'It does not resume by itself this time: an admin resets it.'
  if (!t) return 'It resumes by itself once the rates allow it.'
  return (
    `It resumes by itself after at least ${duration(t.min_paused_minutes)}, once the 24-hour rates are back under the ` +
    `stop lines and two hourly windows were under the resume lines (${percent(t.bounce_resume)} bounces, ` +
    `${percent(t.complaint_resume)} complaints).`
  )
}

/** The gate's rule for the reputation panel. */
export function gateRule(t: Thresholds): string {
  return (
    `Live mail only. An application with at least ${t.min_sent} sent messages in 24 hours is stopped when its bounce ` +
    `rate is over ${percent(t.bounce_stop)} or its complaint rate over ${percent(t.complaint_stop)}. A stop lifts by ` +
    `itself after at least ${duration(t.min_paused_minutes)}, once the rates are back under those lines and two hourly ` +
    `windows were under the resume lines (${percent(t.bounce_resume)} bounces, ${percent(t.complaint_resume)} ` +
    `complaints), at most once in ${duration(t.auto_resume_every_hours * 60)}; after that an admin resets it.`
  )
}

/** The rate that stopped an application, from the snapshot kept with the stop: "bounce rate 6.1% of 820 sent". */
export function snapshotRate(reason: string, s: ReputationSnapshot): string {
  const complaint = reason.replace(/_repeat$/, '') === 'complaint_rate'
  const rate = complaint ? `complaint rate ${percent(s.complaint_rate)}` : `bounce rate ${percent(s.bounce_rate)}`
  return `${rate} of ${number(s.sent)} sent`
}

/** The stop line of the rate that stopped it, as it was at the stop. */
export function snapshotStopLine(reason: string, s: ReputationSnapshot): string {
  return percent(reason.replace(/_repeat$/, '') === 'complaint_rate' ? s.complaint_stop : s.bounce_stop)
}
