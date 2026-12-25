import type { ReactNode } from 'react'
import { Select as S } from 'radix-ui'
import { Check, ChevronDown } from 'lucide-react'
import { cn } from '@/lib/utils'

export interface SelectOption<T extends string> {
  value: T
  label: ReactNode
  /** Second line under the label in the list (not shown in the trigger). */
  hint?: ReactNode
  disabled?: boolean
}

// Radix reserves "" for "no value", so an empty option value travels as this.
const EMPTY = '__oo_empty__'

/**
 * A styled single-choice list that opens in the page instead of the
 * browser's native picker. Keyboard and screen readers work as with <select>.
 */
export function Select<T extends string>({
  value,
  onChange,
  options,
  placeholder,
  id,
  className,
  disabled,
  size = 'md',
  align = 'start',
  'aria-label': ariaLabel,
}: {
  value: T
  onChange: (v: T) => void
  options: SelectOption<T>[]
  placeholder?: ReactNode
  id?: string
  className?: string
  disabled?: boolean
  size?: 'sm' | 'md'
  align?: 'start' | 'end'
  'aria-label'?: string
}) {
  return (
    <S.Root value={value === '' ? EMPTY : value} onValueChange={(v) => onChange((v === EMPTY ? '' : v) as T)} disabled={disabled}>
      <S.Trigger
        id={id}
        aria-label={ariaLabel}
        className={cn(
          'inline-flex w-full items-center justify-between gap-2 rounded-md border border-rule-strong bg-sheet px-3 text-left text-sm text-ink',
          'focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-focus disabled:opacity-60',
          'data-[placeholder]:text-muted [&>span]:truncate',
          size === 'sm' ? 'h-8 text-[13px]' : 'h-9',
          'touch:h-10 touch:text-base',
          className,
        )}
      >
        <S.Value placeholder={placeholder} />
        <S.Icon className="shrink-0 text-muted">
          <ChevronDown className="size-4" />
        </S.Icon>
      </S.Trigger>
      <S.Portal>
        <S.Content
          position="popper"
          align={align}
          sideOffset={4}
          className="z-50 max-h-[min(22rem,var(--radix-select-content-available-height))] max-w-[var(--radix-select-content-available-width)] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-md border border-rule bg-sheet shadow-lg shadow-ink/10"
        >
          <S.Viewport className="p-1">
            {options.map((o) => (
              <S.Item
                key={o.value || EMPTY}
                value={o.value === '' ? EMPTY : o.value}
                disabled={o.disabled}
                className={cn(
                  'relative flex cursor-default items-start gap-2 rounded py-1.5 pr-2 pl-7 text-[13px] outline-none select-none touch:min-h-10 touch:py-2.5',
                  'data-[disabled]:opacity-50 data-[highlighted]:bg-wash',
                )}
              >
                <S.ItemIndicator className="absolute top-2 left-2 touch:top-3">
                  <Check className="size-3.5" />
                </S.ItemIndicator>
                <span className="min-w-0">
                  <S.ItemText>{o.label}</S.ItemText>
                  {o.hint && <span className="block text-[12px] text-muted">{o.hint}</span>}
                </span>
              </S.Item>
            ))}
          </S.Viewport>
        </S.Content>
      </S.Portal>
    </S.Root>
  )
}
