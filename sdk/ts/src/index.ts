// @openoutbox/node: the small server-side SDK for OpenOutbox, a self-hosted mail sending service on Amazon SES.
//
//   import { Mail } from '@openoutbox/node'
//   const mail = new Mail({ apiKey: process.env.OPENOUTBOX_API_KEY! })
//   await mail.send({
//     from: 'Acme <noreply@acme.example>',
//     to: 'veli@example.com',
//     replyTo: 'destek@acme.example',
//     subject: 'Şifre sıfırlama',
//     html, text,
//     priority: 'critical',
//     idempotencyKey: `reset-${userId}-${tokenId}`, // optional; generated when absent
//   })
//
// The application keeps no queue, retry, SES or bounce logic: OpenOutbox does. The SDK speaks the Connect protocol's
// JSON form over fetch (no dependencies), retries network errors and `unavailable` / `deadline_exceeded` answers
// with the same idempotency key, and throws one error type. It never logs: addresses never reach a log line from here.

/**
 * The service's host name on a shared container network (a service named openoutbox). Set baseUrl explicitly, with
 * https outside a private network: the token travels as a bearer header.
 */
export const DEFAULT_BASE_URL = 'http://openoutbox:8080'

export type Priority = 'critical' | 'transactional' | 'bulk'

/** "Name <a@b.c>", "a@b.c" or an object. */
export type AddressInput = string | { email: string; name?: string }

export interface Attachment {
  filename: string
  contentType: string
  content: Uint8Array
}

export interface Message {
  /** Optional when the application has a default From address; a From without a name gets the default name. */
  from?: AddressInput
  to: AddressInput | AddressInput[]
  replyTo?: AddressInput
  subject: string
  html?: string
  text?: string
  attachments?: Attachment[]
  priority?: Priority
  tags?: Record<string, string>
  /** Make retries across process restarts safe by passing your own event id. Generated when absent. */
  idempotencyKey?: string
  /** Platform applications only (acts_for): the application the message belongs to. */
  onBehalfOf?: string
  /** Allow-listed extra headers: List-Unsubscribe, List-Unsubscribe-Post ("List-Unsubscribe=One-Click"), List-Id. */
  headers?: Record<string, string>
  /** Send even to suppressed recipients. Only with priority 'critical' (account / moderation mail). */
  bypassSuppression?: boolean
}

export type Status =
  | 'queued' | 'sending' | 'sent' | 'delivered' | 'bounced' | 'complained' | 'suppressed' | 'rejected' | 'failed' | 'test'

export interface SendResult {
  messageId: string
  /** queued, test (test token: recorded, not sent) or suppressed (recipient on the suppression list) */
  status: Status
  priority: Priority
}

export interface MailEvent {
  eventId: string
  messageId: string
  type: string
  detail: string
  occurredAt: string
}

/** One suppression entry of an address for one of the application's own sender domains. */
export interface Suppression {
  senderDomain: string
  /** bounce, transient, complaint or manual */
  reason: string
  /** RFC 3339 */
  createdAt: string
  /** RFC 3339; empty when permanent */
  expiresAt: string
}

/** A sender domain's state; '' when the domain is not registered (detail is then domain_not_registered). */
export type DomainStatus = '' | 'pending' | 'verifying' | 'ready' | 'broken' | 'external'

/** One sender rule of the application, as getIdentity returns it. */
export interface IdentitySender {
  /** The rule as stored: an address, every address of a domain ("*@acme.example") or a prefix ("noreply-*@acme.example"). */
  pattern: string
  domain: string
  status: DomainStatus
  /** Machine-readable reason when not ready. */
  detail: string
  /** Send takes a From address of this rule now: the domain is ready and the rule allows the address. */
  sendable: boolean
}

/** Who the token is and which senders its application may use. */
export interface Identity {
  app: { slug: string; name: string }
  mode: 'live' | 'test'
  /** The token's scopes, as stored. */
  scopes: string[]
  /** Absent when the application has no default; address is '' when only a default name is set. */
  defaultFrom?: { address: string; name: string }
  senders: IdentitySender[]
}

export interface MailOptions {
  /** oobs_live_… or oobs_test_… (kbms_ secrets of earlier releases are accepted too) */
  apiKey: string
  baseUrl?: string
  /** One attempt's timeout in milliseconds (default 10 000). */
  timeoutMs?: number
  /** Extra attempts after the first for retryable failures (default 3). */
  retries?: number
  /** First backoff in milliseconds (default 200, then ×4). */
  retryBaseMs?: number
  fetch?: typeof fetch
}

/**
 * Every failure. `reason` is the service's machine-readable reason (sender_not_allowed, domain_not_ready, hourly_limit,
 * idempotency_key_reused, …); `code` the Connect code; `unavailable` is true when the service could not be reached after
 * the retries (the caller may try again later; nothing was queued twice).
 */
export class MailError extends Error {
  readonly code: string
  readonly reason: string
  readonly unavailable: boolean
  constructor(code: string, reason: string, unavailable: boolean) {
    super(`openoutbox: ${code}: ${reason}`)
    this.name = 'MailError'
    this.code = code
    this.reason = reason
    this.unavailable = unavailable
  }
}

const RETRYABLE = new Set(['unavailable', 'deadline_exceeded', 'unknown', 'aborted'])

const PRIORITY_TO_WIRE: Record<Priority, string> = {
  critical: 'PRIORITY_CRITICAL',
  transactional: 'PRIORITY_TRANSACTIONAL',
  bulk: 'PRIORITY_BULK',
}

function priorityFromWire(p: string | undefined): Priority {
  switch (p) {
    case 'PRIORITY_CRITICAL':
      return 'critical'
    case 'PRIORITY_BULK':
      return 'bulk'
    default:
      return 'transactional'
  }
}

function statusFromWire(s: string | undefined): Status {
  return (s ?? 'STATUS_QUEUED').replace(/^STATUS_/, '').toLowerCase() as Status
}

function domainStatusFromWire(s: string | undefined): DomainStatus {
  const v = (s ?? '').replace(/^DOMAIN_STATUS_/, '').toLowerCase()
  return (['pending', 'verifying', 'ready', 'broken', 'external'] as const).find((x) => x === v) ?? ''
}

/** Parses "Name <a@b.c>" or "a@b.c" into the API's address object. */
export function parseAddress(a: AddressInput): { email: string; name?: string } {
  if (typeof a !== 'string') return a
  const m = /^\s*(.*?)\s*<([^<>\s]+)>\s*$/.exec(a)
  if (m) {
    const name = (m[1] ?? '').replace(/^"(.*)"$/, '$1')
    return name ? { email: m[2]!, name } : { email: m[2]! }
  }
  return { email: a.trim() }
}

function base64(bytes: Uint8Array): string {
  let s = ''
  for (const b of bytes) s += String.fromCharCode(b)
  return btoa(s)
}

function newKey(): string {
  return `sdk-${crypto.randomUUID()}`
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

export class Mail {
  readonly #apiKey: string
  readonly #baseUrl: string
  readonly #timeoutMs: number
  readonly #retries: number
  readonly #retryBaseMs: number
  readonly #fetch: typeof fetch

  constructor(opts: MailOptions) {
    if (!/^(oobs|kbms)_(live|test)_/.test(opts.apiKey ?? '')) {
      throw new MailError('invalid_argument', 'api_key_format', false)
    }
    this.#apiKey = opts.apiKey
    this.#baseUrl = (opts.baseUrl ?? DEFAULT_BASE_URL).replace(/\/+$/, '')
    this.#timeoutMs = opts.timeoutMs ?? 10_000
    this.#retries = opts.retries ?? 3
    this.#retryBaseMs = opts.retryBaseMs ?? 200
    this.#fetch = opts.fetch ?? fetch
  }

  async #call<T>(method: string, body: unknown): Promise<T> {
    let delay = this.#retryBaseMs
    for (let attempt = 0; ; attempt++) {
      let code = 'unavailable'
      let reason = 'unreachable'
      try {
        const res = await this.#fetch(`${this.#baseUrl}/openoutbox.v1.MailService/${method}`, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'Connect-Protocol-Version': '1',
            Authorization: `Bearer ${this.#apiKey}`,
            'User-Agent': 'openoutbox-ts/0.2',
          },
          body: JSON.stringify(body),
          signal: AbortSignal.timeout(this.#timeoutMs),
        })
        const text = await res.text()
        if (res.ok) return (text ? JSON.parse(text) : {}) as T
        try {
          const err = JSON.parse(text) as { code?: string; message?: string }
          code = err.code ?? `http_${res.status}`
          reason = err.message ?? ''
        } catch {
          code = res.status >= 500 ? 'unavailable' : `http_${res.status}`
          reason = `http_${res.status}`
        }
      } catch (e) {
        // network error or timeout: retryable
        code = (e as Error)?.name === 'TimeoutError' ? 'deadline_exceeded' : 'unavailable'
        reason = code === 'deadline_exceeded' ? 'timeout' : 'unreachable'
      }
      const retryable = RETRYABLE.has(code)
      if (!retryable || attempt >= this.#retries) {
        throw new MailError(code, reason, retryable)
      }
      await sleep(delay)
      delay *= 4
    }
  }

  /** Queues a message. Retries reuse one idempotency key, so a message is queued at most once. */
  async send(m: Message): Promise<SendResult> {
    const to = (Array.isArray(m.to) ? m.to : [m.to]).map(parseAddress)
    const body: Record<string, unknown> = {
      idempotencyKey: m.idempotencyKey ?? newKey(),
      to,
      subject: m.subject,
    }
    if (m.from) body.from = parseAddress(m.from)
    if (m.replyTo) body.replyTo = parseAddress(m.replyTo)
    if (m.html) body.html = m.html
    if (m.text) body.text = m.text
    if (m.priority) body.priority = PRIORITY_TO_WIRE[m.priority]
    if (m.tags) body.tags = m.tags
    if (m.onBehalfOf) body.onBehalfOf = m.onBehalfOf
    if (m.headers && Object.keys(m.headers).length) body.headers = m.headers
    if (m.bypassSuppression) body.bypassSuppression = true
    if (m.attachments?.length) {
      body.attachments = m.attachments.map((a) => ({ filename: a.filename, contentType: a.contentType, content: base64(a.content) }))
    }
    const r = await this.#call<{ messageId: string; status?: string; priority?: string }>('Send', body)
    return { messageId: r.messageId, status: statusFromWire(r.status), priority: priorityFromWire(r.priority) }
  }

  /**
   * Lifts an address's bounce suppression for this application's own sender domains (the user's "resume delivery").
   * Needs a live token with scope suppressions:write; complaints are lifted only by an operator. Returns how many
   * entries were removed.
   */
  async removeSuppression(address: string): Promise<number> {
    const r = await this.#call<{ removed?: number }>('RemoveSuppression', { address })
    return r.removed ?? 0
  }

  /**
   * Whether an address is suppressed for this application's own sender domains, and why: one entry per sender domain,
   * an empty list when it is not suppressed. Needs scope read (test tokens work too). Shared domains and other
   * applications' domains are never reported.
   */
  async getSuppression(address: string): Promise<Suppression[]> {
    const r = await this.#call<{ suppressions?: Partial<Suppression>[] }>('GetSuppression', { address })
    return (r.suppressions ?? []).map((x) => ({
      senderDomain: x.senderDomain ?? '',
      reason: x.reason ?? '',
      createdAt: x.createdAt ?? '',
      expiresAt: x.expiresAt ?? '',
    }))
  }

  /**
   * Who the token is: its application, mode and scopes, the application's default From, and the application's sender
   * rules with their domain's state and whether Send would take them now. Needs scope read (test tokens work too). Only
   * the token's own application is returned; an exact address another application reserved is left out.
   */
  async getIdentity(): Promise<Identity> {
    type Wire = {
      app?: { slug?: string; name?: string }
      mode?: string
      scopes?: string[]
      defaultFrom?: { address?: string; name?: string }
      senders?: { pattern?: string; domain?: string; status?: string; detail?: string; sendable?: boolean }[]
    }
    const r = await this.#call<Wire>('GetIdentity', {})
    const out: Identity = {
      app: { slug: r.app?.slug ?? '', name: r.app?.name ?? '' },
      mode: r.mode === 'live' ? 'live' : 'test',
      scopes: r.scopes ?? [],
      senders: (r.senders ?? []).map((x) => ({
        pattern: x.pattern ?? '',
        domain: x.domain ?? '',
        status: domainStatusFromWire(x.status),
        detail: x.detail ?? '',
        sendable: x.sendable ?? false,
      })),
    }
    if (r.defaultFrom) out.defaultFrom = { address: r.defaultFrom.address ?? '', name: r.defaultFrom.name ?? '' }
    return out
  }

  /** The application's message events after `cursor` (empty: from the oldest kept), and the cursor for next time. */
  async events(cursor = '', limit = 100): Promise<{ events: MailEvent[]; cursor: string }> {
    const r = await this.#call<{ events?: MailEvent[]; nextCursor?: string }>('ListEvents', { after: cursor, limit })
    return { events: r.events ?? [], cursor: r.nextCursor ?? cursor }
  }
}
