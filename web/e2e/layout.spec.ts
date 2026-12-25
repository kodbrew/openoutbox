import { expect, test, type Page } from '@playwright/test'
import { NOW, ordinary } from './fixtures'
import { mockApi, type Mock, type Scenario } from './mock'
import { pages, type View } from './pages'
import { findProblems } from './problems'
import { readTables, unreachable, type Contents } from './tables'

// The layout of every page at every width. A failure lists what does not fit (see problems.ts and tables.ts for the rules).

interface Screen {
  width: number
  height: number
  theme?: 'dark'
  /** Used with a finger: the rules for phones apply. */
  touch?: boolean
  scenarios: Scenario[]
  /** Open every dialog, list and tab too. */
  steps?: boolean
  /** The height that is left when the keyboard is open. */
  keyboard?: number
}
const all: Scenario[] = ['long', 'empty', 'error', 'loading']
const screens: Screen[] = [
  { width: 360, height: 640, touch: true, scenarios: all, steps: true },
  { width: 360, height: 640, theme: 'dark', touch: true, scenarios: all, steps: true },
  { width: 390, height: 844, touch: true, scenarios: all, steps: true, keyboard: 420 },
  // Phones on their side.
  { width: 640, height: 360, touch: true, scenarios: [], steps: true },
  { width: 844, height: 390, touch: true, scenarios: ['long', 'error'], steps: true, keyboard: 170 },
  // A tablet, and screens with a mouse.
  { width: 1024, height: 768, touch: true, scenarios: ['long'] },
  { width: 768, height: 900, scenarios: all },
  { width: 1024, height: 900, scenarios: all },
  { width: 1280, height: 900, scenarios: [...all, 'ordinary'] },
  { width: 1440, height: 900, scenarios: [...all, 'ordinary'] },
]

/** The mock of the running test (each worker runs one at a time). */
let running: Mock | undefined
test.afterEach(async () => {
  await running?.close()
  running = undefined
})

async function open(page: Page, view: View, scenario: Scenario, screen: Screen) {
  const errors: string[] = []
  page.on('pageerror', (e) => errors.push(String(e)))
  await page.clock.setFixedTime(NOW)
  const mock = await mockApi(page, { scenario, role: view.role, signedIn: view.signedIn, over: view.over })
  running = mock
  const withData = scenario === 'long' || scenario === 'ordinary'
  const text = (s: string) => (scenario === 'ordinary' ? ordinary(s) : s)
  await page.goto('/admin' + text(view.path))
  const heading = withData ? text(view.heading) : (view.headingWithoutData ?? view.heading)
  // A placeholder has no name to look for.
  if (heading === '') await expect(page.locator('h1')).toBeVisible()
  else await expect(page.getByRole('heading', { level: 1, name: heading, exact: true })).toBeVisible()
  await settle(page, mock)

  if (withData) {
    // The page shows its data and nothing was refused. Otherwise the checks below look at an empty page.
    for (const s of view.shows ?? []) await expect(page.getByText(text(s)).filter({ visible: true }).first(), `shows "${text(s)}"`).toBeVisible()
    await expect(page.getByRole('alert'), 'error notes').toHaveCount(view.alert ? 1 : 0)
  }
  let contents: Contents = []
  if (view.tables && (withData || scenario === 'loading')) {
    const read = await page.evaluate(readTables, {
      tables: view.tables, loading: scenario === 'loading', wide: withData && screen.width >= 1024, fits: scenario === 'ordinary',
    })
    expect.soft(read.problems, 'tables').toEqual([])
    contents = read.contents
  }

  const check = async (what: string) => {
    await settle(page, mock)
    expect.soft(await page.evaluate(findProblems, { width: screen.width, phone: !!screen.touch }), what).toEqual([])
    expect.soft(errors, `${what}: errors on the page`).toEqual([])
    expect.soft(mock.missing, `${what}: API calls without an answer in e2e/mock.ts`).toEqual([])
  }
  return { check, contents, mock }
}

/** Every answer is in and drawn: no call is open over three frames. */
async function settle(page: Page, mock: Mock) {
  await page.evaluate(() => document.fonts.ready.then(() => {}))
  for (let quiet = 0; quiet < 3; ) {
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => setTimeout(r, 10))))
    quiet = mock.pending() === 0 ? quiet + 1 : 0
  }
}

for (const screen of screens) {
  const name = `${screen.width}x${screen.height}, ${screen.theme ?? 'light'}, ${screen.touch ? 'touch' : 'mouse'}`
  test.describe(name, () => {
    test.use({
      viewport: { width: screen.width, height: screen.height },
      colorScheme: screen.theme ?? 'light',
      contextOptions: { reducedMotion: 'reduce' },
      isMobile: !!screen.touch,
      hasTouch: !!screen.touch,
    })
    for (const [route, views] of Object.entries(pages))
      for (const [title, view] of Object.entries(views)) {
        for (const scenario of screen.scenarios) {
          if (scenario === 'ordinary' && !view.tables) continue
          test(`${route}, ${title}: ${scenario}`, async ({ page }) => {
            const { check, contents, mock } = await open(page, view, scenario, screen)
            await check(scenario)
            // On a phone each table shows the same values, links and buttons as on a wide screen.
            if (screen.width < 640 && scenario === 'long' && view.tables) {
              await page.setViewportSize({ width: 1440, height: 900 })
              await settle(page, mock)
              const wide = await page.evaluate(readTables, { tables: view.tables, loading: false, wide: false, fits: false })
              expect(contents, 'the tables on this phone, compared with 1440 px').toEqual(wide.contents)
            }
          })
        }
        for (const [step, run] of Object.entries((screen.steps && view.steps) || {}))
          test(`${route}, ${title}: ${step}`, async ({ page }) => {
            const { check, mock } = await open(page, view, 'long', screen)
            await run(page)
            await check(step)
            if (screen.keyboard) {
              await page.setViewportSize({ width: screen.width, height: screen.keyboard })
              await settle(page, mock)
              expect(await page.evaluate(unreachable), `${step}, with the keyboard open`).toEqual([])
            }
          })
      }
  })
}
