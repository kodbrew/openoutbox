import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { Tooltip } from 'radix-ui'
import { Toaster, toast } from 'sonner'
import { router } from './router'
import { ApiError, setForbiddenHandler, setUnauthorizedHandler } from './lib/api'
import { sessionKey, ssoReturnUrl } from './lib/session'
import type { Session } from './lib/types'
import { appPath } from './lib/utils'
import { applyTheme } from './components/shell'
import './index.css'

applyTheme()
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => applyTheme())

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (n, e) => !(e instanceof ApiError && e.status < 500 && e.status !== 0) && n < 2,
      refetchOnWindowFocus: false,
    },
  },
})

// A session that ended (expired, signed out elsewhere, account changed): back to the sign-in page, then here again.
setUnauthorizedHandler(() => {
  const here = appPath(window.location.pathname) + window.location.search
  // Already on a signed-out page: a late 401 (the session check of the page just left) must not clear the queries
  // that page has in flight, or they never settle (the sign-in form and the first-run check would not appear).
  if (['/login', '/setup', '/first-run'].some((p) => here.startsWith(p))) return
  // A single sign-on session ends 12 hours after sign-in: go back through the identity provider, which usually signs
  // the user in again without a prompt.
  const idp = ssoReturnUrl(queryClient.getQueryData<Session>(sessionKey), here)
  queryClient.clear()
  if (idp) {
    window.location.assign(idp)
    return
  }
  void router.navigate({ to: '/login', search: { return: here } })
})
// A role refusal: the role may have changed since the page loaded. Reload it, so admin-only actions disappear.
let lastForbidden = 0
setForbiddenHandler(() => {
  void queryClient.invalidateQueries({ queryKey: sessionKey })
  if (Date.now() - lastForbidden > 3000) toast.error('This needs the admin role.')
  lastForbidden = Date.now()
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <Tooltip.Provider>
        <RouterProvider router={router} />
        <Toaster position="bottom-right" toastOptions={{ className: 'font-sans text-[13px]' }} />
      </Tooltip.Provider>
    </QueryClientProvider>
  </StrictMode>,
)
