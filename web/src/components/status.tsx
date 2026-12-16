import { AlertTriangle, Check, CircleDashed, Clock, Minus, Pause, Play, X } from 'lucide-react'
import type { DomainStatus, MessageStatus, RecordState, Role, SendState } from '@/lib/types'
import { Badge, type Tone } from './ui/misc'

const domainTone: Record<DomainStatus, Tone> = {
  ready: 'ok',
  pending: 'amber',
  verifying: 'amber',
  broken: 'rose',
  external: 'neutral',
}

export function DomainStatusBadge({ status }: { status: DomainStatus }) {
  const Icon = status === 'ready' ? Check : status === 'broken' ? AlertTriangle : status === 'external' ? Minus : Clock
  return (
    <Badge tone={domainTone[status] ?? 'neutral'}>
      <Icon />
      {status}
    </Badge>
  )
}

const messageTone: Record<MessageStatus, Tone> = {
  queued: 'neutral',
  sending: 'accent',
  sent: 'accent',
  delivered: 'ok',
  bounced: 'rose',
  complained: 'rose',
  suppressed: 'amber',
  rejected: 'amber',
  failed: 'rose',
  test: 'neutral',
}

export function MessageStatusBadge({ status }: { status: MessageStatus }) {
  return <Badge tone={messageTone[status] ?? 'neutral'}>{status}</Badge>
}

/** One DNS record's state: ok, missing, or differs (public DNS has another value). */
export function RecordStateBadge({ state }: { state: RecordState }) {
  switch (state) {
    case 'ok':
      return (
        <Badge tone="ok">
          <Check />
          ok
        </Badge>
      )
    case 'differs':
      return (
        <Badge tone="rose">
          <X />
          differs
        </Badge>
      )
    case 'in_use':
      return (
        <Badge tone="rose">
          <X />
          in use
        </Badge>
      )
    default:
      return (
        <Badge tone="amber">
          <CircleDashed />
          missing
        </Badge>
      )
  }
}

export const sendStateLabel: Record<SendState, string> = {
  normal: 'Sending',
  warmup: 'Warming up',
  paused: 'Cooling down',
  paused_quota: 'Quota used up',
  manual: 'Paused',
}

export function SendStateBadge({ state }: { state: SendState }) {
  const tone: Tone = state === 'normal' ? 'ok' : state === 'warmup' ? 'accent' : state === 'manual' ? 'rose' : 'amber'
  return (
    <Badge tone={tone}>
      {state === 'manual' ? <Pause /> : <Play />}
      {sendStateLabel[state] ?? state}
    </Badge>
  )
}

export function RoleBadge({ role }: { role: Role }) {
  return <Badge tone={role === 'admin' ? 'accent' : 'neutral'}>{role}</Badge>
}

export function ModeBadge({ mode }: { mode: 'live' | 'test' }) {
  return <Badge tone={mode === 'live' ? 'ok' : 'amber'}>{mode}</Badge>
}
