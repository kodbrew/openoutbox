import type { Page } from '@playwright/test'
import * as f from './fixtures'
import { Refusal, type MockOptions } from './mock'
import type { TableSpec } from './tables'

/** One thing to open or change on a page. It leaves it open, so the layout is checked with it. */
type Step = (page: Page) => Promise<unknown>

export interface View {
  path: string
  /** The page's heading: the test waits for it, so a crash or a wrong page fails. */
  heading: string
  /** The heading while there is no data, when it is the name of something ('' for a placeholder). */
  headingWithoutData?: string | RegExp
  /** The tables of the page, in order. */
  tables?: TableSpec[]
  /** Texts from the answers. With data, each must be there, or the page shows less than the test believes. */
  shows?: string[]
  /** The page has an error note of its own, whatever the answers are. */
  alert?: boolean
  signedIn?: boolean
  role?: MockOptions['role']
  over?: MockOptions['over']
  steps?: Record<string, Step>
}

const button = (page: Page, name: string | RegExp, nth = 0) => page.getByRole('button', { name }).nth(nth).click()
const inDialog = (page: Page, name: string | RegExp) => page.getByRole('dialog').getByRole('button', { name }).click()
const list = (page: Page, name: string, nth = 0) => page.getByRole('combobox', { name }).nth(nth).click()
const option = (page: Page, name: string | RegExp) => page.getByRole('option', { name }).first().click()
/** Wait for the refusal every change gets from the mock. */
const refused = (page: Page) => page.getByText(f.LONG_WORD).last().waitFor()

const domainsOfApp: TableSpec = { columns: ['Domain', 'Status', 'DNS', ''], state: 'Status' }
const appsTable: TableSpec = { columns: ['Application', 'Reputation (24 h)', 'Senders', 'Limits (hour / day)', 'Priority'], state: 'Reputation (24 h)' }
const volumeTable: TableSpec = { columns: ['Application', 'Messages', 'Recipients', 'Bounced, complained or failed'] }
const sendingData = { tables: [volumeTable], shows: ['25,000,000', 'of this is kept for the SMTP relay'] }

/**
 * Every route of the panel (src/router.tsx) and what to look at on it. routes.spec.ts fails when a route is missing here.
 * Each view is checked with long, empty, refused and unanswered data; its steps with long data.
 */
export const pages: Record<string, Record<string, View>> = {
  '/login': {
    'sign in': {
      path: '/login?error=sso_link_refused',
      alert: true,
      shows: ['Continue with the Example Corporation identity provider'],
      heading: 'Sign in',
      signedIn: false,
      steps: {
        'refused sign-in': async (p) => {
          await p.getByLabel('Email').fill(f.LONG_ADDRESS)
          await p.getByLabel('Password').fill('long enough password')
          await button(p, 'Sign in')
          await refused(p)
        },
      },
      over: { 'GET /first-run': () => ({ state: 'done' }) },
    },
  },
  '/setup': {
    'password link': {
      path: '/setup#token',
      heading: 'Choose a new password',
      headingWithoutData: /password|This link does not work/,
      shows: [f.LONG_ADDRESS],
      signedIn: false,
      steps: {
        'refused password': async (p) => {
          await p.getByLabel('Password', { exact: true }).fill('long enough password')
          await p.getByLabel('Repeat the password').fill('long enough password')
          await button(p, 'Save and sign in')
          await refused(p)
        },
      },
    },
  },
  '/first-run': {
    form: {
      path: '/first-run',
      heading: 'Create the first admin',
      shows: ['This screen is open until'],
      signedIn: false,
      over: { 'GET /first-run': () => f.firstRun },
      steps: {
        'field errors': (p) => button(p, /Create admin/),
      },
    },
    'timed out': { path: '/first-run', heading: 'Setup timed out', signedIn: false, over: { 'GET /first-run': () => ({ state: 'timed_out' }) } },
    'by address': {
      path: '/first-run',
      heading: 'Open the panel by its address',
      signedIn: false,
      over: { 'GET /first-run': () => new Refusal(403, 'first_run_host_not_allowed', 'not by name') },
    },
  },
  '/': { redirect: { path: '/', heading: 'Sending and limits', ...sendingData } },
  '/$': { redirect: { path: '/no/such/page', heading: 'Sending and limits', ...sendingData } },
  '/apps': {
    list: {
      path: '/apps',
      heading: 'Applications',
      tables: [appsTable],
      shows: ['8,400 sent'],
      steps: {
        'new application, refused': async (p) => {
          await button(p, 'New application')
          await p.getByLabel('Slug').fill('reports')
          await inDialog(p, 'Create')
          await refused(p)
        },
        'priority list': async (p) => {
          await button(p, 'New application')
          await list(p, 'Highest priority')
        },
      },
    },
    'list for a viewer': { path: '/apps', heading: 'Applications', role: 'viewer', tables: [appsTable], shows: ['8,400 sent'] },
  },
  '/apps/$slug': {
    detail: {
      path: `/apps/${f.LONG_SLUG}`,
      heading: f.LONG_NAME,
      headingWithoutData: '',
      tables: [domainsOfApp],
      shows: ['1,234,567', 'API keys (2)', 'Default From'],
      steps: {
        edit: (p) => button(p, 'Edit'),
        'test email, refused': async (p) => {
          await button(p, 'Send test email')
          await p.getByLabel('To', { exact: true }).fill('pat@example.com')
          await inDialog(p, 'Send test')
          await refused(p)
        },
        'rule priorities': async (p) => {
          await button(p, /^Priorities of/)
          await inDialog(p, 'Save')
          await refused(p)
        },
        'remove a rule': async (p) => {
          await button(p, /^Remove rule/)
          await inDialog(p, 'Remove rule')
          await refused(p)
        },
        'invalid rule': async (p) => {
          await p.getByLabel('New sender rule').fill(f.LONG_WORD)
          await button(p, 'Add')
        },
        'release an address': (p) => button(p, /^Release address/),
        'sending defaults': (p) => button(p, 'Edit', 1),
        'reply-to modes': async (p) => {
          await button(p, 'Choose a stricter mode')
          await list(p, 'Mode')
        },
        'reply-to domains': async (p) => {
          await button(p, 'Choose a stricter mode')
          await list(p, 'Mode')
          await option(p, /domains I list|listed|allowed/i)
          await p.getByLabel('Allowed domains').fill(f.LONG_DOMAIN)
        },
        'reset reputation': (p) => button(p, 'Reset reputation'),
      },
    },
    'reply-to by domain': { path: '/apps/billing', heading: 'Billing', headingWithoutData: '', tables: [domainsOfApp], shows: ['8,400', 'example.org'] },
    'detail for a viewer': {
      path: `/apps/${f.LONG_SLUG}`,
      heading: f.LONG_NAME,
      headingWithoutData: '',
      role: 'viewer',
      tables: [domainsOfApp],
      shows: ['1,234,567', 'Default From'],
    },
  },
  '/domains': {
    list: {
      path: '/domains',
      heading: 'Domains',
      tables: [{ columns: ['Domain', 'Status', 'DNS', 'Detail', 'Used by', 'Checked'], state: 'Status' }],
      shows: [f.LONG_SLUG],
      steps: {
        'add a domain, refused': async (p) => {
          await button(p, 'Add domain')
          await p.getByLabel('Domain', { exact: true }).fill(f.LONG_DOMAIN)
          await inDialog(p, 'Add domain')
          await refused(p)
        },
      },
    },
  },
  '/domains/$domain': {
    detail: {
      path: `/domains/${f.LONG_DOMAIN}?new=1`,
      heading: f.LONG_DOMAIN,
      shows: ['feedback-smtp.eu-central-1.amazonses.com', '1,234,567', f.LONG_NAME],
      steps: {
        'check, refused': async (p) => {
          await button(p, 'Check now')
          await refused(p)
        },
        'status list': async (p) => {
          await button(p, 'Set status')
          await list(p, 'Status')
        },
        'test email': (p) => button(p, 'Send test email'),
        purpose: (p) => button(p, 'Change'),
        'mail from': (p) => button(p, 'Change', 1),
        'mail from, wrong label': async (p) => {
          await button(p, 'Change', 1)
          await p.getByLabel('Label').fill('not a label')
        },
        'mail from off': async (p) => {
          await button(p, 'Change', 1)
          await p.getByRole('radio', { name: /^Off/ }).click()
        },
        'retry mail from': async (p) => {
          await button(p, 'Retry MAIL FROM setup')
          await inDialog(p, 'Retry MAIL FROM setup')
          await refused(p)
        },
      },
    },
    'ready domain': { path: '/domains/example.com', heading: 'example.com', shows: ['feedback-smtp.eu-central-1.amazonses.com', '1,234,567'] },
    'detail for a viewer': { path: `/domains/${f.LONG_DOMAIN}`, heading: f.LONG_DOMAIN, role: 'viewer', shows: ['1,234,567'] },
  },
  '/tokens': {
    list: {
      path: '/tokens',
      heading: 'API keys',
      tables: [{ columns: ['Key', 'Mode', 'Application', 'Scopes', 'Last used', ''], state: 'Mode' }],
      steps: {
        'application list': (p) => list(p, 'Application'),
        'with revoked keys': (p) => p.getByLabel(/revoked/).check(),
        'new key, refused': async (p) => {
          await button(p, 'New API key')
          await inDialog(p, 'Create key')
          await refused(p)
        },
        'new key, its secret': async (p) => {
          await p.route('**/admin/api/tokens', (r) =>
            r.request().method() === 'POST' ? r.fulfill({ json: { token: f.tokens[0], secret: `oobs_live_${f.LONG_WORD}${f.LONG_WORD}` } }) : r.fallback(),
          )
          await button(p, 'New API key')
          await inDialog(p, 'Create key')
          await p.getByRole('button', { name: 'I have copied it' }).waitFor()
        },
        'revoke a key': (p) => button(p, 'Revoke'),
      },
    },
  },
  '/messages': {
    list: {
      path: `/messages?app=${f.LONG_SLUG}&status=bounced`,
      heading: 'Messages',
      tables: [{ columns: ['Created', 'Status', 'Application', 'Subject', 'From', 'To', 'Priority'], state: 'Status' }],
      shows: ['No subject', 'Subject cleared'],
      steps: {
        'application list': (p) => list(p, 'Application'),
        'status list': (p) => list(p, 'Status'),
      },
    },
    'list for a viewer': {
      path: '/messages',
      heading: 'Messages',
      role: 'viewer',
      tables: [{ columns: ['Created', 'Status', 'Application', 'From', 'To', 'Priority'], state: 'Status' }],
    },
  },
  '/messages/$id': {
    detail: {
      path: `/messages/${f.messages[0].id}`,
      heading: 'Message',
      shows: [f.LONG_ADDRESS, 'delivery_delay'],
      over: { 'POST /messages/:id/content': () => ({ content: f.messageContent }) },
      steps: {
        'before the content': (p) => button(p, 'Show content'),
        ...Object.fromEntries(
          ['Text', 'HTML preview', 'HTML source'].map((name) => [
            `content, ${name}`,
            async (p: Page) => {
              await button(p, 'Show content')
              await inDialog(p, 'Open and log it')
              await p.getByRole('radio', { name }).click()
            },
          ]),
        ),
      },
    },
    'waiting for the daily limit': {
      path: `/messages/${f.messages[0].id}`,
      heading: 'Message',
      shows: ['Waiting for the daily limit', 'the queue may send to 20 in 24 hours'],
      over: { 'GET /messages/:id': () => ({ message: { ...f.messages[0], status: 'queued', daily_share: 20 } }) },
    },
    'detail for a viewer': { path: `/messages/${f.messages[0].id}`, heading: 'Message', role: 'viewer', shows: [f.LONG_ADDRESS, 'delivery_delay'] },
  },
  '/reputation': {
    rates: {
      path: '/reputation',
      heading: 'Reputation and feedback',
      tables: [
        { columns: ['Application', 'State', 'Sent', 'Bounce rate', 'Complaint rate'], state: 'State' },
        { columns: ['Sender domain', 'Bounces', 'Complaints', 'Suppressed addresses'] },
      ],
      steps: { 'period list': (p) => list(p, 'Period') },
    },
    events: {
      path: '/reputation?tab=events',
      heading: 'Reputation and feedback',
      tables: [{ columns: ['When', 'Type', 'Application', 'Sender domain', 'Detail', ''], state: 'Type' }],
      steps: { 'type list': (p) => list(p, 'Type') },
    },
    suppressions: {
      path: '/reputation?tab=suppressions',
      heading: 'Reputation and feedback',
      tables: [{ columns: ['Address', 'Reason', 'Sender domain', 'Since', 'Last event', 'Ends', ''], state: 'Reason' }],
      shows: ['1–4 of 123,456'],
      steps: {
        'remove a suppression, refused': async (p) => {
          await button(p, /^Remove suppression/)
          await p.getByRole('dialog').getByLabel('Address').fill(f.LONG_ADDRESS)
          await inDialog(p, 'Remove suppression')
          await refused(p)
        },
      },
    },
  },
  '/sending': {
    paused: {
      path: '/sending',
      heading: 'Sending and limits',
      ...sendingData,
      steps: {
        navigation: (p) => button(p, 'Open navigation'),
        'user menu': async (p) => {
          await button(p, 'Open navigation')
          await p.getByRole('dialog').getByRole('button', { name: /Maximiliana/ }).click()
        },
        'resume, refused': async (p) => {
          await button(p, 'Resume sending')
          await p.getByLabel('Reason').fill('The list is clean again')
          await inDialog(p, 'Resume sending')
          await refused(p)
        },
        'limit per second': (p) => button(p, 'Change the limit per second'),
        'limit per second, refused': async (p) => {
          await button(p, 'Change the limit per second')
          await p.getByLabel('Recipients per second').fill('5000')
          await p.getByText('Above the SES limit', { exact: true }).waitFor()
          await inDialog(p, 'Save')
          await refused(p)
        },
        'limit per second, not clear': async (p) => {
          await button(p, 'Change the limit per second')
          await p.getByLabel('Recipients per second').fill('1,500')
          await inDialog(p, 'Save')
          await p.getByText('This can be read in two ways').waitFor()
        },
        'limit per second, changed meanwhile': async (p) => {
          await p.route('**/admin/api/sending/limits/rate', (r) => r.fulfill({ status: 409, json: { error: { code: 'concurrent_change', message: 'changed' } } }))
          await button(p, 'Change the limit per second')
          await inDialog(p, 'Save')
          await p.getByText('Someone changed the limits meanwhile').waitFor()
        },
        'limit per second, automatic': async (p) => {
          await button(p, 'Change the limit per second')
          await p.getByRole('radio', { name: /^Automatic/ }).click()
        },
        'daily limit, small and refused': async (p) => {
          await button(p, 'Change the limit per 24 hours')
          await p.getByLabel('Recipients per rolling 24 hours').fill('60')
          await p.getByText('Small for large messages').waitFor()
          await inDialog(p, 'Save')
          await refused(p)
        },
        'back to automatic, refused': async (p) => {
          await button(p, 'Back to automatic')
          await inDialog(p, 'Back to automatic')
          await refused(p)
        },
        'application list': (p) => list(p, 'Application'),
        'last 90 days': async (p) => {
          await list(p, 'Time range')
          await option(p, 'Last 90 days')
        },
      },
    },
    running: {
      path: '/sending',
      heading: 'Sending and limits',
      tables: [volumeTable],
      shows: ['The SES limit, as it is.', 'SES sets no daily limit for this account.', '490.5 / s'],
      over: { 'GET /sending': f.warmingUp },
      steps: {
        pause: (p) => button(p, 'Pause all sending'),
        'daily limit by hand': async (p) => {
          await button(p, 'Change the limit per 24 hours')
          await p.getByRole('radio', { name: 'Manual' }).click()
          await p.getByLabel('Recipients per rolling 24 hours').fill('60')
        },
      },
    },
    'for a viewer': {
      path: '/sending',
      heading: 'Sending and limits',
      ...sendingData,
      role: 'viewer',
      steps: { navigation: (p) => button(p, 'Open navigation') },
    },
  },
  '/settings': {
    retention: {
      path: '/settings',
      heading: 'Settings',
      shows: ['Retention job', 'Message bodies'],
      steps: {
        'wrong value': (p) => p.getByLabel('Message bodies, in days').fill('99999'),
        'refused value': async (p) => {
          await p.getByLabel('Message bodies, in days').fill('31')
          await p.getByRole('form', { name: 'Message bodies' }).getByRole('button', { name: 'Save' }).click()
          await refused(p)
        },
        'environment value': (p) => button(p, 'Use environment value'),
      },
    },
    users: {
      path: '/settings?tab=users',
      heading: 'Settings',
      tables: [{ columns: ['User', 'Role', 'Sign-in', 'Last sign-in', ''], state: 'Role' }],
      over: {
        'POST /users/:id/password-link': () => ({ path: `/admin/setup#${f.LONG_WORD}`, link: `https://${f.LONG_DOMAIN}/admin/setup#${f.LONG_WORD}`, expires_at: f.NOW }),
      },
      steps: {
        'invite, role list': async (p) => {
          await button(p, 'Invite user')
          await list(p, 'Role')
        },
        'invite, refused': async (p) => {
          await button(p, 'Invite user')
          await p.getByLabel('Email').fill(f.LONG_ADDRESS)
          await inDialog(p, 'Invite')
          await refused(p)
        },
        'password link': async (p) => {
          await button(p, 'Password link')
          await inDialog(p, 'Create link')
          await p.getByRole('button', { name: 'Done' }).waitFor()
        },
        'change a role': async (p) => {
          await list(p, 'Role of new')
          await option(p, 'admin')
        },
        disable: (p) => button(p, 'Disable'),
      },
    },
    audit: {
      path: '/settings?tab=audit',
      heading: 'Settings',
      tables: [{ columns: ['When', 'Who', 'Action', 'Target', ''], state: 'Action' }],
      steps: { changes: (p) => button(p, 'Changes'), 'user list': (p) => list(p, 'User') },
    },
    'users for a viewer': { path: '/settings?tab=users', heading: 'Settings', role: 'viewer', shows: ['Only admins can see users'] },
  },
}
