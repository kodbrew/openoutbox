import type { ReactNode } from 'react'
import { Tabs as T } from 'radix-ui'
import { cn } from '@/lib/utils'

/** Tabs with arrow-key navigation. The value lives in the URL (the caller's search parameter). */
export function Tabs<V extends string>({
  value,
  onChange,
  tabs,
  label,
}: {
  value: V
  onChange: (v: V) => void
  tabs: { value: V; label: ReactNode; content: ReactNode }[]
  label: string
}) {
  return (
    <T.Root value={value} onValueChange={(v) => onChange(v as V)}>
      <T.List aria-label={label} className="mb-5 flex gap-1 overflow-x-auto max-sm:gap-0 overflow-y-hidden shadow-[inset_0_-1px_0_var(--rule)]">
        {tabs.map((t) => (
          <T.Trigger
            key={t.value}
            value={t.value}
            className={cn(
              'border-b-2 border-transparent px-3 py-2 text-[13.5px] whitespace-nowrap text-muted hover:text-ink touch:min-h-10 max-sm:px-1.5',
              'data-[state=active]:border-accent data-[state=active]:font-medium data-[state=active]:text-ink',
            )}
          >
            {t.label}
          </T.Trigger>
        ))}
      </T.List>
      {tabs.map((t) => (
        <T.Content key={t.value} value={t.value} className="focus-visible:outline-none">
          {t.content}
        </T.Content>
      ))}
    </T.Root>
  )
}
