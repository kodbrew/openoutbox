import { cn } from '@/lib/utils'

/** The OpenOutbox mark: an open envelope (the site's favicon), in the OpenOutbox blue. */
export function Mark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 32 32" className={cn('size-5 shrink-0', className)} aria-hidden="true">
      <rect width="32" height="32" rx="7" fill="var(--accent)" />
      <path d="M6 11l10 7 10-7v10H6z" fill="none" stroke="var(--on-accent)" strokeWidth="2.2" strokeLinejoin="round" />
    </svg>
  )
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
