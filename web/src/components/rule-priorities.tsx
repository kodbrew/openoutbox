import { useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { TriangleAlert } from 'lucide-react'
import { patch, seg } from '@/lib/api'
import type { App } from '@/lib/types'
import { priorityLabel } from '@/lib/format'
import { allPriorities, describePriorities, PRIORITIES, priorityNotes, rulePriorities } from '@/lib/priorities'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Badge, ErrorNote, Mono, Note } from './ui/misc'

const hints: Record<number, string> = {
  1: 'Password resets, sign-in codes: sent first, even while a reputation stop holds the rest.',
  2: 'Receipts, notifications: what an application sends by default.',
  3: 'Newsletters, announcements: sent last.',
}

/** The priorities a sender rule allows, as a badge beside the rule ("any priority" stays quiet). */
export function RulePriorityBadge({ app, rule }: { app: App; rule: string }) {
  const p = rulePriorities(app, rule)
  if (allPriorities(p)) return <span className="text-[12px] whitespace-nowrap text-muted">any priority</span>
  const problem = priorityNotes(app, p)[0]
  return (
    <span title={problem?.text} data-rule-priorities={p.join(',')}>
      <Badge tone={problem ? problem.tone : 'accent'}>
        {problem && <TriangleAlert />}
        {describePriorities(p)}
      </Badge>
    </span>
  )
}

/** Limits the priorities one sender rule allows (admins). */
export function RulePrioritiesDialog({
  app,
  rule,
  open,
  onOpenChange,
}: {
  app: App
  rule: string
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const qc = useQueryClient()
  const [sel, setSel] = useState<number[]>(() => rulePriorities(app, rule))
  const [err, setErr] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const notes = priorityNotes(app, sel)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setErr(null)
    try {
      await patch(`/apps/${seg(app.slug)}/rules/${seg(rule)}`, { priorities: sel })
      await qc.invalidateQueries({ queryKey: ['apps'] })
      toast.success('Rule priorities saved')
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
        if (o) setSel(rulePriorities(app, rule))
        onOpenChange(o)
      }}
      onClose={() => setErr(null)}
      title="Priorities of a sender rule"
      description={
        <>
          Mail from <Mono className="text-ink">{rule}</Mono> may use only the priorities checked here.
        </>
      }
      footer={
        <>
          <Button onClick={() => onOpenChange(false)}>Cancel</Button>
          <Button variant="primary" type="submit" form="rule-priorities-form" loading={busy} disabled={sel.length === 0}>
            Save
          </Button>
        </>
      }
    >
      <form id="rule-priorities-form" onSubmit={submit} className="space-y-4">
        <ErrorNote error={err} />
        <fieldset className="space-y-2">
          <legend className="sr-only">Allowed priorities</legend>
          {PRIORITIES.map((p) => (
            <label key={p} className="flex items-start gap-2.5 rounded-md border border-rule px-3 py-2 text-[13.5px] has-checked:border-accent/50">
              <input
                type="checkbox"
                className="mt-0.5 size-4 accent-[var(--accent)]"
                checked={sel.includes(p)}
                onChange={(e) => setSel((x) => (e.target.checked ? [...x, p].sort() : x.filter((y) => y !== p)))}
              />
              <span>
                <span className="font-medium">
                  {p} · {priorityLabel[p]}
                </span>
                {p < app.max_priority && <span className="ml-1.5 text-[12px] text-muted">(lowered to {priorityLabel[app.max_priority].toLowerCase()} for this application)</span>}
                <span className="block text-[12.5px] text-muted">{hints[p]}</span>
              </span>
            </label>
          ))}
        </fieldset>
        {notes.map((n) => (
          <Note key={n.text} tone={n.tone} icon={<TriangleAlert />}>
            {n.text}
          </Note>
        ))}
        <p className="text-[12.5px] text-muted">
          The most specific rule that matches the From address decides: an exact address, then the longest prefix, then{' '}
          <Mono>*@domain</Mono>. A message with another priority is refused with <Mono>priority_not_allowed_for_sender</Mono>{' '}
          (SMTP: 550 5.7.1).
        </p>
      </form>
    </Dialog>
  )
}
