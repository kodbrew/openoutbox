import { useEffect, useState, type ReactNode } from 'react'
import { Link, Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Dialog as D } from 'radix-ui'
import {
  Activity,
  AppWindow,
  Check,
  ChevronsUpDown,
  Globe,
  Inbox,
  KeyRound,
  LogOut,
  Menu as MenuIcon,
  Monitor,
  Moon,
  OctagonPause,
  Settings,
  ShieldAlert,
  Sun,
  X,
} from 'lucide-react'
import { polled, post } from '@/lib/api'
import { SessionContext, useSession } from '@/lib/session'
import type { Session, Sending } from '@/lib/types'
import { relative } from '@/lib/format'
import { returnFocus } from '@/lib/focus'
import { appPath, cn } from '@/lib/utils'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from './ui/menu'
import { Logo } from './logo'
import { RoleBadge } from './status'

type Theme = 'system' | 'light' | 'dark'
const THEME_KEY = 'oo.theme'

export function readTheme(): Theme {
  try {
    const v = localStorage.getItem(THEME_KEY)
    return v === 'light' || v === 'dark' ? v : 'system'
  } catch {
    return 'system'
  }
}

export function applyTheme(pref: Theme = readTheme()) {
  const dark = pref === 'dark' || (pref === 'system' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
}

function useTheme() {
  const [pref, setPref] = useState<Theme>(readTheme)
  const set = (p: Theme) => {
    setPref(p)
    try {
      localStorage.setItem(THEME_KEY, p)
    } catch {
      /* storage unavailable: the choice lasts for this page */
    }
    applyTheme(p)
  }
  return [pref, set] as const
}

function UserMenu({ me }: { me: Session }) {
  const [theme, setTheme] = useTheme()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const signOut = async () => {
    try {
      await post('/session/logout')
    } finally {
      qc.clear()
      navigate({ to: '/login' })
    }
  }
  const initials = (me.user.name || me.user.email).slice(0, 1).toUpperCase()
  return (
    <Menu>
      <MenuTrigger className="flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left hover:bg-wash touch:min-h-10">
        <span className="grid size-7 shrink-0 place-items-center rounded-full bg-ink text-xs font-semibold text-paper" aria-hidden>
          {initials}
        </span>
        <span className="min-w-0 flex-1">
          <span className="block text-[13px] font-medium lg:truncate touch:whitespace-normal">{me.user.name || me.user.email}</span>
          <span className="flex items-center gap-1.5 text-xs text-muted">
            {me.user.name && <span className="min-w-0 lg:truncate touch:whitespace-normal">{me.user.email}</span>}
          </span>
        </span>
        <RoleBadge role={me.user.role} />
        <ChevronsUpDown className="size-4 shrink-0 text-muted" aria-hidden />
      </MenuTrigger>
      <MenuContent align="start" className="w-60">
        <MenuLabel>Theme</MenuLabel>
        {(
          [
            ['system', Monitor, 'System'],
            ['light', Sun, 'Light'],
            ['dark', Moon, 'Dark'],
          ] as const
        ).map(([v, Icon, label]) => (
          <MenuItem key={v} onSelect={() => setTheme(v)}>
            <Icon /> <span className="flex-1">{label}</span>
            {theme === v && <Check className="!text-ink" />}
          </MenuItem>
        ))}
        <MenuSeparator />
        <MenuItem onSelect={signOut}>
          <LogOut /> Sign out
        </MenuItem>
      </MenuContent>
    </Menu>
  )
}

function NavLink({ to, icon, children }: { to: string; icon: ReactNode; children: ReactNode }) {
  const path = appPath(useRouterState({ select: (s) => s.location.pathname }))
  const active = path === to || path.startsWith(to + '/')
  return (
    <Link
      to={to}
      aria-current={active ? 'page' : undefined}
      className={cn(
        'flex items-center gap-2.5 rounded-md px-2.5 py-1.5 text-[13.5px] text-ink-2 hover:bg-wash hover:text-ink touch:min-h-10 [&_svg]:size-4 [&_svg]:text-muted',
        active && 'bg-sheet font-medium text-ink shadow-[0_0_0_1px_var(--rule)] [&_svg]:text-accent',
      )}
    >
      {icon}
      {children}
    </Link>
  )
}

function Group({ children }: { children: ReactNode }) {
  return <p className="mt-3 mb-1 px-2.5 text-xs text-muted">{children}</p>
}

function Sidebar({ me }: { me: Session }) {
  return (
    <div className="flex h-full flex-col gap-4 overflow-y-auto p-3">
      <Link to="/sending" className="tap flex items-center gap-2 px-1.5 pt-1">
        <Logo suffix="admin" />
      </Link>
      <nav className="flex flex-col gap-0.5" aria-label="Main">
        <Group>Sending</Group>
        <NavLink to="/sending" icon={<Activity />}>
          Sending and limits
        </NavLink>
        <NavLink to="/messages" icon={<Inbox />}>
          Messages
        </NavLink>
        <NavLink to="/reputation" icon={<ShieldAlert />}>
          Reputation
        </NavLink>
        <Group>Configuration</Group>
        <NavLink to="/apps" icon={<AppWindow />}>
          Applications
        </NavLink>
        <NavLink to="/domains" icon={<Globe />}>
          Domains
        </NavLink>
        <NavLink to="/tokens" icon={<KeyRound />}>
          API keys
        </NavLink>
        <NavLink to="/settings" icon={<Settings />}>
          Settings
        </NavLink>
      </nav>
      <div className="mt-auto space-y-2">
        {me.user.role === 'viewer' && (
          <p className="rounded-md border border-rule bg-sheet px-2.5 py-2 text-xs text-muted">
            You have read-only access. Changes need the admin role.
          </p>
        )}
        <UserMenu me={me} />
      </div>
    </div>
  )
}

/** A band across the top while all sending is paused by hand: the one state an operator must never miss. */
function PausedBanner() {
  const q = useQuery({ queryKey: ['sending'], queryFn: polled<Sending>('/sending'), refetchInterval: 30_000 })
  if (q.data?.state !== 'manual') return null
  return (
    <div role="status" className="flex items-center gap-2 border-b border-rose/30 bg-rose-wash px-4 py-2 text-[13px] text-rose touch:py-2.5 lg:px-8">
      <OctagonPause className="size-4 shrink-0" aria-hidden />
      <span className="min-w-0 flex-1 truncate touch:whitespace-normal">
        <strong className="font-semibold">All sending is paused</strong>
        {q.data.manual_reason && <> · {q.data.manual_reason}</>} · {relative(q.data.changed_at)}
      </span>
      <Link to="/sending" className="tap shrink-0 px-1 font-medium underline underline-offset-2">
        Open
      </Link>
    </div>
  )
}

export function AppShell({ me }: { me: Session }) {
  const [mobileOpen, setMobileOpen] = useState(false)
  const path = useRouterState({ select: (s) => s.location.pathname })
  useEffect(() => setMobileOpen(false), [path])
  return (
    <div className="min-h-dvh">
      <aside className="fixed inset-y-0 left-0 z-20 hidden w-[240px] border-r border-rule bg-sidebar lg:block">
        <Sidebar me={me} />
      </aside>
      <D.Root open={mobileOpen} onOpenChange={setMobileOpen}>
        <D.Portal>
          <D.Overlay className="fixed inset-0 z-40 bg-ink/30 lg:hidden" />
          <D.Content className="fixed inset-y-0 left-0 z-50 w-[280px] border-r border-rule bg-sidebar lg:hidden" aria-describedby={undefined} onCloseAutoFocus={returnFocus}>
            <D.Title className="sr-only">Navigation</D.Title>
            <D.Close className="absolute top-1.5 right-1.5 z-10 grid size-10 place-items-center rounded text-muted hover:bg-wash" aria-label="Close navigation">
              <X className="size-4" />
            </D.Close>
            <Sidebar me={me} />
          </D.Content>
        </D.Portal>
      </D.Root>
      <div className="lg:pl-[240px]">
        <header className="sticky top-0 z-10 flex h-12 items-center gap-3 border-b border-rule bg-paper/90 px-4 backdrop-blur lg:hidden">
          <button className="-ml-2.5 grid size-10 place-items-center rounded-md text-ink-2 hover:bg-wash" onClick={() => setMobileOpen(true)} aria-label="Open navigation">
            <MenuIcon className="size-5" />
          </button>
          <Logo compact suffix="admin" />
        </header>
        <PausedBanner />
        <main className="mx-auto w-full max-w-[1240px] px-4 py-6 lg:px-8 lg:py-7">
          <SessionContext.Provider value={me}>
            <Outlet />
          </SessionContext.Provider>
        </main>
      </div>
    </div>
  )
}

export function PageHeader({
  title,
  description,
  actions,
  back,
}: {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  back?: ReactNode
}) {
  return (
    <div className="mb-5">
      {back && <div className="mb-2">{back}</div>}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-[21px] leading-tight font-semibold tracking-[-0.01em] break-words">{title}</h1>
          {description && <p className="mt-1 max-w-3xl text-[13.5px] text-muted">{description}</p>}
        </div>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
    </div>
  )
}

export function BackLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link to={to} className="tap touch:inline-block text-[13px] text-muted hover:text-ink">
      ← {children}
    </Link>
  )
}

export function AuthGate() {
  const s = useSession()
  const navigate = useNavigate()
  const href = appPath(useRouterState({ select: (st) => st.location.href }))
  useEffect(() => {
    // Only without a session: one that cannot be read again for a moment does not close the page (a 401 does, in main.tsx).
    if (s.isLoadingError) navigate({ to: '/login', search: { return: href } })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [s.isLoadingError])
  if (!s.data) {
    return (
      <div className="grid grid-cols-1 min-h-dvh place-items-center">
        <Logo />
      </div>
    )
  }
  return <AppShell me={s.data} />
}
