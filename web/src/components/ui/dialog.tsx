import type { ReactNode } from 'react'
import { Dialog as D } from 'radix-ui'
import { X } from 'lucide-react'
import { returnFocus } from '@/lib/focus'
import { cn } from '@/lib/utils'

export function Dialog({
  open,
  onOpenChange,
  title,
  description,
  children,
  footer,
  wide,
  onClose,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  footer?: ReactNode
  wide?: boolean
  /** Runs whenever the dialog closes (Escape, the close button, a click outside): clear one-time values here. */
  onClose?: () => void
}) {
  return (
    <D.Root
      open={open}
      onOpenChange={(o) => {
        if (!o) onClose?.()
        onOpenChange(o)
      }}
    >
      <D.Portal>
        <D.Overlay className="fixed inset-0 z-40 bg-ink/30 backdrop-blur-[1px] data-[state=open]:animate-in" />
        <D.Content
          {...(description ? {} : { 'aria-describedby': undefined })}
          onCloseAutoFocus={returnFocus}
          // From the last control Tab goes to the first one, and Radix moves the focus there without scrolling.
          onKeyDown={(e) => {
            if (e.key === 'Tab') requestAnimationFrame(() => document.activeElement?.scrollIntoView({ block: 'nearest' }))
          }}
          className={cn(
            'fixed top-1/2 left-1/2 z-50 flex max-h-[88dvh] w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col',
            'rounded-lg border border-rule bg-sheet shadow-[0_24px_60px_-20px_rgb(14_18_34/0.35)]',
            // On a low screen (a phone on its side, more so with its keyboard) the whole dialog scrolls, not only its body.
            'short:max-h-[calc(100dvh-1rem)] short:overflow-y-auto',
            wide ? 'max-w-3xl' : 'max-w-lg',
          )}
        >
          <div className="flex items-start justify-between gap-4 border-b border-rule px-5 py-4">
            <div className="min-w-0">
              <D.Title className="text-[15px] font-semibold">{title}</D.Title>
              {description && <D.Description className="mt-1 text-[13px] text-muted">{description}</D.Description>}
            </div>
            <D.Close className="tap shrink-0 rounded p-1 text-muted hover:bg-wash hover:text-ink touch:-mr-2 touch:px-3" aria-label="Close">
              <X className="size-4" />
            </D.Close>
          </div>
          <div className="overflow-y-auto px-5 py-4 short:shrink-0 short:overflow-visible">{children}</div>
          {footer && <div className="flex flex-wrap justify-end gap-2 border-t border-rule px-5 py-3">{footer}</div>}
        </D.Content>
      </D.Portal>
    </D.Root>
  )
}
