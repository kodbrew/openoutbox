// Formatting. English UI, the browser's time zone; numbers grouped.

const tag = 'en-GB'
const dateFmt = new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'short', year: 'numeric' })
const dtFmt = new Intl.DateTimeFormat(tag, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
const dtFullFmt = new Intl.DateTimeFormat(tag, {
  day: 'numeric',
  month: 'short',
  year: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
})
const rel = new Intl.RelativeTimeFormat('en', { numeric: 'auto' })
const num = new Intl.NumberFormat('en-US')

export const date = (iso: string | null | undefined) => (iso ? dateFmt.format(new Date(iso)) : '—')
export const dateTime = (iso: string | null | undefined) => (iso ? dtFmt.format(new Date(iso)) : '—')
export const dateTimeFull = (iso: string | null | undefined) => (iso ? dtFullFmt.format(new Date(iso)) : '—')

export function relative(iso: string | null | undefined, now = Date.now()) {
  if (!iso) return '—'
  const diff = (new Date(iso).getTime() - now) / 1000
  const abs = Math.abs(diff)
  if (abs < 45) return diff < 0 ? 'just now' : 'in a moment'
  if (abs < 3600) return rel.format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rel.format(Math.round(diff / 3600), 'hour')
  if (abs < 86400 * 30) return rel.format(Math.round(diff / 86400), 'day')
  return dateFmt.format(new Date(iso))
}

export const number = (n: number) => num.format(n)

/** A rate (0.0123) as a percentage, with more digits for small values ("0.05%"). */
export function percent(r: number) {
  const p = r * 100
  if (p === 0) return '0%'
  if (p < 0.1) return p.toFixed(3).replace(/0+$/, '') + '%'
  if (p < 10) return p.toFixed(2).replace(/\.?0+$/, '') + '%'
  return p.toFixed(1).replace(/\.0$/, '') + '%'
}

/** A number of days in friendlier words: "7 days", "13 months", "3 years". */
export function days(n: number) {
  if (n >= 365 && (n % 365 === 0 || Math.abs(n - Math.round(n / 365.25) * 365.25) <= 1)) {
    const y = n % 365 === 0 ? n / 365 : Math.round(n / 365.25)
    return y === 1 ? '1 year' : `${y} years`
  }
  if (n >= 60) {
    const m = n / 30.4375
    if (Math.abs(n - Math.round(m) * 30.4375) <= 1.5) return `${Math.round(m)} months`
  }
  if (n % 7 === 0 && n >= 14 && n <= 56) return `${n / 7} weeks`
  return n === 1 ? '1 day' : `${number(n)} days`
}

export function plural(n: number, one: string, many = one + 's') {
  return `${number(n)} ${n === 1 ? one : many}`
}

export const priorityLabel: Record<number, string> = { 1: 'Critical', 2: 'Transactional', 3: 'Bulk' }
