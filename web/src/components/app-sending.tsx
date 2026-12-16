import { useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { patch, seg } from '@/lib/api'
import type { App } from '@/lib/types'
import { defaultFromWarning } from '@/lib/senders'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field, Input } from './ui/field'
import { ErrorNote, Mono } from './ui/misc'

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <dt className="text-xs text-muted">{label}</dt>
      <dd className="mt-0.5 text-[13.5px]">{children}</dd>
    </div>
  )
}

/** An application's sending defaults, as the "Sending defaults" panel shows them. */
export function SendingDefaultsView({ app }: { app: App }) {
  const warning = defaultFromWarning(app)
  return (
    <dl className="grid gap-4 px-4 py-4 sm:grid-cols-2">
      <Row label="Default From">
        {app.default_from ? <Mono className="text-ink">{app.default_from}</Mono> : <span className="text-muted">none</span>}
        <p className="text-[12.5px] text-muted">
          {app.default_from ? 'Used when a request has no From address.' : 'Every request must name its From address.'}
        </p>
        {warning && (
          <p className="mt-1 text-[12.5px] text-amber" data-default-from-warning>
            {warning}
          </p>
        )}
      </Row>
      <Row label="Default display name">
        {app.default_from_name ? <span>{app.default_from_name}</span> : <span className="text-muted">none</span>}
        <p className="text-[12.5px] text-muted">Used when the From of a request, or of an SMTP message, has no name.</p>
      </Row>
    </dl>
  )
}

/** Edits an application's sending defaults (admins). */
export function SendingDialog({ app, open, onOpenChange }: { app: App; open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient()
  const init = () => ({ default_from: app.default_from, default_from_name: app.default_from_name })
  const [f, setF] = useState(init)
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      await patch(`/apps/${seg(app.slug)}`, { default_from: f.default_from.trim(), default_from_name: f.default_from_name.trim() })
      await qc.invalidateQueries({ queryKey: ['apps'] })
      toast.success('Sending defaults saved')
      onOpenChange(false)
    } catch (e) {
      setErr(e)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (o) setF(init())
        onOpenChange(o)
      }}
      onClose={() => setErr(null)}
      title={`Sending defaults of ${app.name || app.slug}`}
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="sending-form" loading={busy}>
            Save
          </Button>
        </>
      }
    >
      <form id="sending-form" onSubmit={submit} className="grid gap-4 sm:grid-cols-2">
        <ErrorNote error={err} className="sm:col-span-2" />
        <Field label="Default From" hint="Leave empty for none. A sender rule of this application must allow it.">
          {(id) => (
            <Input
              id={id}
              type="email"
              placeholder="hello@example.com"
              value={f.default_from}
              onChange={(e) => setF((x) => ({ ...x, default_from: e.target.value }))}
              className="font-mono"
            />
          )}
        </Field>
        <Field label="Default display name" hint="Up to 100 characters.">
          {(id) => (
            <Input
              id={id}
              maxLength={100}
              placeholder="Example Support"
              value={f.default_from_name}
              onChange={(e) => setF((x) => ({ ...x, default_from_name: e.target.value }))}
            />
          )}
        </Field>
      </form>
    </Dialog>
  )
}
