import { Fragment, useEffect, useRef, type ReactNode } from 'react'
import { Tooltip as T } from 'radix-ui'
import { cn } from '@/lib/utils'
import { errorMessage } from '@/lib/api'

export type Tone = 'neutral' | 'ok' | 'accent' | 'amber' | 'rose' | 'ink'
const tones: Record<Tone, string> = {
  neutral: 'bg-wash text-ink-2 border-rule',
  ok: 'bg-ok-wash text-ok border-ok/25',
  accent: 'bg-accent-wash text-accent border-accent/25',
  amber: 'bg-amber-wash text-amber border-amber/25',
  rose: 'bg-rose-wash text-rose border-rose/25',
  ink: 'bg-ink text-paper border-ink',
}

/** wrap: the badge holds a value of any length (a tag, a domain), which breaks into lines when it does not fit. */
export function Badge({ tone = 'neutral', wrap, children, className }: { tone?: Tone; wrap?: boolean; children: ReactNode; className?: string }) {
  return (
    <span
      className={cn(
        'inline-flex h-5 items-center gap-1 rounded border px-1.5 text-xs font-medium whitespace-nowrap [&_svg]:size-3',
        wrap && 'h-auto min-h-5 max-w-full min-w-0 break-all whitespace-normal',
        tones[tone],
        className,
      )}
    >
      {children}
    </span>
  )
}

export function Mono({ children, className }: { children: ReactNode; className?: string }) {
  return <code className={cn('font-mono text-[12.5px] text-ink-2', className)}>{children}</code>
}

/**
 * A long value in a table: with a mouse, two lines of it (the row's own page shows all). A finger cannot hover, so on a
 * touch screen, and in a card, the whole value is there.
 */
export function Clamp({ children, className }: { children: ReactNode; className?: string }) {
  return <span className={cn('line-clamp-2 touch:line-clamp-none @max-2xl/table:line-clamp-none', className)}>{children}</span>
}

/** The parts of the usual addresses are not longer than this. */
const USUAL_PART = 24

/**
 * An address (or a rule like *@example.com) or a domain where a line of it may not fit. It breaks before the "@"; a part
 * breaks inside only when it is longer than usual, before a dot if it can. Copied or read by a screen reader it is the
 * plain address: the parts are inline, because an inline block would put a space into the cell's name.
 */
export function Address({ children }: { children: string }) {
  const at = children.lastIndexOf('@')
  // "*@example.com" stays in one piece: a line for the "*" alone tells nothing.
  const parts = at > 1 ? [children.slice(0, at), children.slice(at)] : [children]
  return parts
    .flatMap((p) => (p.length > USUAL_PART ? p.split(/(?=\.)/) : [p]))
    .map((p, i) => (
      <Fragment key={i}>
        {i > 0 && <wbr />}
        <span className={p.length > USUAL_PART ? undefined : 'whitespace-nowrap'}>{p}</span>
      </Fragment>
    ))
}

export function Tip({ content, children }: { content: ReactNode; children: ReactNode }) {
  return (
    <T.Root delayDuration={250}>
      <T.Trigger asChild>{children}</T.Trigger>
      <T.Portal>
        <T.Content sideOffset={6} className="z-50 max-w-xs rounded bg-ink px-2 py-1 text-xs text-paper shadow">
          {content}
        </T.Content>
      </T.Portal>
    </T.Root>
  )
}

/** A loading placeholder block. It stays invisible for the first 150 ms (see .skeleton). */
export function Skeleton({ className }: { className?: string }) {
  return <div className={cn('skeleton rounded', className)} />
}

/**
 * A placeholder for one line of text. It sits in the text flow, so a table
 * cell or paragraph keeps the height it will have once the text arrives.
 */
export function Bar({ className }: { className?: string }) {
  return <span aria-hidden className={cn('skeleton inline-block h-[0.85em] w-20 rounded-sm align-[-0.08em]', className)} />
}

/** A placeholder shaped and aligned exactly like a Badge, so rows of badges keep their height. */
export function BadgeBar({ className }: { className?: string }) {
  return (
    <span aria-hidden className={cn('skeleton inline-flex h-5 w-16 items-center rounded border border-transparent text-xs', className)}>
      {'\u00a0'}
    </span>
  )
}

export function Panel({ children, className }: { children: ReactNode; className?: string }) {
  return <section className={cn('min-w-0 rounded-lg border border-rule bg-sheet', className)}>{children}</section>
}

export function PanelHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-3 border-b border-rule px-4 py-3">
      <div className="min-w-0">
        <h2 className="text-[14px] font-semibold">{title}</h2>
        {description && <p className="mt-0.5 text-[13px] text-muted">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}

/**
 * What a list will show once it has something, and the one step that fills it.
 * Compact on purpose: about the height of a few rows, not a hero.
 */
export function Empty({
  icon,
  title,
  children,
  action,
  className,
}: {
  icon?: ReactNode
  title: ReactNode
  children?: ReactNode
  action?: ReactNode
  className?: string
}) {
  return (
    <div className={cn('flex flex-col items-center px-6 py-7 text-center', className)}>
      {icon && <div className="mb-2.5 grid size-9 place-items-center rounded-full bg-wash text-muted [&_svg]:size-[18px]">{icon}</div>}
      <p className="text-[14px] font-medium">{title}</p>
      {children && <p className="mt-1 max-w-sm text-[13px] text-muted">{children}</p>}
      {action && <div className="mt-3.5 flex flex-wrap justify-center gap-2">{action}</div>}
    </div>
  )
}

export function ErrorNote({ error, className }: { error: unknown; className?: string }) {
  const ref = useRef<HTMLParagraphElement>(null)
  // In a dialog the note follows a refused submit, whose button can be a screen below it.
  useEffect(() => {
    if (ref.current?.closest('[role=dialog]')) ref.current.scrollIntoView({ block: 'nearest' })
  }, [error])
  if (!error) return null
  return (
    <p ref={ref} role="alert" className={cn('rounded-md border border-rose/30 bg-rose-wash px-3 py-2 text-[13px] text-rose', className)}>
      {errorMessage(error)}
    </p>
  )
}

/**
 * A read that failed, above what the page shows. What an earlier read brought stays on the page (rows, open forms), so a
 * page leaves out its data only for `isLoadingError`. "Load older" shows its own error, beside the button.
 */
export function ReadError({ q, className }: { q: { data: unknown; isError: boolean; error: unknown; isFetchNextPageError?: boolean }; className?: string }) {
  if (!q.isError || q.isFetchNextPageError) return null
  return (
    <div className={cn('p-4', className)}>
      <ErrorNote error={q.data === undefined ? q.error : `This could not be read again and may be out of date: ${errorMessage(q.error)}`} />
    </div>
  )
}

/** A calm note: information (accent), something to do (amber) or a stop (rose). */
export function Note({
  tone = 'accent',
  icon,
  title,
  children,
  action,
  className,
}: {
  tone?: 'accent' | 'amber' | 'rose' | 'ok'
  icon?: ReactNode
  title?: ReactNode
  children?: ReactNode
  action?: ReactNode
  className?: string
}) {
  const t = {
    accent: 'border-accent/30 bg-accent-wash [&_.note-icon]:text-accent',
    amber: 'border-amber/30 bg-amber-wash [&_.note-icon]:text-amber',
    rose: 'border-rose/30 bg-rose-wash [&_.note-icon]:text-rose',
    ok: 'border-ok/30 bg-ok-wash [&_.note-icon]:text-ok',
  }[tone]
  return (
    <div className={cn('flex flex-wrap items-start gap-3 rounded-lg border px-4 py-3 text-[13px]', t, className)}>
      {icon && <span className="note-icon mt-0.5 shrink-0 [&_svg]:size-4">{icon}</span>}
      <div className="min-w-0 flex-1 text-ink-2">
        {title && <p className="font-medium text-ink">{title}</p>}
        {children && <div className={cn(title && 'mt-0.5')}>{children}</div>}
      </div>
      {action && <div className={cn('flex shrink-0 flex-wrap items-center gap-2 max-sm:basis-full', icon && 'max-sm:pl-7')}>{action}</div>}
    </div>
  )
}

export function Segmented<T extends string>({
  value,
  onChange,
  options,
  className,
  'aria-label': ariaLabel,
}: {
  value: T
  onChange: (v: T) => void
  options: { value: T; label: ReactNode }[]
  className?: string
  'aria-label'?: string
}) {
  return (
    <div role="radiogroup" aria-label={ariaLabel} className={cn('inline-flex rounded-md border border-rule-strong bg-sheet p-0.5', className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          role="radio"
          aria-checked={value === o.value}
          onClick={() => onChange(o.value)}
          className={cn(
            'h-7 rounded px-2.5 text-[13px] font-medium text-muted transition-colors hover:text-ink touch:h-10',
            value === o.value && 'bg-ink text-paper hover:text-paper',
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}
