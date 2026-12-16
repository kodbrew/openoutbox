import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { ErrorNote } from './ui/misc'

/**
 * A confirmation dialog for a change that is hard to undo. The action runs only on the confirm button; errors are
 * shown in the dialog, success closes it with a toast.
 */
export function Confirm({
  open,
  onOpenChange,
  title,
  description,
  children,
  confirmLabel,
  danger,
  onConfirm,
  success,
  disabled,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  title: ReactNode
  description?: ReactNode
  children?: ReactNode
  confirmLabel: string
  danger?: boolean
  onConfirm: () => Promise<unknown>
  success?: string
  disabled?: boolean
}) {
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<unknown>(null)
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      onClose={() => setErr(null)}
      title={title}
      description={description}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button
            variant={danger ? 'danger' : 'primary'}
            loading={busy}
            disabled={disabled}
            onClick={async () => {
              setBusy(true)
              setErr(null)
              try {
                await onConfirm()
                if (success) toast.success(success)
                onOpenChange(false)
              } catch (e) {
                setErr(e)
              } finally {
                setBusy(false)
              }
            }}
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-[13.5px]">
        <ErrorNote error={err} />
        {children}
      </div>
    </Dialog>
  )
}
