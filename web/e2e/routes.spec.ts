import { expect, test } from '@playwright/test'
import { createServer } from 'vite'
import { pages } from './pages'

/** The paths of the real router. Vite loads it, as it does for the panel (aliases, import.meta.env). */
async function routerPaths(): Promise<string[]> {
  const vite = await createServer({ server: { middlewareMode: true, ws: false }, appType: 'custom', logLevel: 'error', optimizeDeps: { noDiscovery: true } })
  try {
    const { router } = (await vite.ssrLoadModule('/src/router.tsx')) as { router: { routesById: Record<string, { fullPath: string; options: { path?: string } }> } }
    return Object.values(router.routesById)
      .filter((r) => r.options.path !== undefined) // not the root and the signed-in layout: they have no path of their own
      .map((r) => r.fullPath)
  } finally {
    await vite.close()
  }
}

test('every route of the panel has its layout tests', async () => {
  const paths = await routerPaths()
  expect(paths.length).toBeGreaterThan(5)
  expect(Object.keys(pages).sort(), 'add the new route to e2e/pages.ts').toEqual([...paths].sort())
})
