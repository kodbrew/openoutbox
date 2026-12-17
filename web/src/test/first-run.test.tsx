import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { ApiError } from '@/lib/api'
import { closesAtLabel, firstRunOutcome, goesToFirstRun, isHostNotAllowed, TIMED_OUT_MESSAGE, validateFirstAdmin, type FirstAdminForm } from '@/lib/firstrun'
import { FirstRunView, type FirstRunViewProps } from '@/routes/first-run'

const good: FirstAdminForm = {
  email: 'owner@example.org',
  name: 'Owner',
  password: 'a long enough password',
  password_confirm: 'a long enough password',
}

const view = (p: Partial<FirstRunViewProps>) =>
  renderToStaticMarkup(<FirstRunView screen="form" form={good} errors={{}} {...p} />)

describe('first-run screen', () => {
  it('shows the form with every field and when it closes', () => {
    const html = view({ closesAt: '2026-12-17T09:15:00Z' })
    expect(html).toContain('data-first-run="form"')
    expect(html).toContain('Create the first admin')
    for (const label of ['Email', 'Name', 'Password', 'Repeat the password']) expect(html).toContain(`>${label}</label>`)
    expect(html.toLowerCase()).toContain('autocomplete="new-password"')
    expect(html.toLowerCase()).toContain('minlength="12"')
    expect(html).toContain('This screen is open until')
    expect(html).toContain(closesAtLabel('2026-12-17T09:15:00Z'))
    expect(html).toContain('Create admin and sign in')
    expect(html).not.toContain(TIMED_OUT_MESSAGE)
  })

  it('shows field errors next to their fields', () => {
    const errors = validateFirstAdmin({ email: 'nope', name: '', password: 'short', password_confirm: 'other' })
    const html = view({ errors })
    expect(html).toContain('This is not an email address.')
    expect(html).toContain('At least 12 characters.')
    expect(html).toContain('The two passwords differ.')
    expect(html.match(/aria-invalid="true"/g)).toHaveLength(3)
  })

  it('shows the timed-out note instead of the form', () => {
    const html = view({ screen: 'timed_out' })
    expect(html).toContain('data-first-run="timed_out"')
    expect(html).toContain('Setup timed out')
    expect(html).toContain(TIMED_OUT_MESSAGE)
    expect(html).not.toContain('<form')
  })

  it('tells to open the panel by IP address or over https on a host name over http', () => {
    const html = view({ screen: 'host' })
    expect(html).toContain('data-first-run="host"')
    expect(html).toContain('open the panel by its IP address')
    expect(html).toContain('http://&lt;ip&gt;:8081/admin/')
    expect(html).not.toContain('<form')
  })

  it('shows "already set up" with the way to the sign-in', () => {
    const html = view({ screen: 'done' })
    expect(html).toContain('data-first-run="done"')
    expect(html).toContain('Already set up')
    expect(html).toContain('href="/admin/login"')
    expect(html).not.toContain('<form')
  })

  it('shows a server error above the form', () => {
    const html = view({ error: new ApiError(429, 'rate_limited', 'too many attempts; try again in a few minutes') })
    expect(html).toContain('role="alert"')
    expect(html).toContain('Too many attempts')
  })
})

describe('first-run validation', () => {
  it('accepts a complete form', () => {
    expect(validateFirstAdmin(good)).toEqual({})
    expect(validateFirstAdmin({ ...good, name: '' })).toEqual({})
  })

  it('needs 12 characters, counted as characters, and a matching confirmation', () => {
    expect(validateFirstAdmin({ ...good, password: 'elevenchars', password_confirm: 'elevenchars' }).password).toBe(
      'At least 12 characters.',
    )
    expect(validateFirstAdmin({ ...good, password: 'twelve chars', password_confirm: 'twelve chars' })).toEqual({})
    expect(validateFirstAdmin({ ...good, password: 'ğğğğğğğğğğğğ', password_confirm: 'ğğğğğğğğğğğğ' })).toEqual({})
    expect(validateFirstAdmin({ ...good, password_confirm: 'something else' }).password_confirm).toBe('The two passwords differ.')
  })

  it('needs an email address', () => {
    expect(validateFirstAdmin({ ...good, email: '' }).email).toBe('Enter an email address.')
    expect(validateFirstAdmin({ ...good, email: 'owner example.org' }).email).toBe('This is not an email address.')
  })
})

describe('first-run outcomes', () => {
  it('sends an "already set up" answer to the sign-in and a timeout to its note', () => {
    expect(firstRunOutcome(new ApiError(409, 'already_set_up', 'x'))).toBe('done')
    expect(firstRunOutcome(new ApiError(410, 'setup_timed_out', TIMED_OUT_MESSAGE))).toBe('timed_out')
    expect(firstRunOutcome(new ApiError(403, 'first_run_host_not_allowed', 'x'))).toBe('host')
    expect(isHostNotAllowed(new ApiError(403, 'first_run_host_not_allowed', 'x'))).toBe(true)
    expect(isHostNotAllowed(new ApiError(403, 'forbidden', 'x'))).toBe(false)
    expect(firstRunOutcome(new ApiError(400, 'password_mismatch', 'the two passwords differ'))).toBe('error')
    expect(firstRunOutcome(new Error('network'))).toBe('error')
  })
})

describe('sign-in page and the first-run screen', () => {
  it('stays on the sign-in for an SSO-only server and once set up, on any host', () => {
    expect(goesToFirstRun('sso', null)).toBe(false)
    expect(goesToFirstRun('done', null)).toBe(false)
    expect(goesToFirstRun(undefined, null)).toBe(false)
    expect(goesToFirstRun(undefined, new ApiError(500, 'internal', 'x'))).toBe(false)
  })

  it('goes to the first-run screen for the form, the timed-out note and a refused host', () => {
    expect(goesToFirstRun('open', null)).toBe(true)
    expect(goesToFirstRun('timed_out', null)).toBe(true)
    expect(goesToFirstRun(undefined, new ApiError(403, 'first_run_host_not_allowed', 'x'))).toBe(true)
  })
})
