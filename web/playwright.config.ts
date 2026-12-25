import { defineConfig } from '@playwright/test'

// Layout tests in a real browser: the built panel (vite preview), with the admin API mocked in the page (e2e/mock.ts).
// `npm run test:layout` builds first. OO_E2E_PORT picks another port when the default one is taken,
// OO_E2E_BROWSER=webkit another browser.
const port = Number(process.env.OO_E2E_PORT ?? 5175)

export default defineConfig({
  testDir: './e2e',
  outputDir: './e2e-results',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: 0,
  workers: process.env.CI ? '100%' : 3,
  reporter: process.env.CI ? [['github'], ['list']] : [['list']],
  use: {
    browserName: process.env.OO_E2E_BROWSER === 'webkit' ? 'webkit' : 'chromium',
    baseURL: `http://127.0.0.1:${port}`,
    locale: 'en-GB',
    timezoneId: 'UTC',
    trace: 'off',
    screenshot: 'only-on-failure',
  },
  webServer: {
    command: `npx vite preview --host 127.0.0.1 --port ${port} --strictPort`,
    url: `http://127.0.0.1:${port}/admin/`,
    reuseExistingServer: false,
    timeout: 30_000,
  },
})
