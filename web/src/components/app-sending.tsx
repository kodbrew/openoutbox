import { useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { ShieldAlert, TriangleAlert } from 'lucide-react'
import { patch, seg } from '@/lib/api'
import type { App } from '@/lib/types'
import { defaultFromWarning } from '@/lib/senders'
import { describeReplyTo, parseDomains, replyToDomains, replyToModes, type ReplyToMode } from '@/lib/replyto'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field, Input, Textarea } from './ui/field'
import { Select } from './ui/select'
import { Badge, ErrorNote, Mono, Note } from './ui/misc'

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
    <dl className="grid grid-cols-1 gap-4 px-4 py-4 sm:grid-cols-2">
      {warning && (
        <div className="sm:col-span-2" data-default-from-warning>
          <Note tone="rose" icon={<TriangleAlert />} title="The default From is no longer allowed">
            {warning} Add a sender rule for it, or change the default.
          </Note>
        </div>
      )}
      <Row label="Default From">
        {app.default_from ? <Mono className="text-ink">{app.default_from}</Mono> : <span className="text-muted">none</span>}
        <p className="text-[12.5px] text-muted">
          {app.default_from ? 'Used when a request has no From address.' : 'Every request must name its From address.'}
        </p>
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
      <form id="sending-form" onSubmit={submit} className="grid grid-cols-1 gap-4 sm:grid-cols-2">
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

/** The Reply-To policy of an application, with a warning while it accepts any address. */
export function ReplyToView({ app, onChange }: { app: App; onChange?: () => void }) {
  const mode = replyToModes.find((m) => m.value === app.reply_to_mode)
  const ds = replyToDomains(app)
  return (
    <div className="space-y-3 px-4 py-4">
      {app.reply_to_mode === 'any' && (
        <Note
          tone="amber"
          icon={<ShieldAlert />}
          title="Any Reply-To address is accepted"
          action={
            onChange && (
              <Button size="sm" onClick={onChange}>
                Choose a stricter mode
              </Button>
            )
          }
        >
          A leaked API key could send mail whose replies go to anyone. Applications that existed before this setting start
          here; sender domains suits most of them.
        </Note>
      )}
      <dl className="space-y-3">
        <div>
          <dt className="text-xs text-muted">Mode</dt>
          <dd className="mt-0.5 text-[13.5px]" data-reply-to-mode={app.reply_to_mode}>
            {mode?.label ?? app.reply_to_mode}
            <p className="text-[12.5px] text-muted">{describeReplyTo(app)}</p>
          </dd>
        </div>
        {ds && ds.length > 0 && (
          <div>
            <dt className="text-xs text-muted">{app.reply_to_mode === 'domains' ? 'Allowed domains' : 'Sender domains'}</dt>
            <dd className="mt-1 flex flex-wrap gap-1.5">
              {ds.map((d) => (
                <Badge key={d} wrap>
                  <Mono>{d}</Mono>
                </Badge>
              ))}
            </dd>
          </div>
        )}
      </dl>
      {app.reply_to_mode !== 'any' && (
        <p className="text-[12.5px] text-muted">
          A request that breaks it is refused with <Mono>reply_to_not_allowed</Mono> (SMTP: 550).
        </p>
      )}
    </div>
  )
}

/** Edits an application's Reply-To policy (admins). */
export function ReplyToDialog({ app, open, onOpenChange }: { app: App; open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient()
  const init = () => ({ mode: app.reply_to_mode, domains: (app.reply_to_domains ?? []).join('\n') })
  const [f, setF] = useState(init)
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      await patch(`/apps/${seg(app.slug)}`, {
        reply_to_mode: f.mode,
        reply_to_domains: f.mode === 'domains' ? parseDomains(f.domains) : [],
      })
      await qc.invalidateQueries({ queryKey: ['apps'] })
      toast.success('Reply-To policy saved')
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
      title={`Reply-To of ${app.name || app.slug}`}
      description="Which Reply-To addresses this application may set, over the API and SMTP."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="reply-to-form" loading={busy}>
            Save
          </Button>
        </>
      }
    >
      <form id="reply-to-form" onSubmit={submit} className="space-y-4">
        <ErrorNote error={err} />
        <Field label="Mode" hint={replyToModes.find((m) => m.value === f.mode)?.hint}>
          {(id) => (
            <Select<ReplyToMode>
              id={id}
              value={f.mode}
              onChange={(mode) => setF((x) => ({ ...x, mode }))}
              options={replyToModes.map((m) => ({ value: m.value, label: m.label, hint: m.hint }))}
            />
          )}
        </Field>
        {f.mode === 'domains' && (
          <Field label="Allowed domains" hint="One per line. Exact domains: a subdomain must be listed on its own.">
            {(id) => (
              <Textarea
                id={id}
                required
                value={f.domains}
                onChange={(e) => setF((x) => ({ ...x, domains: e.target.value }))}
                placeholder={'support.example.com\nexample.com'}
                className="font-mono text-[13px]"
              />
            )}
          </Field>
        )}
      </form>
    </Dialog>
  )
}
