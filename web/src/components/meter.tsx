import { cn } from '@/lib/utils'
import { percent } from '@/lib/format'

/**
 * A rate against the reputation gate: the bar fills to the rate, with a tick at the stop line (more than this over 24
 * hours stops the application) and a lighter tick at the resume line (a stopped application needs hours below it to
 * resume). The resume line is not a warning: below the stop line the bar stays green. The scale ends a little past the
 * stop line so both ticks are visible; a rate past the end fills the bar.
 */
export function RateMeter({
  rate,
  resume,
  stop,
  judged,
  label,
}: {
  rate: number
  resume: number
  stop: number
  judged: boolean
  label: string
}) {
  const max = stop * 1.25
  const pos = (v: number) => `${Math.min(100, (v / max) * 100)}%`
  const tone = !judged ? 'bg-rule-strong' : rate > stop ? 'bg-rose' : 'bg-ok'
  return (
    <div className="min-w-36 @max-2xl/table:min-w-24">
      <div
        className="relative h-2 rounded-full bg-wash"
        role="meter"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={max}
        aria-valuenow={rate}
        aria-valuetext={`${percent(rate)}; stops over ${percent(stop)}, resume line ${percent(resume)}`}
      >
        <div className={cn('absolute inset-y-0 left-0 rounded-full', tone)} style={{ width: pos(rate) }} />
        <div className="absolute -top-0.5 -bottom-0.5 w-px bg-muted/60" style={{ left: pos(resume) }} title={`resume line ${percent(resume)}`} />
        <div className="absolute -top-0.5 -bottom-0.5 w-px bg-rose" style={{ left: pos(stop) }} title={`stop line ${percent(stop)}`} />
      </div>
    </div>
  )
}

/** Use of a budget: used / of, with the bar turning amber past 80% and rose at 100%. */
export function UsageBar({ used, of, label }: { used: number; of: number; label: string }) {
  const r = of > 0 ? used / of : 0
  const tone = r >= 1 ? 'bg-rose' : r >= 0.8 ? 'bg-amber' : 'bg-accent'
  return (
    <div
      className="h-2 rounded-full bg-wash"
      role="meter"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={of}
      aria-valuenow={used}
    >
      <div className={cn('h-full rounded-full', tone)} style={{ width: `${Math.min(100, r * 100)}%` }} />
    </div>
  )
}
