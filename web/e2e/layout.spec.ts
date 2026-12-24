import { expect, test, type Page } from '@playwright/test'
import { NOW } from './fixtures'
import { mockApi, type Mock, type Scenario } from './mock'
import { pages, type View } from './pages'
import { findProblems } from './problems'

// The layout of every page at every width. A failure lists what does not fit (see problems.ts for the rules).

interface Screen {
  width: number
  height: number
  theme: 'light' | 'dark'
  phone: boolean
}
const phones: Screen[] = [
  { width: 360, height: 640, theme: 'light', phone: true },
  { width: 360, height: 640, theme: 'dark', phone: true },
  { width: 390, height: 844, theme: 'light', phone: true },
]
const larger: Screen[] = [768, 1024, 1440].map((width) => ({ width, height: 900, theme: 'light', phone: false }))
/** A phone on its side, for the dialogs and lists: they must fit in very little height. */
const onItsSide: Screen = { width: 640, height: 360, theme: 'light', phone: true }
const scenarios: Scenario[] = ['long', 'empty', 'error', 'loading']

async function open(page: Page, view: View, scenario: Scenario, screen: Screen) {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  await page.clock.setFixedTime(NOW)
  const mock = await mockApi(page, { scenario, role: view.role, signedIn: view.signedIn, over: view.over })
  await page.goto('/admin' + view.path)
  await expect(page.getByRole('heading', { level: 1, name: view.heading })).toBeVisible()
  const check = async (what: string) => {
    await settle(page, mock)
    expect.soft(await page.evaluate(findProblems, { width: screen.width, phone: screen.phone }), what).toEqual([])
    expect.soft(errors, `${what}: errors on the page`).toEqual([])
    expect.soft(mock.missing, `${what}: API calls without an answer in e2e/mock.ts`).toEqual([])
  }
  return check
}

/** Every answer is in and drawn: no call is open over three frames. */
async function settle(page: Page, mock: Mock) {
  await page.evaluate(() => document.fonts.ready)
  for (let quiet = 0; quiet < 3; ) {
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => setTimeout(r, 10))))
    quiet = mock.pending() === 0 ? quiet + 1 : 0
  }
}

for (const screen of [...phones, onItsSide, ...larger]) {
  test.describe(`${screen.width} px, ${screen.theme}`, () => {
    test.use({
      viewport: { width: screen.width, height: screen.height },
      colorScheme: screen.theme,
      contextOptions: { reducedMotion: 'reduce' },
      isMobile: screen.phone,
      hasTouch: screen.phone,
    })
    for (const [route, views] of Object.entries(pages))
      for (const [name, view] of Object.entries(views)) {
        for (const scenario of screen === onItsSide ? [] : scenarios)
          test(`${route}, ${name}: ${scenario}`, async ({ page }) => {
            const check = await open(page, view, scenario, screen)
            await check(scenario)
          })
        if (screen.phone)
          for (const [step, run] of Object.entries(view.steps ?? {}))
            test(`${route}, ${name}: ${step}`, async ({ page }) => {
              const check = await open(page, view, 'long', screen)
              await run(page)
              await check(step)
            })
      }
  })
}
