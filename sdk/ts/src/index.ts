// @openoutbox/node: the small server-side SDK for OpenOutbox, a self-hosted mail sending service on Amazon SES.
//
//   import { OpenOutbox } from '@openoutbox/node'
//   const mail = new OpenOutbox({ apiKey: process.env.OPENOUTBOX_API_KEY!, baseUrl: 'https://mail.example.com' })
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
// JSON form over fetch (no dependencies), retries network errors, timeouts and the codes `unavailable`,
// `deadline_exceeded`, `unknown` and `aborted` with the same idempotency key, and throws one error type. It never logs:
// addresses never reach a log line from here.

/** This package's version; it is sent in the User-Agent header. */
export const VERSION = '0.3.0'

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

/** One event of a message. A field the server left out is ''. */
export interface MailEvent {
  /** Also the cursor for listEvents. */
  eventId: string
  messageId: string
  /** queued, sent, delivered, bounced, complained, suppressed, rejected, failed, test, … */
  type: string
  /** For example the bounce type; never an address. '' when there is none. */
  detail: string
  /** RFC 3339 */
  occurredAt: string
}

/** A page of events and the cursor to pass next time. */
export interface EventPage {
  events: MailEvent[]
  /** Pass as the cursor next time; equals the cursor you passed when there are no new events. */
  nextCursor: string
}

/** A message's current state and event history, as getMessage returns it. */
export interface MessageInfo {
  messageId: string
  status: Status
  priority: Priority
  from: string
  /** The recipient's domain; the full address is not returned. */
  recipientDomain: string
  onBehalfOf: string
  tags: Record<string, string>
  /** RFC 3339 */
  createdAt: string
  /** RFC 3339; '' until sent */
  sentAt: string
  sesMessageId: string
  events: MailEvent[]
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

export interface OpenOutboxOptions {
  /** oobs_live_… or oobs_test_… (kbms_ secrets of earlier releases are accepted too) */
  apiKey: string
  /**
   * The service's URL, for example https://mail.example.com. It must use https: the token travels in the
   * Authorization header of every request. Plain http is accepted only for localhost, 127.0.0.1 and ::1, or with
   * allowInsecureHttp.
   */
  baseUrl: string
  /** Accept a plain http baseUrl on any host, for example http://openoutbox:8080 on a private container network. */
  allowInsecureHttp?: boolean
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
 * the retries (the caller may try again later; nothing was queued twice). Network errors are `unavailable` /
 * `unreachable`, timeouts `deadline_exceeded` / `timeout`, and an answer the SDK cannot decode `internal` /
 * `invalid_response`. The constructor throws it with code `invalid_argument` for a bad apiKey or baseUrl.
 */
export class OpenOutboxError extends Error {
  readonly code: string
  readonly reason: string
  readonly unavailable: boolean
  constructor(code: string, reason: string, unavailable: boolean, message?: string) {
    super(message ?? `openoutbox: ${code}: ${reason}`)
    this.name = 'OpenOutboxError'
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

/** The backoff before a retry: ±20 % around the nominal delay, so clients do not retry in step. */
const jitter = (ms: number) => ms * (0.8 + Math.random() * 0.4)

const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]'])

/** https, or plain http on a loopback host or with allowInsecureHttp; the same rule in every OpenOutbox SDK. */
function checkBaseUrl(baseUrl: string | undefined, allowInsecureHttp: boolean): string {
  const bad = (reason: string, message: string) => new OpenOutboxError('invalid_argument', reason, false, message)
  let u: URL
  try {
    u = new URL(baseUrl ?? '')
  } catch {
    throw bad('base_url_format', `openoutbox: baseUrl must be an http(s) URL with a host, got "${baseUrl ?? ''}"`)
  }
  if ((u.protocol !== 'https:' && u.protocol !== 'http:') || !u.hostname) {
    throw bad('base_url_format', `openoutbox: baseUrl must be an http(s) URL with a host, got "${baseUrl}"`)
  }
  if (u.protocol === 'http:' && !allowInsecureHttp && !LOOPBACK_HOSTS.has(u.hostname)) {
    throw bad(
      'insecure_base_url',
      `openoutbox: baseUrl must use https, got "${baseUrl}". Plain http is allowed only for localhost, 127.0.0.1 ` +
        'and ::1, or when you opt in with allowInsecureHttp: true (for a private network only).',
    )
  }
  return (baseUrl as string).replace(/\/+$/, '')
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '')

type WireEvent = { eventId?: string; messageId?: string; type?: string; detail?: string; occurredAt?: string }

function eventFromWire(e: WireEvent): MailEvent {
  return {
    eventId: str(e.eventId),
    messageId: str(e.messageId),
    type: str(e.type),
    detail: str(e.detail),
    occurredAt: str(e.occurredAt),
  }
}

/** The OpenOutbox client. Keep the token on your server: never put it in a mobile or browser app. */
export class OpenOutbox {
  readonly #apiKey: string
  readonly #baseUrl: string
  readonly #timeoutMs: number
  readonly #retries: number
  readonly #retryBaseMs: number
  readonly #fetch: typeof fetch

  constructor(opts: OpenOutboxOptions) {
    if (!/^(oobs|kbms)_(live|test)_/.test(opts.apiKey ?? '')) {
      throw new OpenOutboxError('invalid_argument', 'api_key_format', false)
    }
    this.#apiKey = opts.apiKey
    this.#baseUrl = checkBaseUrl(opts.baseUrl, opts.allowInsecureHttp ?? false)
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
      let ok = false
      let text = ''
      try {
        const res = await this.#fetch(`${this.#baseUrl}/openoutbox.v1.MailService/${method}`, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'Connect-Protocol-Version': '1',
            Authorization: `Bearer ${this.#apiKey}`,
            'User-Agent': `openoutbox-node/${VERSION}`,
          },
          body: JSON.stringify(body),
          signal: AbortSignal.timeout(this.#timeoutMs),
        })
        text = await res.text()
        ok = res.ok
        if (!ok) {
          try {
            const err = JSON.parse(text) as { code?: string; message?: string }
            code = err.code ?? `http_${res.status}`
            reason = err.message ?? ''
          } catch {
            code = res.status >= 500 ? 'unavailable' : `http_${res.status}`
            reason = `http_${res.status}`
          }
        }
      } catch (e) {
        // network error or timeout: retryable
        code = (e as Error)?.name === 'TimeoutError' ? 'deadline_exceeded' : 'unavailable'
        reason = code === 'deadline_exceeded' ? 'timeout' : 'unreachable'
      }
      if (ok) {
        // The server did answer, so an answer that is not a JSON object (a proxy's page, a wrong baseUrl) is not retried.
        let v: unknown
        try {
          v = text ? JSON.parse(text) : {}
        } catch {
          v = undefined
        }
        if (typeof v !== 'object' || v === null || Array.isArray(v)) {
          throw new OpenOutboxError('internal', 'invalid_response', false)
        }
        return v as T
      }
      const retryable = RETRYABLE.has(code)
      if (!retryable || attempt >= this.#retries) {
        throw new OpenOutboxError(code, reason, retryable)
      }
      await sleep(jitter(delay))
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
      body.attachments = m.attachments.map((a) => ({
        filename: a.filename,
        contentType: a.contentType,
        content: base64(a.content),
      }))
    }
    const r = await this.#call<{ messageId?: string; status?: string; priority?: string }>('Send', body)
    return { messageId: str(r.messageId), status: statusFromWire(r.status), priority: priorityFromWire(r.priority) }
  }

  /** The current status and the event history of one message sent with the same application. Needs scope read. */
  async getMessage(messageId: string): Promise<MessageInfo> {
    type Wire = {
      message?: {
        messageId?: string
        status?: string
        priority?: string
        from?: string
        recipientDomain?: string
        onBehalfOf?: string
        tags?: Record<string, string>
        createdAt?: string
        sentAt?: string
        sesMessageId?: string
        events?: WireEvent[]
      }
    }
    const m = (await this.#call<Wire>('GetMessage', { messageId })).message ?? {}
    return {
      messageId: str(m.messageId),
      status: statusFromWire(m.status),
      priority: priorityFromWire(m.priority),
      from: str(m.from),
      recipientDomain: str(m.recipientDomain),
      onBehalfOf: str(m.onBehalfOf),
      tags: m.tags ?? {},
      createdAt: str(m.createdAt),
      sentAt: str(m.sentAt),
      sesMessageId: str(m.sesMessageId),
      events: (m.events ?? []).map(eventFromWire),
    }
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

  /**
   * The application's message events after `cursor` (empty: from the oldest kept), oldest first, and the cursor to pass
   * next time. `limit` is 1 to 500. Needs scope read.
   */
  async listEvents(cursor = '', limit = 100): Promise<EventPage> {
    const r = await this.#call<{ events?: WireEvent[]; nextCursor?: string }>('ListEvents', { after: cursor, limit })
    return { events: (r.events ?? []).map(eventFromWire), nextCursor: r.nextCursor || cursor }
  }
}
