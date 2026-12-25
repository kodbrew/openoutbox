import { expect, test, type Page } from '@playwright/test'
import { apps, LONG_ADDRESS, messages, NOW, suppressions } from './fixtures'
import { mockApi, Refusal, type Answer } from './mock'

// What a page keeps when something goes wrong or closes: its rows, its forms and the keyboard focus.

const FAILED = 'the database did not answer'
/** The first answer, then a refusal. */
const once = (first: unknown): Answer => {
  let calls = 0
  return () => (calls++ === 0 ? first : new Refusal(400, 'invalid', FAILED))
}
const go = async (page: Page, path: string, over: Record<string, Answer> = {}) => {
  await page.clock.setFixedTime(NOW)
  await mockApi(page, { scenario: 'long', over })
  await page.goto('/admin' + path)
}
/** The label or text of the control with the focus. */
const focused = (page: Page) => page.evaluate(() => document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.textContent?.trim())

test('the messages stay when the older ones cannot be loaded', async ({ page }) => {
  await go(page, '/messages', { 'POST /messages/search': once({ messages, next_cursor: 'next' }) })
  const rows = page.getByRole('table').getByRole('row')
  await expect(rows).toHaveCount(1 + messages.length)
  await page.getByLabel('Recipient').fill('pat@example.com')
  await page.getByRole('button', { name: 'Load older' }).click()
  await expect(page.getByRole('alert')).toContainText(FAILED, { ignoreCase: true })
  // Beside the button that was pressed, which can be pressed again.
  await expect(page.getByRole('alert')).toBeInViewport()
  await expect(page.getByRole('button', { name: 'Load older' })).toBeEnabled()
  await expect(rows).toHaveCount(1 + messages.length)
  await expect(page.getByLabel('Recipient')).toHaveValue('pat@example.com')
})

test('the suppressions stay when they cannot be read again after one is removed', async ({ page }) => {
  await go(page, '/reputation?tab=suppressions', {
    'POST /suppressions/search': once({ suppressions, total: suppressions.length }),
    'POST /suppressions/remove': () => ({}),
  })
  const rows = page.getByRole('table').getByRole('row')
  await expect(rows).toHaveCount(1 + suppressions.length)
  await page.getByLabel('Sender domain').fill('example.com')
  await page.getByRole('button', { name: /^Remove suppression/ }).first().click()
  await page.getByRole('dialog').getByLabel('Address').fill(LONG_ADDRESS)
  await page.getByRole('dialog').getByRole('button', { name: 'Remove suppression' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByRole('alert')).toContainText(FAILED, { ignoreCase: true })
  await expect(page.getByRole('alert')).toContainText('may be out of date')
  await expect(rows).toHaveCount(1 + suppressions.length)
  await expect(page.getByLabel('Sender domain')).toHaveValue('example.com')
})

test('a page and what was typed on it stay when it cannot be read again after a change', async ({ page }) => {
  await go(page, '/apps/billing', {
    'GET /apps/:slug': once({ app: apps[1] }),
    'POST /apps/:slug/rules': () => ({}),
  })
  await page.getByLabel('Address to reserve').fill('billing@example.com')
  await page.getByLabel('New sender rule').fill('*@example.org')
  await page.getByLabel('New sender rule').press('Enter')
  await expect(page.getByRole('alert')).toContainText(FAILED, { ignoreCase: true })
  await expect(page.getByRole('heading', { level: 1, name: 'Billing' })).toBeVisible()
  await expect(page.getByLabel('Address to reserve')).toHaveValue('billing@example.com')
})

for (const how of ['Escape', 'a click outside', 'the close button'])
  test(`the focus goes back to the button that opened the dialog: ${how}`, async ({ page }) => {
    await go(page, '/domains')
    await page.getByRole('button', { name: 'Add domain' }).click()
    await expect(page.getByRole('dialog')).toBeVisible()
    if (how === 'Escape') await page.keyboard.press('Escape')
    else if (how === 'the close button') await page.getByRole('button', { name: 'Close' }).click()
    // Radix listens for clicks outside a moment after the dialog shows.
    else
      await expect(async () => {
        await page.mouse.click(5, 5)
        await expect(page.getByRole('dialog')).toHaveCount(0, { timeout: 500 })
      }).toPass()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await expect.poll(() => focused(page)).toBe('Add domain')
  })

test.describe('on a phone', () => {
  test.use({ viewport: { width: 844, height: 390 }, isMobile: true, hasTouch: true })

  test('a tap outside a dialog, and closing the navigation, bring the focus back too', async ({ page }) => {
    await go(page, '/domains')
    await page.getByRole('button', { name: 'Add domain' }).tap()
    await expect(page.getByRole('dialog')).toBeVisible()
    await expect(async () => {
      await page.touchscreen.tap(5, 380)
      await expect(page.getByRole('dialog')).toHaveCount(0, { timeout: 500 })
    }).toPass()
    await expect.poll(() => focused(page)).toBe('Add domain')
    await page.getByRole('button', { name: 'Open navigation' }).tap()
    await expect(page.getByRole('dialog')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect.poll(() => focused(page)).toBe('Open navigation')
  })

  test('in a low dialog the control with the focus is in view, all the way around', async ({ page, browserName }) => {
    test.skip(browserName === 'webkit', 'its Tab key goes to text fields only')
    await go(page, '/apps/billing')
    await page.getByRole('button', { name: 'Edit', exact: true }).first().tap()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toBeVisible()
    const seen = new Set<string>()
    for (let i = 0; i < 40 && !(seen.has('Save') && (await focused(page)) === 'Close'); i++) {
      seen.add((await focused(page)) ?? '')
      await page.keyboard.press('Tab')
      await expect(dialog.locator(':focus')).toBeInViewport({ ratio: 0.9 })
    }
    expect([...seen]).toContain('Save')
    expect(await focused(page)).toBe('Close')
    // And back, from the first control to the last.
    await page.keyboard.press('Shift+Tab')
    await expect(dialog.locator(':focus')).toBeInViewport({ ratio: 0.9 })
  })
})

test('an address that breaks before its "@" is still the plain address', async ({ page }) => {
  await go(page, '/messages')
  const from = page.getByRole('row').nth(2).getByRole('cell').nth(4)
  await expect(from).toHaveText('From' + 'no-reply@example.com')
  expect(await from.evaluate((el) => (getSelection()!.selectAllChildren(el), getSelection()!.toString().trim()))).toBe('no-reply@example.com')
  await expect(from).toMatchAriaSnapshot('- cell "no-reply@example.com"')
})
