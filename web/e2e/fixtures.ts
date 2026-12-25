import type {
  App,
  AuditEntry,
  AuthConfig,
  Domain,
  DomainDns,
  DomainRates,
  FeedbackEvent,
  FeedbackSummary,
  Message,
  MessageContent,
  Reputation,
  ReputationSnapshot,
  Role,
  Sending,
  SendingLimit,
  Session,
  Setting,
  Suppression,
  Thresholds,
  Token,
  User,
  Volume,
  VolumeRow,
} from '@/lib/types'
import { MESSAGE_STATUSES } from '@/lib/types'
import type { FirstRunStatus } from '@/lib/firstrun'

// Demo data for the layout tests: the longest values the API can hold, in example domains only. The types are the
// panel's own, so a new field of an answer fails the type check here.

/** "Now" in every test: the browser's clock is set to it. */
export const NOW = '2026-01-15T10:20:00Z'
const ago = (minutes: number) => new Date(Date.parse(NOW) - minutes * 60_000).toISOString()

export const LONG_DOMAIN = 'transactional-notifications-and-receipts.customer-facing.eu-central.mail.example.com'
export const LONG_ADDRESS = `monthly-statement-and-payment-reminder-notifications@${LONG_DOMAIN}`
/** No place to break a line: no dash, no dot. */
export const LONG_WORD = 'averylongunbrokenvaluewithoutanyplacetobreakalineinit0123456789abcdef'
export const LONG_SLUG = 'monthly-statements-and-payment-reminders-for-business-accounts'
export const LONG_NAME = 'Monthly statements and payment reminders for business accounts in every region'
export const LONG_ID = '0199c2f4-7b1e-7a55-9d3e-5f6a7b8c9d0e'
export const LONG_ERROR = `the request was refused because ${LONG_ADDRESS} is not a sender this application may use (${LONG_WORD})`

/** The same answer with values of the length they usually have. The longest is replaced first: some hold another. */
export function ordinary<T>(answer: T): T {
  const texts: [string, string][] = [
    [LONG_ADDRESS, 'noreply@mail.example.com'],
    [LONG_DOMAIN, 'mail.example.com'],
    [LONG_NAME, 'Example Books'],
    [LONG_SLUG, 'example-books'],
    [LONG_WORD, 'reference-4821'],
    [LONG_WORD.slice(0, 60), 'reports'],
    [LONG_WORD.slice(0, 40), '4f9a21c7'],
    ['Maximiliana Wolfeschlegelsteinhausenbergerdorff-Featherstonehaugh', 'Margaret Hamilton'],
    ['Statement service, production cluster in the central region', 'Statement service'],
  ]
  return JSON.parse(texts.reduce((s, [from, to]) => s.replaceAll(from, to), JSON.stringify(answer)))
}

export const users: User[] = [
  {
    id: 'u-admin', email: 'alex.morgan@example.com', name: 'Alex Morgan', role: 'admin', sso: false, has_password: true,
    disabled_at: null, last_login_at: ago(5), created_at: ago(90_000),
  },
  {
    id: 'u-long', email: LONG_ADDRESS, name: 'Maximiliana Wolfeschlegelsteinhausenbergerdorff-Featherstonehaugh', role: 'admin', sso: false,
    has_password: true, disabled_at: null, last_login_at: ago(9_000), created_at: ago(80_000),
  },
  {
    id: 'u-new', email: `new.${LONG_WORD}@example.com`, name: '', role: 'viewer', sso: false, has_password: false, disabled_at: null,
    last_login_at: null, created_at: ago(60),
  },
  {
    id: 'u-off', email: 'sam.reed@example.com', name: 'Sam Reed', role: 'viewer', sso: true, has_password: false, disabled_at: ago(4_000),
    last_login_at: ago(70_000), created_at: ago(90_000),
  },
]

export const session = (role: Role, long: boolean): Session => ({
  user: { ...users[long ? 1 : 0], role },
  csrf_token: 'csrf',
  local_auth: true,
  oidc: true,
  session: { method: 'password', expires_at: ago(-600), max_expires_at: ago(-9000) },
})

export const authConfig: AuthConfig = { local: true, oidc: true, oidc_label: 'Continue with the Example Corporation identity provider' }
export const firstRun: FirstRunStatus = { state: 'open', closes_at: ago(-14) }

const thresholds: Thresholds = {
  min_sent: 200, bounce_stop: 0.05, complaint_stop: 0.001, bounce_resume: 0.02, complaint_resume: 0.0005, min_paused_minutes: 60,
  auto_resume_every_hours: 168,
}
const snapshot: ReputationSnapshot = {
  sent: 1_234_567, bounced: 98_765, complained: 1_234, bounce_rate: 0.08, complaint_rate: 0.001, window_hours: 24, min_sent: 200,
  bounce_stop: 0.05, complaint_stop: 0.001,
}

const app = (slug: string, over: Partial<App> = {}): App => ({
  slug, name: '', max_priority: 1, default_priority: 2, weight: 1, hourly_limit: 1000, daily_limit: 10_000, acts_for: null,
  default_from: '', default_from_name: '', reply_to_mode: 'sender_domains', reply_to_domains: null, sender_zones: null,
  sender_rules: ['no-reply@example.com'], reserved_addresses: null, reputation_paused: false, reputation_reason: '',
  reputation_paused_at: null, reputation_snapshot: null, created_at: ago(90_000), overlaps: null, default_from_issue: '',
  rule_priorities: null, ...over,
})

export const apps: App[] = [
  app(LONG_SLUG, {
    name: LONG_NAME, max_priority: 2, hourly_limit: 1_000_000, daily_limit: 25_000_000, weight: 100,
    acts_for: ['billing', 'newsletter-and-campaigns', LONG_WORD.slice(0, 60)],
    default_from: LONG_ADDRESS, default_from_name: LONG_NAME, reply_to_mode: 'any',
    sender_zones: [LONG_DOMAIN, 'example.org'],
    sender_rules: [LONG_ADDRESS, `*@${LONG_DOMAIN}`, `${LONG_WORD.slice(0, 60)}*@example.com`, 'no-reply@example.com', '*@new.example.org'],
    reserved_addresses: [LONG_ADDRESS, 'billing@example.com'],
    reputation_paused: true, reputation_reason: 'bounce_rate_repeat', reputation_paused_at: ago(200), reputation_snapshot: snapshot,
    overlaps: [
      { app: LONG_SLUG, rule: `*@${LONG_DOMAIN}`, address: `invoices@${LONG_DOMAIN}`, owner: 'billing' },
      { app: 'newsletter-and-campaigns', rule: `*@${LONG_DOMAIN}`, address: LONG_ADDRESS, owner: LONG_SLUG },
    ],
    default_from_issue: 'sender_not_allowed',
    rule_priorities: { [LONG_ADDRESS]: [1, 2], [`*@${LONG_DOMAIN}`]: [3], 'no-reply@example.com': [1] },
  }),
  app('billing', { name: 'Billing', reply_to_mode: 'domains', reply_to_domains: [LONG_DOMAIN, 'example.org'] }),
  app('newsletter-and-campaigns', { max_priority: 3, default_priority: 3, sender_rules: ['*@news.example.com'] }),
  app(LONG_WORD.slice(0, 60), { sender_rules: [] }),
]

const domain = (name: string, over: Partial<Domain> = {}): Domain => ({
  domain: name, status: 'ready', detail: '', dns_mode: 'auto', checked_at: ago(12), ready_since: ago(20_000), ses_identity: true,
  mail_from: `send.${name}`, mail_from_label: 'send', identity_existing: false, mail_from_status: 'success', mail_from_conflict: '',
  purpose: '', check_only: false, identity_parent: false, dkim_external: false, ...over,
})

export const domains: Domain[] = [
  domain(LONG_DOMAIN, {
    status: 'broken', dns_mode: 'manual', detail: `dns_differs:abcdefghijklmnopqrstuvwxyz234567._domainkey.${LONG_DOMAIN}`, ready_since: null,
    mail_from_status: 'failed', mail_from_label: 'bounce', mail_from_conflict: `MX 10 ${LONG_WORD}.example.net, TXT v=spf1 include:${LONG_DOMAIN} ~all`,
    purpose: 'marketing', identity_existing: true, check_only: true, dkim_external: true, identity_parent: true,
  }),
  domain('example.com', { purpose: 'mixed' }),
  domain('news.example.com', { status: 'pending', dns_mode: 'manual', detail: 'mail_from_rejects', ready_since: null, mail_from_status: 'pending' }),
  domain(`${LONG_WORD.slice(0, 60)}.example.org`, { status: 'external', dns_mode: '' }),
]

export const domainDns = (d: Domain): DomainDns => ({
  domain: d,
  automation: true,
  checked_now: ago(0),
  records: [
    ...['abcdefghijklmnopqrstuvwxyz234567', 'bcdefghijklmnopqrstuvwxyz2345678', 'cdefghijklmnopqrstuvwxyz23456789'].map((k, i) => ({
      type: 'CNAME' as const, name: `${k}._domainkey.${d.domain}`, value: `${k}.dkim.amazonses.com`,
      status: (['ok', 'missing', 'differs'] as const)[i], purpose: 'dkim' as const, required: true,
      current: i === 2 ? [`${LONG_WORD}.dkim.example.net`] : undefined,
    })),
    { type: 'MX', name: `send.${d.domain}`, value: 'feedback-smtp.eu-central-1.amazonses.com', priority: 10, status: 'in_use',
      purpose: 'mail_from', required: true, current: [`10 mx.${LONG_DOMAIN}`] },
    { type: 'TXT', name: `send.${d.domain}`, value: 'v=spf1 include:amazonses.com ~all', status: 'ok', purpose: 'mail_from', required: true },
    { type: 'TXT', name: `_dmarc.${d.domain}`, value: `v=DMARC1; p=quarantine; rua=mailto:${LONG_ADDRESS}`, status: 'missing',
      purpose: 'dmarc', required: false },
  ],
})

export const domainRates = (name: string): DomainRates => ({
  domain: name, window_hours: 24, sent: 1_234_567, bounced: 98_765, complained: 1_234, bounce_rate: 0.08, complaint_rate: 0.00099, thresholds,
})

export const tokens: Token[] = [
  { id: `oobt_${LONG_WORD.slice(0, 40)}`, app: LONG_SLUG, mode: 'live', scopes: ['send', 'read', 'relay', 'domains:write', 'suppressions:write'],
    label: 'Statement service, production cluster in the central region', created_at: ago(90_000), last_used_at: ago(3), expires_at: null, revoked_at: null },
  { id: 'oobt_2', app: 'billing', mode: 'test', scopes: ['send'], label: LONG_WORD, created_at: ago(900), last_used_at: null, expires_at: null, revoked_at: null },
  { id: 'oobt_3', app: 'billing', mode: 'test', scopes: ['send'], label: '', created_at: ago(90_000), last_used_at: ago(80_000), expires_at: null, revoked_at: ago(70_000) },
]

const subject = 'Your monthly statement for December is r'
export const messages: Message[] = MESSAGE_STATUSES.map((status, i) => ({
  id: LONG_ID.slice(0, -2) + String(i).padStart(2, '0'), app: i % 2 ? 'billing' : LONG_SLUG, caller_app: i % 3 ? (i % 2 ? 'billing' : LONG_SLUG) : LONG_WORD.slice(0, 60),
  token_id: tokens[0].id, mode: i % 2 ? 'test' : 'live', kind: i % 4 === 1 ? 'relay' : 'app', priority: (i % 3) + 1, status,
  from: i % 2 ? 'no-reply@example.com' : LONG_ADDRESS, recipient_domain: i % 2 ? 'example.net' : `${LONG_WORD.slice(0, 60)}.example.net`,
  recipient_count: i % 2 ? 1 : 48, tags: { template: 'statement', 'correlation-id': LONG_WORD, tenant: LONG_SLUG }, attempts: i,
  ses_message_id: `0107019a${LONG_WORD}-000000`, created_at: ago(i * 47), sent_at: ago(i * 47 - 1), updated_at: ago(i * 40),
  content_purged: i % 5 === 4, addresses_reduced: i % 5 === 3, bypass_suppression: true,
  subject_preview: i % 5 === 3 || i === 4 ? '' : i % 2 ? LONG_WORD.slice(0, 40) : subject,
  events: [
    { id: 1, type: 'queued', detail: '', occurred_at: ago(50) },
    { id: 2, type: 'sent', detail: LONG_WORD + LONG_WORD, occurred_at: ago(49) },
    { id: 3, type: 'failed', detail: '', detail_hidden: true, occurred_at: ago(48) },
    { id: 4, type: 'delivery_delay', detail: `smtp; 451 4.7.1 <${LONG_ADDRESS}> try again later`, occurred_at: ago(47) },
  ],
}))

export const messageContent: MessageContent = {
  subject: `Your monthly statement for December is ready: ${LONG_WORD}`, from_name: LONG_NAME, reply_to: LONG_ADDRESS,
  recipients: [LONG_ADDRESS, 'pat.lee@example.net', `${LONG_WORD}@example.net`], html: `<p>${LONG_WORD}</p><table width="900"><tr><td>Wide</td></tr></table>`,
  text: `Hello,\n\nyour statement is ready.\nhttps://${LONG_DOMAIN}/statements/${LONG_WORD}\n`,
  headers: { 'List-Unsubscribe': `<https://${LONG_DOMAIN}/unsubscribe/${LONG_WORD}>` }, last_error: LONG_ERROR,
  attachments: [{ filename: `${LONG_WORD}.pdf`, content_type: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', size: 9_999_999 }],
  content_purged: false, addresses_reduced: false, event_details: [{ id: 9, type: 'failed', detail: LONG_ERROR, occurred_at: ago(48) }],
}

const limit = (over: Partial<SendingLimit>): SendingLimit => ({
  ses: null, ses_unlimited: false, manual: null, setting: null, applied: null, source: 'ses', capped: false, queue: null, relay: 0, read_at: ago(8),
  failed_at: null, ...over,
})

/** Sending and limits, the only fixture of GET /sending: paused by hand, the relay is on, and both limits are set by hand. */
export const sending = (over: Partial<Sending> = {}): Sending => ({
  state: 'manual', resume_at: ago(-40), warm_start: null, changed_at: ago(95), manual_by: 'alex.morgan@example.com',
  manual_reason: `Bounces rose after an import of old addresses; see the incident notes (${LONG_WORD})`,
  ses_sender: true, relay_enabled: true, relay_daily: 500_000, rate_now: 0,
  limits: {
    revision: 7,
    rate: limit({ ses: 1_400, manual: 1_250.25, setting: 9_999.99, applied: 1_250.25, source: 'manual', queue: 1_150.25, relay: 100 }),
    daily: limit({ ses: 25_000_000, manual: 100_000_000, applied: 25_000_000, source: 'manual', capped: true, queue: 24_500_000, relay: 500_000, failed_at: ago(3) }),
  },
  usage: { app_sent_24h: 24_500_000, relay_sent_24h: 123_456, app_window_frees_at: ago(-75), relay_window_frees_at: null },
  ...over,
})
/** The relay is off; the limits follow SES while the rate warms up. */
export const warmingUp = () =>
  sending({
    state: 'warmup', warm_start: ago(30), resume_at: null, relay_enabled: false, rate_now: 490.5,
    limits: {
      revision: 8,
      rate: limit({ ses: 1_400, applied: 1_400, queue: 1_400 }),
      daily: limit({ ses_unlimited: true }),
    },
    usage: { app_sent_24h: 23_250_000, relay_sent_24h: 0, app_window_frees_at: null, relay_window_frees_at: null },
  })
/** A new server that never could read SES. */
export const neverRead = () =>
  sending({
    state: 'normal', resume_at: null, manual_reason: '', relay_enabled: false, rate_now: 1,
    limits: {
      revision: 0,
      rate: limit({ applied: 1, queue: 1, source: 'not_read', read_at: null, failed_at: ago(2) }),
      daily: limit({ setting: 200, applied: 200, queue: 200, source: 'setting', read_at: null, failed_at: ago(2) }),
    },
    usage: { app_sent_24h: 0, relay_sent_24h: 0, app_window_frees_at: null, relay_window_frees_at: null },
  })

/** Volume for the time range the page asked for. */
export const volume = (from: string, to: string, bucket: Volume['bucket']): Volume => {
  const step = bucket === 'hour' ? 3_600_000 : 86_400_000
  const rows: VolumeRow[] = []
  let i = 0
  for (let t = Math.ceil(Date.parse(from) / step) * step; t < Date.parse(to); t += step, i++)
    rows.push({
      bucket: new Date(t).toISOString(), app: i % 3 ? LONG_SLUG : 'billing', priority: 2, status: MESSAGE_STATUSES[i % 10], kind: 'app',
      messages: 100_000 + ((i * 7919) % 90_000), recipients: 1_234_567,
    })
  return { from, to, bucket, rows }
}

export const reputation: Reputation = {
  window_hours: 24,
  thresholds,
  apps: [
    { app: LONG_SLUG, sent: 1_234_567, bounced: 98_765, complained: 1_234, bounce_rate: 0.08, complaint_rate: 0.00099, paused: true,
      reason: 'bounce_rate_repeat', paused_at: ago(200), auto_resumed_at: ago(9_000), snapshot },
    { app: 'billing', sent: 8_400, bounced: 12, complained: 0, bounce_rate: 0.0014, complaint_rate: 0, paused: false, reason: '', paused_at: null, auto_resumed_at: null },
    { app: 'newsletter-and-campaigns', sent: 40, bounced: 1, complained: 0, bounce_rate: 0.025, complaint_rate: 0, paused: true, reason: 'complaint_rate', paused_at: ago(9_000), auto_resumed_at: null },
    { app: LONG_WORD.slice(0, 60), sent: 900, bounced: 60, complained: 1, bounce_rate: 0.0667, complaint_rate: 0.0011, paused: false, reason: '', paused_at: null, auto_resumed_at: null },
  ],
}

export const feedbackSummary: FeedbackSummary = {
  days: 30,
  domains: [
    { sender_domain: LONG_DOMAIN, suppressions: { bounce: 98_765, complaint: 1_234, transient: 456_789, manual: 12 }, bounces: 98_765, complaints: 1_234 },
    { sender_domain: 'example.com', suppressions: null, bounces: 1, complaints: 0 },
  ],
}

export const feedbackEvents: FeedbackEvent[] = Array.from({ length: 50 }, (_, i) => ({
  id: i, message_id: messages[0].id, app: i % 2 ? 'billing' : LONG_SLUG, sender_domain: i % 2 ? 'example.com' : LONG_DOMAIN,
  type: i % 3 ? 'bounced' : 'complained', detail: i % 2 ? '' : `Permanent/General ${LONG_WORD}`, occurred_at: ago(i * 31),
}))

export const suppressions: Suppression[] = ['bounce', 'complaint', 'transient', 'manual'].map((reason, i) => ({
  sender_domain: i % 2 ? 'example.com' : LONG_DOMAIN, masked: i % 2 ? 'p***@example.net' : `m***@${LONG_WORD.slice(0, 60)}.example.net`,
  reason, created_at: ago(9_000), last_at: ago(100), expires_at: i % 2 ? null : ago(-90_000),
}))

export const settings: Setting[] = [
  { key: 'retention.mode', value: 'dry-run', source: 'db', env_value: 'off', unit: '', options: ['off', 'dry-run', 'on'], updated_at: ago(5_000), updated_by: 'u-admin' },
  ...[['content_days', 30], ['hash_days', 395], ['rows_days', 1095], ['suppression_days', 730]].map(([k, v]) => ({
    key: `retention.${k}`, value: String(v), source: 'db' as const, env_value: '365', unit: 'days' as const, min: 1, max: 3650, updated_at: ago(5_000),
  })),
]

export const audit: AuditEntry[] = [
  { id: 3, user_id: 'u-long', actor: LONG_ADDRESS, action: 'domain.mail_from.update', target: LONG_DOMAIN, before: { mail_from: `send.${LONG_DOMAIN}` }, after: { mail_from: LONG_WORD, note: LONG_ERROR }, at: ago(4) },
  { id: 2, user_id: 'u-admin', actor: 'alex.morgan@example.com', action: 'sending.pause', target: '', before: null, after: null, at: ago(95) },
  { id: 1, user_id: null, actor: 'cli', action: 'app.create', target: LONG_WORD, before: null, after: { slug: 'billing' }, at: ago(9_000) },
]
