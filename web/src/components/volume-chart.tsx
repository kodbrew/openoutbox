import { useEffect, useMemo, useRef, useState } from 'react'
import type { MessageStatus, Volume } from '@/lib/types'
import { number } from '@/lib/format'

// Messages per bucket, stacked by outcome. The four groups are states, so they wear the status colours, each with a
// legend label; a table with the same numbers follows the chart for screen readers.
export const groups = [
  { key: 'delivered', label: 'Delivered', color: 'var(--ok)', statuses: ['delivered'] },
  { key: 'inflight', label: 'Queued or sent', color: 'var(--accent)', statuses: ['queued', 'sending', 'sent', 'test'] },
  { key: 'held', label: 'Suppressed or rejected', color: 'var(--amber)', statuses: ['suppressed', 'rejected'] },
  { key: 'problem', label: 'Bounced, complained or failed', color: 'var(--rose)', statuses: ['bounced', 'complained', 'failed'] },
] as const

type GroupKey = (typeof groups)[number]['key']
const groupOf = (s: MessageStatus): GroupKey => groups.find((g) => (g.statuses as readonly string[]).includes(s))?.key ?? 'inflight'

export interface Bucket {
  t: number
  total: number
  parts: Record<GroupKey, number>
}

/** Buckets from `from` to `to` (UTC hours or days), empty ones included, with the rows summed per outcome group. */
export function bucketize(v: Volume): Bucket[] {
  const step = v.bucket === 'hour' ? 3600_000 : 86400_000
  const map = new Map<number, Bucket>()
  const empty = (t: number): Bucket => ({ t, total: 0, parts: { delivered: 0, inflight: 0, held: 0, problem: 0 } })
  const start = Math.floor(new Date(v.from).getTime() / step) * step
  const end = new Date(v.to).getTime()
  for (let t = start; t < end && map.size < 3000; t += step) map.set(t, empty(t))
  for (const r of v.rows) {
    const t = new Date(r.bucket).getTime()
    const b = map.get(t) ?? empty(t)
    b.parts[groupOf(r.status)] += r.messages
    b.total += r.messages
    map.set(t, b)
  }
  return [...map.values()].sort((a, b) => a.t - b.t)
}

const hourFmt = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })
const dayFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const fullFmt = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })

function niceMax(n: number) {
  if (n <= 4) return 4
  const p = 10 ** Math.floor(Math.log10(n))
  for (const m of [1, 2, 2.5, 5, 10]) if (m * p >= n) return m * p
  return 10 * p
}

export function VolumeChart({ data, height = 220 }: { data: Volume; height?: number }) {
  const buckets = useMemo(() => bucketize(data), [data])
  const [hover, setHover] = useState<number | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  // Drawn at the real pixel width, so the axis text keeps its size on any screen.
  const [W, setW] = useState(900)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(([e]) => setW(Math.max(280, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const max = niceMax(Math.max(0, ...buckets.map((b) => b.total)))
  const ticks = [0, max / 4, max / 2, (3 * max) / 4, max]
  // Room for the widest number on the axis (11 px digits), so that 200,000 is not cut.
  const padL = Math.max(44, ...ticks.map((t) => 12 + 6.5 * number(Math.round(t)).length))
  const padB = 22
  const plotW = W - padL - 4
  const plotH = height - padB - 8
  const slot = plotW / Math.max(1, buckets.length)
  const barW = Math.max(1, Math.min(28, slot - 2))
  const y = (v: number) => 8 + plotH - (v / max) * plotH
  const labelEvery = Math.max(1, Math.ceil(buckets.length / Math.max(3, Math.floor(W / 90))))
  const fmt = data.bucket === 'hour' ? hourFmt : dayFmt
  const h = hover !== null ? buckets[hover] : null

  return (
    <div className="relative" ref={ref}>
      <div className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-[12.5px] text-ink-2" aria-hidden>
        {groups.map((g) => (
          <span key={g.key} className="inline-flex items-center gap-1.5">
            <span className="size-2.5 rounded-sm" style={{ background: g.color }} />
            {g.label}
          </span>
        ))}
      </div>
      <svg
        viewBox={`0 0 ${W} ${height}`}
        width={W}
        height={height}
        className="block max-w-full"
        role="img"
        aria-label={`Messages per ${data.bucket}, stacked by outcome. The table below has the numbers.`}
        onMouseLeave={() => setHover(null)}
      >
        {ticks.map((t) => (
          <g key={t}>
            <line x1={padL} x2={W} y1={y(t)} y2={y(t)} stroke="var(--rule)" strokeWidth={1} />
            <text x={padL - 6} y={y(t) + 4} textAnchor="end" fontSize={11} fill="var(--muted)" className="tabular">
              {number(Math.round(t))}
            </text>
          </g>
        ))}
        {buckets.map((b, i) => {
          const x = padL + i * slot + (slot - barW) / 2
          let acc = 0
          return (
            <g key={b.t} onMouseEnter={() => setHover(i)}>
              <rect x={padL + i * slot} y={8} width={slot} height={plotH} fill={hover === i ? 'var(--wash)' : 'transparent'} />
              {groups.map((g) => {
                const v = b.parts[g.key]
                if (!v) return null
                const y0 = y(acc)
                acc += v
                const y1 = y(acc)
                const hgt = Math.max(1, y0 - y1 - (acc < b.total ? 2 : 0))
                return <rect key={g.key} x={x} y={y1} width={barW} height={hgt} rx={barW > 6 ? 2 : 0} fill={g.color} />
              })}
              {i % labelEvery === 0 && (
                <text x={x + barW / 2} y={height - 6} textAnchor="middle" fontSize={11} fill="var(--muted)">
                  {fmt.format(new Date(b.t))}
                </text>
              )}
            </g>
          )
        })}
      </svg>
      {h && (
        <div
          className="pointer-events-none absolute top-8 z-10 w-56 rounded-md border border-rule bg-sheet px-3 py-2 text-[12.5px] shadow-lg shadow-ink/10"
          style={{
            left: `clamp(0px, calc(${((padL + (hover! + 0.5) * slot) / W) * 100}% - 7rem), calc(100% - 14rem))`,
          }}
        >
          <p className="font-medium">{data.bucket === 'hour' ? fullFmt.format(new Date(h.t)) : dayFmt.format(new Date(h.t))}</p>
          {groups.map((g) => (
            <p key={g.key} className="flex items-center justify-between gap-2 text-ink-2">
              <span className="inline-flex items-center gap-1.5">
                <span className="size-2 rounded-sm" style={{ background: g.color }} />
                {g.label}
              </span>
              <span className="tabular">{number(h.parts[g.key])}</span>
            </p>
          ))}
          <p className="mt-1 flex justify-between border-t border-rule pt-1 font-medium">
            <span>Total</span>
            <span className="tabular">{number(h.total)}</span>
          </p>
        </div>
      )}
      {/* The box is hidden, not the table: a table cannot be made one pixel wide, and it would widen the page. */}
      <div className="sr-only">
        <table>
          <caption>Messages per {data.bucket}</caption>
          <thead>
            <tr>
              <th>Time</th>
              {groups.map((g) => (
                <th key={g.key}>{g.label}</th>
              ))}
              <th>Total</th>
            </tr>
          </thead>
          <tbody>
            {buckets
              .filter((b) => b.total > 0)
              .map((b) => (
                <tr key={b.t}>
                  <td>{fullFmt.format(new Date(b.t))}</td>
                  {groups.map((g) => (
                    <td key={g.key}>{b.parts[g.key]}</td>
                  ))}
                  <td>{b.total}</td>
                </tr>
              ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
