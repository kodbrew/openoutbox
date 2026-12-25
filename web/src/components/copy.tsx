import { useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { cn } from '@/lib/utils'

async function writeClipboard(value: string) {
  try {
    await navigator.clipboard.writeText(value)
    return true
  } catch {
    return false
  }
}

/** A copy button. `label` names what is copied, for screen readers ("Copy record value"). */
export function CopyButton({
  value,
  className,
  label = 'Copy',
  showLabel,
}: {
  value: string
  className?: string
  label?: string
  showLabel?: boolean
}) {
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle')
  return (
    <button
      type="button"
      className={cn(
        'tap inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-1 text-xs text-muted hover:bg-wash hover:text-ink touch:px-3',
        className,
      )}
      onClick={async () => {
        setState((await writeClipboard(value)) ? 'done' : 'failed')
        setTimeout(() => setState('idle'), 1500)
      }}
      aria-label={label}
      title={label}
    >
      {state === 'done' ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
      {showLabel && <span>{state === 'done' ? 'Copied' : state === 'failed' ? 'Select and copy' : label}</span>}
      <span className="sr-only" aria-live="polite">
        {state === 'done' ? 'Copied' : state === 'failed' ? 'Copy failed' : ''}
      </span>
    </button>
  )
}

/** A secret shown once, with a copy button and a warning that it will not be shown again. */
export function SecretBox({ value, note, label = 'Copy secret' }: { value: string; note: string; label?: string }) {
  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2 rounded-md border border-rule-strong bg-wash px-3 py-2 max-sm:flex-col max-sm:items-start">
        <code className="min-w-0 flex-1 font-mono text-[12.5px] break-all select-all" data-secret>
          {value}
        </code>
        <CopyButton value={value} label={label} showLabel />
      </div>
      <p className="text-[12.5px] text-amber">{note}</p>
    </div>
  )
}
