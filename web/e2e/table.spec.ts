import { expect, test } from '@playwright/test'
import { NOW, domains } from './fixtures'
import { mockApi } from './mock'
import { findProblems } from './problems'

test.use({ viewport: { width: 360, height: 640 }, isMobile: true, hasTouch: true })

test('a table drawn as cards is still a table for screen readers', async ({ page }) => {
  await page.clock.setFixedTime(NOW)
  await mockApi(page, { scenario: 'long' })
  await page.goto('/admin/domains')
  const table = page.getByRole('table')
  await expect(table.getByRole('columnheader')).toHaveText(['Domain', 'Status', 'DNS', 'Detail', 'Used by', 'Checked'])
  await expect(table.getByRole('row')).toHaveCount(1 + domains.length)
  // An empty cell too, or the cells after it would be read with the wrong header.
  await expect(table.getByRole('cell')).toHaveCount(6 * domains.length)
  const cells = table.getByRole('row').nth(1).getByRole('cell')
  await expect(cells).toHaveCount(6)
  await expect(cells.first()).toHaveText(domains[0].domain)
  // Drawn as cards: a row is as wide as the screen allows, and its values are below each other, each with its label.
  const card = table.getByRole('row').nth(1)
  expect(await card.evaluate((row) => getComputedStyle(row).display)).toBe('flex')
  const [dns, usedBy] = [await card.getByText('DNS', { exact: true }).boundingBox(), await card.getByText('Used by').boundingBox()]
  expect(usedBy!.x).toBe(dns!.x)
  expect(usedBy!.y).toBeGreaterThan(dns!.y + dns!.height)
  // The label is there for the eye only: the column header names the cell already.
  await expect(cells.nth(4).getByText('Used by')).toHaveAttribute('aria-hidden', 'true')
})

test('the layout check finds what it is there for', async ({ page }) => {
  await page.setContent(`
    <meta name="viewport" content="width=device-width">
    <div style="width: 500px">wide</div>
    <p style="width: 100px; overflow: hidden; white-space: nowrap">text that does not fit in its box</p>
    <div style="width: 200px; overflow-x: auto"><div role="table" style="display: block; width: 300px">cards</div></div>
    <div><table style="width: 900px"><tbody><tr><td>columns</td></tr></tbody></table></div>
    <button style="height: 20px">small</button>
    <input aria-label="field" style="height: 40px; font-size: 14px">`)
  const found = (await page.evaluate(findProblems, { width: 360, phone: true })).join('\n')
  for (const what of ['the page scrolls sideways', 'outside the screen', 'text is cut', 'scrolls sideways (300 in 200)', 'not drawn as cards', 'less than 40 px high', '14 px text'])
    expect(found).toContain(what)
})
