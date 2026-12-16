import { cn } from '@/lib/utils'

// The brand mark is one asset: web/public/favicon.svg is both the browser tab icon (index.html) and the mark in the
// sidebar and on the sign-in page. To change the logo, replace that file. Its colours are in the file: its dark variant
// (prefers-color-scheme) follows the panel theme, because html sets color-scheme to match (index.css).
export const MARK_URL = `${import.meta.env.BASE_URL}favicon.svg`

export function Mark({ className }: { className?: string }) {
  return <img src={MARK_URL} alt="" className={cn('size-5 shrink-0', className)} draggable={false} />
}

export function Logo({ compact, suffix }: { compact?: boolean; suffix?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-2 text-ink', compact ? 'text-[13px]' : 'text-[15px]')}>
      <Mark className={compact ? 'size-[1.15em]' : 'size-[1.4em]'} />
      <span className="tracking-[-0.015em] whitespace-nowrap">
        <span className="font-normal">Open</span>
        <span className="font-semibold">Outbox</span>
        {suffix && <span className="ml-1.5 font-normal text-muted">{suffix}</span>}
      </span>
    </span>
  )
}
