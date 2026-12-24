import { useState, type FormEvent } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { CircleCheck, Info, TriangleAlert } from 'lucide-react'
import { get, put, seg } from '@/lib/api'
import type { App, Domain, DomainPurpose, DomainRates } from '@/lib/types'
import { number, percent } from '@/lib/format'
import { purposeAdvice, purposes, rulesOn } from '@/lib/purpose'
import { RateMeter } from './meter'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field } from './ui/field'
import { Select } from './ui/select'
import { ErrorNote, Note, Panel, PanelHeader, Skeleton } from './ui/misc'

const icons = { ok: <CircleCheck />, amber: <TriangleAlert />, accent: <Info /> }

/** The guidance for a domain's purpose, the main point first. */
export function PurposeAdvice({ d, apps }: { d: Domain; apps: App[] }) {
  const advice = purposeAdvice(d.domain, d.purpose, rulesOn(d.domain, apps))
  return (
    <div className="space-y-2" data-purpose-advice={d.purpose || 'unset'}>
      {advice.map((a) => (
        <Note key={a.title} tone={a.tone} icon={icons[a.tone]} title={a.title}>
          {a.text}
        </Note>
      ))}
    </div>
  )
}

/** Sets what a domain sends (admins). */
export function PurposeDialog({ d, open, onOpenChange }: { d: Domain; open: boolean; onOpenChange: (o: boolean) => void }) {
  const qc = useQueryClient()
  const [v, setV] = useState<DomainPurpose>(d.purpose ?? '')
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      await put(`/domains/${seg(d.domain)}/purpose`, { purpose: v })
      await qc.invalidateQueries({ queryKey: ['domains'] })
      toast.success('Purpose saved')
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
        if (o) setV(d.purpose ?? '')
        onOpenChange(o)
      }}
      onClose={() => setErr(null)}
      title={`What does ${d.domain} send?`}
      description="A hint for the guidance on this page. It changes nothing in sending."
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="purpose-form" loading={busy}>
            Save
          </Button>
        </>
      }
    >
      <form id="purpose-form" onSubmit={submit} className="space-y-4">
        <ErrorNote error={err} />
        <Field label="Purpose" hint={purposes.find((p) => p.value === v)?.hint}>
          {(id) => <Select<DomainPurpose> id={id} value={v} onChange={setV} options={purposes} />}
        </Field>
      </form>
    </Dialog>
  )
}

export const ratesKey = (domain: string) => ['domain-rates', domain] as const

/** Live mail from the domain over the gate's window, with the gate's lines to compare against. */
export function DomainRatesPanel({ domain }: { domain: string }) {
  const q = useQuery({ queryKey: ratesKey(domain), queryFn: () => get<DomainRates>(`/domains/${seg(domain)}/rates`) })
  const r = q.data
  const t = r?.thresholds
  return (
    <Panel>
      <PanelHeader
        title={`Mail from this domain, last ${r?.window_hours ?? 24} hours`}
        description="Live mail with a From address on this domain, counted as the reputation gate counts. The gate stops applications, not domains; its lines are drawn for comparison."
      />
      {q.isError ? (
        <div className="p-4">
          <ErrorNote error={q.error} />
        </div>
      ) : !r || !t ? (
        <div className="p-4">
          <Skeleton className="h-14" />
        </div>
      ) : r.sent === 0 ? (
        <p className="px-4 py-4 text-[13px] text-muted">No live mail from this domain in the last {r.window_hours} hours.</p>
      ) : (
        <dl className="grid grid-cols-1 gap-4 px-4 py-4 sm:grid-cols-3" data-domain-rates>
          <div>
            <dt className="text-xs text-muted">Sent</dt>
            <dd className="mt-0.5 text-[13.5px] tabular">{number(r.sent)}</dd>
          </div>
          <div>
            <dt className="text-xs text-muted">Bounce rate · stop line {percent(t.bounce_stop)}</dt>
            <dd className="mt-0.5 text-[13.5px]">
              <span className="tabular">{percent(r.bounce_rate)}</span> <span className="text-[12px] text-muted">({number(r.bounced)})</span>
              <RateMeter rate={r.bounce_rate} resume={t.bounce_resume} stop={t.bounce_stop} judged={r.sent >= t.min_sent} label="Bounce rate" />
            </dd>
          </div>
          <div>
            <dt className="text-xs text-muted">Complaint rate · stop line {percent(t.complaint_stop)}</dt>
            <dd className="mt-0.5 text-[13.5px]">
              <span className="tabular">{percent(r.complaint_rate)}</span>{' '}
              <span className="text-[12px] text-muted">({number(r.complained)})</span>
              <RateMeter
                rate={r.complaint_rate}
                resume={t.complaint_resume}
                stop={t.complaint_stop}
                judged={r.sent >= t.min_sent}
                label="Complaint rate"
              />
            </dd>
          </div>
        </dl>
      )}
    </Panel>
  )
}
