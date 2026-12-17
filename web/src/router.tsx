import { createRootRoute, createRoute, createRouter, Outlet, redirect } from '@tanstack/react-router'
import { AuthGate } from './components/shell'
import { LoginPage, SetupPage } from './routes/auth'
import { FirstRunPage } from './routes/first-run'
import { AppPage, AppsPage } from './routes/apps'
import { DomainPage, DomainsPage } from './routes/domains'
import { TokensPage } from './routes/tokens'
import { MessagePage, MessagesPage, type MessageSearch } from './routes/messages'
import { ReputationPage } from './routes/reputation'
import { SendingPage } from './routes/sending'
import { SettingsPage } from './routes/settings'

const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)

const root = createRootRoute({ component: Outlet })

const login = createRoute({
  getParentRoute: () => root,
  path: '/login',
  validateSearch: (s: Record<string, unknown>): { return?: string; error?: string } => ({
    return: str(s.return),
    error: str(s.error),
  }),
  component: LoginPage,
})
const setup = createRoute({ getParentRoute: () => root, path: '/setup', component: SetupPage })
// No user yet: the first admin is created here (the sign-in page sends a fresh server here).
const firstRun = createRoute({ getParentRoute: () => root, path: '/first-run', component: FirstRunPage })

const app = createRoute({ getParentRoute: () => root, id: 'app', component: AuthGate })
const home = createRoute({
  getParentRoute: () => app,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/sending' })
  },
})
const apps = createRoute({ getParentRoute: () => app, path: '/apps', component: AppsPage })
const appDetail = createRoute({ getParentRoute: () => app, path: '/apps/$slug', component: AppPage })
const domains = createRoute({ getParentRoute: () => app, path: '/domains', component: DomainsPage })
const domainDetail = createRoute({
  getParentRoute: () => app,
  path: '/domains/$domain',
  validateSearch: (s: Record<string, unknown>): { new?: boolean } => ({ new: s.new === true || s.new === '1' || undefined }),
  component: DomainPage,
})
const tokens = createRoute({
  getParentRoute: () => app,
  path: '/tokens',
  validateSearch: (s: Record<string, unknown>): { app?: string } => ({ app: str(s.app) }),
  component: TokensPage,
})
const messages = createRoute({
  getParentRoute: () => app,
  path: '/messages',
  validateSearch: (s: Record<string, unknown>): MessageSearch => ({
    app: str(s.app),
    status: str(s.status),
    kind: str(s.kind),
    priority: typeof s.priority === 'number' && [1, 2, 3].includes(s.priority) ? s.priority : undefined,
    from: str(s.from),
    to: str(s.to),
  }),
  component: MessagesPage,
})
const messageDetail = createRoute({ getParentRoute: () => app, path: '/messages/$id', component: MessagePage })
const reputation = createRoute({
  getParentRoute: () => app,
  path: '/reputation',
  validateSearch: (s: Record<string, unknown>): { tab?: 'rates' | 'events' | 'suppressions' } => ({
    tab: s.tab === 'events' || s.tab === 'suppressions' ? s.tab : undefined,
  }),
  component: ReputationPage,
})
const sending = createRoute({ getParentRoute: () => app, path: '/sending', component: SendingPage })
const settings = createRoute({
  getParentRoute: () => app,
  path: '/settings',
  validateSearch: (s: Record<string, unknown>): { tab?: 'retention' | 'users' | 'audit' } => ({
    tab: s.tab === 'users' || s.tab === 'audit' ? s.tab : undefined,
  }),
  component: SettingsPage,
})

const notFound = createRoute({
  getParentRoute: () => root,
  path: '$',
  beforeLoad: () => {
    throw redirect({ to: '/sending' })
  },
})

const tree = root.addChildren([
  login,
  setup,
  firstRun,
  app.addChildren([home, apps, appDetail, domains, domainDetail, tokens, messages, messageDetail, reputation, sending, settings]),
  notFound,
])

export const router = createRouter({ routeTree: tree, basepath: '/admin', defaultPreload: 'intent', scrollRestoration: true })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}
