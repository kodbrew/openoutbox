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

/** A message's state; 'unknown' for a state this version of the SDK does not know. */
export type Status =
  | 'queued'
  | 'sending'
  | 'sent'
  | 'delivered'
  | 'bounced'
  | 'complained'
  | 'suppressed'
  | 'rejected'
  | 'failed'
  | 'test'
  | 'unknown'

/** Options for one call. */
export interface CallOptions {
  /**
   * Cancels the call, including its retries. A cancelled call throws OpenOutboxError with code 'canceled' (reason
   * 'canceled', or 'deadline_exceeded' for an AbortSignal.timeout signal) and is not retried.
   */
  signal?: AbortSignal
}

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
  /** One attempt's timeout in milliseconds, above 0 (default 10 000). */
  timeoutMs?: number
  /** Extra attempts after the first for retryable failures, a whole number of 0 or more (default 3; 0: one attempt). */
  retries?: number
  /** First backoff in milliseconds, 0 or more (default 200, then ×4, with ±20 % jitter). */
  retryBaseMs?: number
  fetch?: typeof fetch
}

/**
 * Every failure. `reason` is the service's machine-readable reason (sender_not_allowed, domain_not_ready, hourly_limit,
 * idempotency_key_reused, …); `code` the Connect code; `unavailable` is true when the service could not be reached after
 * the retries (the caller may try again later; nothing was queued twice). Network errors are `unavailable` /
 * `unreachable`, timeouts `deadline_exceeded` / `timeout`, a cancelled `signal` `canceled`, a redirect (never
 * followed) `http_3xx` such as `http_307`, and an answer the SDK cannot use `internal` / `invalid_response`. An HTTP
 * error without a Connect body maps like connect-go (400 internal, 401 unauthenticated, 403 permission_denied, 404
 * unimplemented, 429/502/503/504 unavailable, others unknown) with reason `http_<status>`. The constructor throws it
 * with code `invalid_argument` for a bad apiKey, baseUrl or option.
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

const STATUSES: readonly Status[] = [
  'queued', 'sending', 'sent', 'delivered', 'bounced', 'complained', 'suppressed', 'rejected', 'failed', 'test',
]

/** An absent (zero) status is queued; a status this version does not know is 'unknown'. The same in every SDK. */
function statusFromWire(s: string | undefined): Status {
  if (s === undefined || s === 'STATUS_UNSPECIFIED') return 'queued'
  const v = s.replace(/^STATUS_/, '').toLowerCase()
  return STATUSES.find((x) => x === v) ?? 'unknown'
}

function domainStatusFromWire(s: string | undefined): DomainStatus {
  const v = (s ?? '').replace(/^DOMAIN_STATUS_/, '').toLowerCase()
  return (['pending', 'verifying', 'ready', 'broken', 'external'] as const).find((x) => x === v) ?? ''
}

/** Parses "Name <a@b.c>" or "a@b.c" into the API's address object. */
export function parseAddress(a: AddressInput): { email: string; name?: string } {
  if (typeof a !== 'string') return a
  // String scanning instead of one regular expression: linear time on any input.
  const s = a.trim()
  const open = s.lastIndexOf('<')
  const email = s.slice(open + 1, -1)
  if (s.endsWith('>') && open >= 0 && email && !/[<>\s]/.test(email)) {
    let name = s.slice(0, open).trim()
    if (name.length >= 2 && name.startsWith('"') && name.endsWith('"')) name = name.slice(1, -1)
    return name ? { email, name } : { email }
  }
  return { email: s }
}

// Node's Buffer, typed locally so the package needs no Node type definitions.
type NodeBuffer = { from(b: ArrayBufferLike, offset: number, length: number): { toString(encoding: 'base64'): string } }

function base64(bytes: Uint8Array): string {
  const Buffer = (globalThis as { Buffer?: NodeBuffer }).Buffer
  if (Buffer) return Buffer.from(bytes.buffer, bytes.byteOffset, bytes.byteLength).toString('base64')
  let s = ''
  for (const b of bytes) s += String.fromCharCode(b)
  return btoa(s)
}

function newKey(): string {
  return `sdk-${crypto.randomUUID()}`
}

/** Waits ms, or less when signal aborts. */
function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const done = () => {
      clearTimeout(timer)
      signal?.removeEventListener('abort', done)
      resolve()
    }
    const timer = setTimeout(done, ms)
    signal?.addEventListener('abort', done, { once: true })
  })
}

/** How connect-go maps an HTTP status without a Connect error body to a code. */
const HTTP_TO_CODE: Record<number, string> = {
  400: 'internal',
  401: 'unauthenticated',
  403: 'permission_denied',
  404: 'unimplemented',
  429: 'unavailable',
  502: 'unavailable',
  503: 'unavailable',
  504: 'unavailable',
}

function errorFromHttp(status: number, text: string): { code: string; reason: string } {
  let err: unknown
  try {
    err = JSON.parse(text)
  } catch {
    err = undefined
  }
  if (err && typeof err === 'object' && typeof (err as { code?: unknown }).code === 'string') {
    return { code: (err as { code: string }).code, reason: str((err as { message?: unknown }).message) }
  }
  return { code: HTTP_TO_CODE[status] ?? 'unknown', reason: `http_${status}` }
}

/** The answer of a 2xx: a JSON object, or invalid_response (not retried: the server did answer). */
function parseObject(text: string): unknown {
  let v: unknown
  try {
    v = text ? JSON.parse(text) : {}
  } catch {
    v = undefined
  }
  if (typeof v !== 'object' || v === null || Array.isArray(v)) {
    throw new OpenOutboxError('internal', 'invalid_response', false)
  }
  return v
}

/** The user:password@ part of a URL, which an error message must not echo. */
const withoutUserinfo = (u: string) => u.replace(/^((?:[^:/?#]+:)?\/\/)?[^/?#]*@/, '$1')

function checkOptions(o: OpenOutboxOptions): void {
  const bad = (message: string) => new OpenOutboxError('invalid_argument', 'invalid_config', false, `openoutbox: ${message}`)
  if (o.timeoutMs !== undefined && !(Number.isFinite(o.timeoutMs) && o.timeoutMs > 0)) {
    throw bad('timeoutMs must be a finite number above 0')
  }
  if (o.retries !== undefined && !(Number.isInteger(o.retries) && o.retries >= 0)) {
    throw bad('retries must be a whole number, 0 or more')
  }
  if (o.retryBaseMs !== undefined && !(Number.isFinite(o.retryBaseMs) && o.retryBaseMs >= 0)) {
    throw bad('retryBaseMs must be a finite number, 0 or more')
  }
}

/** The backoff before a retry: ±20 % around the nominal delay, so clients do not retry in step. */
const jitter = (ms: number) => ms * (0.8 + Math.random() * 0.4)

const LOOPBACK_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]'])

/** https, or plain http on a loopback host or with allowInsecureHttp; the same rule in every OpenOutbox SDK. */
function checkBaseUrl(baseUrl: string | undefined, allowInsecureHttp: boolean): string {
  const bad = (reason: string, message: string) => new OpenOutboxError('invalid_argument', reason, false, message)
  const shown = withoutUserinfo(String(baseUrl ?? ''))
  let u: URL
  try {
    u = new URL(baseUrl ?? '')
  } catch {
    throw bad('base_url_format', `openoutbox: baseUrl must be an http(s) URL with a host, got "${shown}"`)
  }
  if ((u.protocol !== 'https:' && u.protocol !== 'http:') || !u.hostname) {
    throw bad('base_url_format', `openoutbox: baseUrl must be an http(s) URL with a host, got "${shown}"`)
  }
  if (u.protocol === 'http:' && !allowInsecureHttp && !LOOPBACK_HOSTS.has(u.hostname)) {
    throw bad(
      'insecure_base_url',
      `openoutbox: baseUrl must use https, got "${shown}". Plain http is allowed only for localhost, 127.0.0.1 ` +
        'and ::1, or when you opt in with allowInsecureHttp: true (for a private network only).',
    )
  }
  let out = baseUrl as string
  while (out.endsWith('/')) out = out.slice(0, -1)
  return out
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
    checkOptions(opts)
    this.#apiKey = opts.apiKey
    this.#baseUrl = checkBaseUrl(opts.baseUrl, opts.allowInsecureHttp ?? false)
    this.#timeoutMs = opts.timeoutMs ?? 10_000
    this.#retries = opts.retries ?? 3
    this.#retryBaseMs = opts.retryBaseMs ?? 200
    this.#fetch = opts.fetch ?? fetch
  }

  async #call<T>(method: string, body: unknown, signal?: AbortSignal): Promise<T> {
    const canceled = () =>
      new OpenOutboxError(
        'canceled',
        (signal?.reason as Error | undefined)?.name === 'TimeoutError' ? 'deadline_exceeded' : 'canceled',
        false,
      )
    let delay = this.#retryBaseMs
    for (let attempt = 0; ; attempt++) {
      if (signal?.aborted) throw canceled()
      let res: Response | undefined
      let text = ''
      let failed = false
      let timedOut = false
      try {
        const timeout = AbortSignal.timeout(this.#timeoutMs)
        res = await this.#fetch(`${this.#baseUrl}/openoutbox.v1.MailService/${method}`, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'Connect-Protocol-Version': '1',
            Authorization: `Bearer ${this.#apiKey}`,
            'User-Agent': `openoutbox-node/${VERSION}`,
          },
          body: JSON.stringify(body),
          // An API never needs a redirect: following one would send the key and the message to another URL.
          redirect: 'manual',
          signal: signal ? AbortSignal.any([timeout, signal]) : timeout,
        })
        text = await res.text()
      } catch (e) {
        failed = true
        timedOut = (e as Error)?.name === 'TimeoutError'
      }
      if (signal?.aborted) throw canceled()
      let code: string
      let reason: string
      if (failed || !res) {
        // network error or timeout: retryable
        code = timedOut ? 'deadline_exceeded' : 'unavailable'
        reason = timedOut ? 'timeout' : 'unreachable'
      } else if (res.type === 'opaqueredirect' || (res.status >= 300 && res.status < 400)) {
        const c = res.status ? `http_${res.status}` : 'http_3xx'
        throw new OpenOutboxError(c, c, false)
      } else if (res.ok) {
        return parseObject(text) as T
      } else {
        ;({ code, reason } = errorFromHttp(res.status, text))
      }
      const retryable = RETRYABLE.has(code)
      if (!retryable || attempt >= this.#retries) {
        throw new OpenOutboxError(code, reason, retryable)
      }
      await sleep(jitter(delay), signal)
      delay *= 4
    }
  }

  /** Queues a message. Retries reuse one idempotency key, so a message is queued at most once. */
  async send(m: Message, opts: CallOptions = {}): Promise<SendResult> {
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
    const r = await this.#call<{ messageId?: string; status?: string; priority?: string }>('Send', body, opts.signal)
    if (!str(r.messageId)) throw new OpenOutboxError('internal', 'invalid_response', false)
    return { messageId: str(r.messageId), status: statusFromWire(r.status), priority: priorityFromWire(r.priority) }
  }

  /** The current status and the event history of one message sent with the same application. Needs scope read. */
  async getMessage(messageId: string, opts: CallOptions = {}): Promise<MessageInfo> {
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
    const m = (await this.#call<Wire>('GetMessage', { messageId }, opts.signal)).message ?? {}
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
  async removeSuppression(address: string, opts: CallOptions = {}): Promise<number> {
    const r = await this.#call<{ removed?: number }>('RemoveSuppression', { address }, opts.signal)
    return r.removed ?? 0
  }

  /**
   * Whether an address is suppressed for this application's own sender domains, and why: one entry per sender domain,
   * an empty list when it is not suppressed. Needs scope read (test tokens work too). Shared domains and other
   * applications' domains are never reported.
   */
  async getSuppression(address: string, opts: CallOptions = {}): Promise<Suppression[]> {
    const r = await this.#call<{ suppressions?: Partial<Suppression>[] }>('GetSuppression', { address }, opts.signal)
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
  async getIdentity(opts: CallOptions = {}): Promise<Identity> {
    type Wire = {
      app?: { slug?: string; name?: string }
      mode?: string
      scopes?: string[]
      defaultFrom?: { address?: string; name?: string }
      senders?: { pattern?: string; domain?: string; status?: string; detail?: string; sendable?: boolean }[]
    }
    const r = await this.#call<Wire>('GetIdentity', {}, opts.signal)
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
  async listEvents(cursor = '', limit = 100, opts: CallOptions = {}): Promise<EventPage> {
    const r = await this.#call<{ events?: WireEvent[]; nextCursor?: string }>(
      'ListEvents',
      { after: cursor, limit },
      opts.signal,
    )
    return { events: (r.events ?? []).map(eventFromWire), nextCursor: r.nextCursor || cursor }
  }
}
