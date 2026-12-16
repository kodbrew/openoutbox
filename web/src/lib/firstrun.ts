// First-run setup: while the server has no user, the panel shows "Create the first admin" instead of the sign-in. The
// server accepts it for 15 minutes after it started; after that a restart of the container opens it again.

import { ApiError } from './api'

/** What GET /first-run reports. */
export type FirstRunState = 'open' | 'timed_out' | 'done' | 'sso'

export interface FirstRunStatus {
  state: FirstRunState
  /** When the screen stops accepting the first admin (state open only). */
  closes_at?: string
}

export interface FirstAdminForm {
  email: string
  name: string
  password: string
  password_confirm: string
}

export type FirstAdminErrors = Partial<Record<keyof FirstAdminForm, string>>

export const MIN_PASSWORD = 12

export const TIMED_OUT_MESSAGE = 'Setup timed out. Restart the container to open it again.'

/** The server's answer to a first-run request by a host name over plain http (its guard against DNS rebinding). */
export const HOST_NOT_ALLOWED = 'first_run_host_not_allowed'

/** Whether err is the server refusing the first-run screen on this address (a name over plain http). */
export function isHostNotAllowed(err: unknown): boolean {
  return err instanceof ApiError && err.code === HOST_NOT_ALLOWED
}

/**
 * Whether the sign-in page hands over to the first-run screen: only for the setup form, its timed-out note, or the
 * note to open the panel by address. "done" and "sso" stay on the sign-in (an SSO-only server shows its SSO button
 * there, on any host).
 */
export function goesToFirstRun(state: FirstRunState | undefined, err: unknown): boolean {
  return isHostNotAllowed(err) || state === 'open' || state === 'timed_out'
}

/** Checks the form before it is sent; the server checks the same again. Empty: nothing to fix. */
export function validateFirstAdmin(f: FirstAdminForm): FirstAdminErrors {
  const e: FirstAdminErrors = {}
  const email = f.email.trim()
  if (!email) e.email = 'Enter an email address.'
  else if (!/^[^\s@<>]+@[^\s@<>]+$/.test(email)) e.email = 'This is not an email address.'
  if (f.name.trim().length > 200) e.name = 'At most 200 characters.'
  if ([...f.password].length < MIN_PASSWORD) e.password = `At least ${MIN_PASSWORD} characters.`
  else if ([...f.password].length > 256) e.password = 'At most 256 characters.'
  if (f.password_confirm !== f.password) e.password_confirm = 'The two passwords differ.'
  return e
}

/**
 * What a refused submission means for the screen: the first admin exists already (go to the sign-in), the window is
 * over (show the timed-out note), the address is a name over plain http (show how to open it instead), or an error to
 * show above the form.
 */
export function firstRunOutcome(err: unknown): 'done' | 'timed_out' | 'host' | 'error' {
  if (err instanceof ApiError) {
    if (err.code === 'already_set_up') return 'done'
    if (err.code === 'setup_timed_out') return 'timed_out'
    if (err.code === HOST_NOT_ALLOWED) return 'host'
  }
  return 'error'
}

/** The local time a screen closes at, as "14:05". */
export function closesAtLabel(iso: string | undefined, locale?: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' })
}
