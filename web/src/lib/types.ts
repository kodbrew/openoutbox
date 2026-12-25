// JSON shapes of the admin API (internal/admin). Times are RFC 3339 strings.

import type { Overlap } from './senders'
import type { ReplyToMode } from './replyto'

export type Role = 'admin' | 'viewer'

export interface User {
  id: string
  email: string
  name: string
  role: Role
  sso: boolean
  has_password: boolean
  disabled_at: string | null
  last_login_at: string | null
  created_at: string
}

export interface Session {
  user: User
  csrf_token: string
  local_auth: boolean
  oidc: boolean
  /** How this browser signed in; a single sign-on session ends 12 hours after sign-in. */
  session?: { method: 'password' | 'setup_link' | 'oidc'; expires_at: string; max_expires_at: string }
}

export interface AuthConfig {
  local: boolean
  oidc: boolean
  oidc_label: string
}

export interface App {
  slug: string
  name: string
  max_priority: number
  default_priority: number
  weight: number
  hourly_limit: number
  daily_limit: number
  acts_for: string[] | null
  /** Used when a request has no From address ('' = none); it must pass the sender rules. */
  default_from: string
  /** Used when a request's From has no display name. */
  default_from_name: string
  reply_to_mode: ReplyToMode
  /** The allowed domains of the 'domains' mode. */
  reply_to_domains: string[] | null
  sender_zones: string[] | null
  sender_rules: string[] | null
  reserved_addresses: string[] | null
  reputation_paused: boolean
  reputation_reason: string
  reputation_paused_at: string | null
  /** What the gate saw when it stopped the application (null: not stopped, or stopped before snapshots were kept). */
  reputation_snapshot?: ReputationSnapshot | null
  created_at: string
  /** Rules that match an address reserved for another application (the reservation wins). */
  overlaps: Overlap[] | null
  /** Why the sender rules no longer allow the default From ('' when they do): requests relying on it are refused. */
  default_from_issue?: '' | 'sender_not_allowed' | 'sender_reserved'
  /** The priorities each sender rule allows (1 critical, 2 transactional, 3 bulk). */
  rule_priorities?: Record<string, number[]> | null
}

export type DomainStatus = 'pending' | 'verifying' | 'ready' | 'broken' | 'external'

export interface Domain {
  domain: string
  status: DomainStatus
  detail: string
  dns_mode: '' | 'auto' | 'manual'
  checked_at: string | null
  ready_since: string | null
  ses_identity: boolean
  mail_from: string
  /** The MAIL FROM setting: `<label>.<domain>`, or '' for no custom MAIL FROM. */
  mail_from_label: string
  identity_existing: boolean
  /** SES's state of the custom MAIL FROM; it never holds the domain back (SES uses its own until it succeeds). */
  mail_from_status: MailFromStatus
  /** Records at the MAIL FROM name OpenOutbox does not own (another MX or SPF record); '' when none. */
  mail_from_conflict: string
  /** What the domain sends, as an admin said it; a hint for guidance only. */
  purpose?: DomainPurpose
  /** Ready before this release or set ready by hand: OpenOutbox only checks it and never changes its identity or records. */
  check_only?: boolean
  /** No SES identity of its own: it sends under a verified parent domain's identity. */
  identity_parent?: boolean
  /** The identity signs with its own DKIM key (BYODKIM); SES alone checks its TXT record. */
  dkim_external?: boolean
}

export type DomainPurpose = '' | 'transactional' | 'marketing' | 'mixed'

/** A domain's reputation sample: live mail from it sent in the gate's window, with the gate's lines to compare. */
export interface DomainRates {
  domain: string
  window_hours: number
  sent: number
  bounced: number
  complained: number
  bounce_rate: number
  complaint_rate: number
  thresholds: Thresholds
}

export type MailFromStatus = '' | 'pending' | 'success' | 'failed' | 'temporary_failure'

export type RecordState = 'ok' | 'missing' | 'differs' | 'in_use'

export interface DnsRecord {
  type: 'CNAME' | 'MX' | 'TXT'
  name: string
  value: string
  priority?: number
  status: RecordState
  /** dkim: required for ready; mail_from: for the custom MAIL FROM; dmarc: recommended. */
  purpose: 'dkim' | 'mail_from' | 'dmarc'
  required: boolean
  current?: string[]
}

export interface DomainDns {
  domain: Domain
  records: DnsRecord[]
  automation: boolean
  checked_now: string
}

export interface Token {
  id: string
  app: string
  mode: 'live' | 'test'
  scopes: string[]
  label: string
  created_at: string
  last_used_at: string | null
  expires_at: string | null
  revoked_at: string | null
}

export const TOKEN_SCOPES = ['send', 'read', 'relay', 'domains:write', 'suppressions:write'] as const

export interface FeedbackSummary {
  days: number
  domains: { sender_domain: string; suppressions: Record<string, number> | null; bounces: number; complaints: number }[]
}

export interface FeedbackEvent {
  id: number
  message_id: string
  app: string
  sender_domain: string
  type: 'bounced' | 'complained'
  detail: string
  occurred_at: string
}

export interface Suppression {
  sender_domain: string
  masked: string
  reason: 'bounce' | 'complaint' | 'transient' | 'manual' | string
  created_at: string
  last_at: string | null
  expires_at: string | null
}

export interface Thresholds {
  min_sent: number
  bounce_stop: number
  complaint_stop: number
  /** An hour below these is clean; a stop lifts by itself after two clean hours. Not a warning. */
  bounce_resume: number
  complaint_resume: number
  min_paused_minutes: number
  auto_resume_every_hours: number
}

/** The counts, rates and thresholds at the moment the reputation gate stopped an application. */
export interface ReputationSnapshot {
  sent: number
  bounced: number
  complained: number
  bounce_rate: number
  complaint_rate: number
  window_hours: number
  min_sent: number
  bounce_stop: number
  complaint_stop: number
}

export interface AppReputation {
  app: string
  sent: number
  bounced: number
  complained: number
  bounce_rate: number
  complaint_rate: number
  paused: boolean
  reason: string
  paused_at: string | null
  auto_resumed_at: string | null
  /** The rates at the stop; the fields above are the last 24 hours now. */
  snapshot?: ReputationSnapshot | null
}

export interface Reputation {
  window_hours: number
  apps: AppReputation[]
  thresholds: Thresholds
}

export type MessageStatus =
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

export const MESSAGE_STATUSES: MessageStatus[] = [
  'queued',
  'sending',
  'sent',
  'delivered',
  'bounced',
  'complained',
  'suppressed',
  'rejected',
  'failed',
  'test',
]

export interface MessageEvent {
  id: number
  type: string
  detail: string
  detail_hidden?: boolean
  occurred_at: string
}

export interface Message {
  id: string
  app: string
  caller_app: string
  token_id: string
  mode: 'live' | 'test'
  kind: 'app' | 'relay'
  priority: number
  status: MessageStatus
  from: string
  recipient_domain: string
  recipient_count: number
  tags: Record<string, string> | null
  attempts: number
  ses_message_id: string
  created_at: string
  sent_at: string | null
  updated_at: string
  content_purged: boolean
  addresses_reduced: boolean
  bypass_suppression: boolean
  /** The subject's first 40 characters: admins only, in the message list (each list is audited). */
  subject_preview?: string
  /** Set when the message waits because it goes to more recipients than this, what the queue may send to in 24 hours. */
  daily_share?: number
  events?: MessageEvent[]
}

export interface MessageContent {
  subject: string
  from_name: string
  reply_to: string
  recipients: string[] | null
  html: string
  text: string
  headers: Record<string, string> | null
  last_error: string
  attachments: { filename: string; content_type: string; size: number }[]
  content_purged: boolean
  addresses_reduced: boolean
  /** The failed / rejected events' detail (hidden in the event list: it can echo an address). */
  event_details: MessageEvent[]
}

export interface VolumeRow {
  bucket: string
  app: string
  priority: number
  status: MessageStatus
  kind: 'app' | 'relay'
  messages: number
  recipients: number
}

export interface Volume {
  from: string
  to: string
  bucket: 'hour' | 'day'
  rows: VolumeRow[]
}

export type SendState = 'normal' | 'paused' | 'warmup' | 'paused_quota' | 'manual'

/** One sending limit: recipients per second, or per rolling 24 hours. A null applied or queue value is "no limit". */
export interface SendingLimit {
  /** The account's value; null: never read, or no limit (ses_unlimited). */
  ses: number | null
  ses_unlimited: boolean
  /** The value an admin set; null: automatic. */
  manual: number | null
  /** The value from the environment. */
  setting: number | null
  applied: number | null
  source: 'manual' | 'ses' | 'setting' | 'not_read' | 'fixed'
  /** The source's value is above the account's, so the account's applies. */
  capped: boolean
  queue: number | null
  relay: number
  read_at: string | null
  /** A read after read_at failed. */
  failed_at: string | null
}

export interface SendingLimits {
  /** Goes up with every manual change; a change names the one it was made on. */
  revision: number
  rate: SendingLimit
  daily: SendingLimit
}

export interface Sending {
  state: SendState
  resume_at: string | null
  warm_start: string | null
  changed_at: string
  manual_by: string
  manual_reason: string
  /** false: the log sender, which has no SES account. */
  ses_sender: boolean
  relay_enabled: boolean
  /** OPENOUTBOX_RELAY_DAILY: the relay gets this much of the daily limit, but at most half. */
  relay_daily: number
  /** Recipients per second at this moment: lower than the applied rate while warming up, 0 while paused. */
  rate_now: number
  limits: SendingLimits
  usage: {
    app_sent_24h: number
    relay_sent_24h: number
    app_window_frees_at: string | null
    relay_window_frees_at: string | null
  }
}

export interface Setting {
  key: string
  value: string
  source: 'db' | 'env'
  env_value: string
  unit: 'days' | ''
  min?: number
  max?: number
  options?: string[]
  updated_at?: string
  updated_by?: string
}

export interface AuditEntry {
  id: number
  user_id: string | null
  actor: string
  action: string
  target: string
  before: unknown
  after: unknown
  at: string
}
