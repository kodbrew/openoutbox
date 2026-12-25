/**
 * Runs in the page (page.evaluate): everything that does not fit the screen, one line each. Empty means the layout holds.
 *
 * width is the screen's width. phone adds the rules for a finger: nothing is cut with an ellipsis, everything to tap is at
 * least 40 px high, and text fields have 16 px text (iOS zooms in below it).
 */
export function findProblems({ width, phone }: { width: number; phone: boolean }): string[] {
  const out = new Set<string>()
  const root = document.scrollingElement!
  const label = (el: Element) => {
    const text = (el.getAttribute('aria-label') || el.textContent || '').trim().replace(/\s+/g, ' ').slice(0, 50)
    const cls = (el.getAttribute('class') ?? '').split(/\s+/).slice(0, 5).join('.')
    return `<${el.tagName.toLowerCase()}${cls && ' ' + cls}> "${text}"`
  }
  if (root.scrollWidth > width) out.add(`the page scrolls sideways (${root.scrollWidth} px on a ${width} px screen)`)

  // Made to scroll sideways: code blocks, and a table in a box of 42rem or wider. In a narrower box it must be cards.
  const CARDS_BELOW = 672
  const hasRoom = (table: Element) => table.parentElement!.clientWidth >= CARDS_BELOW
  const mayScroll = (el: Element) => {
    if (el.closest('pre')) return true
    const table = el.closest('table, [role=table]') ?? el.querySelector(':scope > table, :scope > [role=table]')
    return !!table && hasRoom(table)
  }
  // Text for screen readers only is one pixel, clipped.
  const readerOnly = (el: Element) => {
    for (let e: Element | null = el; e; e = e.parentElement) {
      const s = getComputedStyle(e)
      if (s.position === 'absolute' && (s.clipPath === 'inset(50%)' || s.clip === 'rect(0px, 0px, 0px, 0px)')) return true
    }
    return false
  }
  const outside = (r: DOMRect) => r.right > width + 1 || r.left < -1
  const visible = [...document.body.querySelectorAll('*')].filter((el) => {
    const r = el.getBoundingClientRect()
    return r.width > 0 && r.height > 0 && el.checkVisibility({ visibilityProperty: true }) && !readerOnly(el)
  })

  for (const el of visible.filter((e) => e.matches('table, [role=table]')))
    if (!hasRoom(el) && getComputedStyle(el).display === 'table') out.add(`not drawn as cards in a box of ${el.parentElement!.clientWidth} px: ${label(el)}`)

  for (const el of visible) {
    if (mayScroll(el)) {
      // It may scroll, but a finger cannot hover to read a value that is cut.
      const s = getComputedStyle(el)
      const cut = s.overflowX === 'hidden' && (el.scrollWidth > el.clientWidth + 1 || (s.webkitLineClamp !== 'none' && el.scrollHeight > el.clientHeight + 1))
      if (phone && cut && !el.closest('pre, [role=combobox]')) out.add(`text is cut: ${label(el)}`)
      continue
    }
    const r = el.getBoundingClientRect()
    // Only the outermost box is named: what is in it is outside too.
    if (outside(r) && !(el.parentElement && outside(el.parentElement.getBoundingClientRect())))
      out.add(`outside the screen (${Math.round(r.left)} to ${Math.round(r.right)}): ${label(el)}`)
    if (el instanceof SVGTextElement) {
      const chart = el.ownerSVGElement!.getBoundingClientRect()
      if (r.left < chart.left - 1 || r.right > chart.right + 1) out.add(`chart text is cut: ${label(el)}`)
    }
    if (!phone || el instanceof SVGElement) continue
    const s = getComputedStyle(el)
    if (s.display === 'inline') continue
    // A field scrolls its own value under the finger, so a long value is not a fault. (WebKit gives a field no `overflow`
    // of its own and counts the value in its scrollWidth.)
    if (el.matches('input, textarea, iframe')) continue
    const wide = el.scrollWidth > el.clientWidth + 1
    if (s.overflowX === 'auto' || s.overflowX === 'scroll') {
      if (wide) out.add(`scrolls sideways (${el.scrollWidth} in ${el.clientWidth}): ${label(el)}`)
    } else if (s.overflowX === 'hidden' || s.overflowX === 'clip') {
      // The chosen value of a list may be cut in its closed button: the open list shows it whole.
      const cut = wide || (s.webkitLineClamp !== 'none' && el.scrollHeight > el.clientHeight + 1)
      if (cut && !el.closest('[role=combobox]')) out.add(`text is cut: ${label(el)}`)
    } else if (wide && ![...el.children].some((c) => c.scrollWidth > c.clientWidth + 1 && getComputedStyle(c).display !== 'inline')) {
      out.add(`content wider than its box (${el.scrollWidth} in ${el.clientWidth}): ${label(el)}`)
    }
  }

  for (const el of visible.filter((e) => e.matches('[role=dialog], [role=listbox], [role=menu]'))) {
    const r = el.getBoundingClientRect()
    if (r.top < -1 || r.bottom > innerHeight + 1) out.add(`taller than the screen (${Math.round(r.top)} to ${Math.round(r.bottom)} of ${innerHeight}): ${label(el)}`)
  }
  if (!phone) return [...out]

  for (const el of visible.filter((e) => e.matches('input:not([type=checkbox]), textarea'))) {
    const size = parseFloat(getComputedStyle(el).fontSize)
    if (size < 16) out.add(`text field with ${size} px text: ${label(el)} ${el.getAttribute('placeholder') ?? ''}`)
  }

  // Tap targets, in the top layer only (an open dialog, list or menu covers the page). The finger must hit the element
  // itself 19 px above and below its middle, so a neighbour that covers part of it fails too.
  const layers = visible.filter((e) => e.matches('[role=dialog], [role=listbox], [role=menu]'))
  const top = layers.at(-1) ?? document.body
  const targets = visible.filter((e) => top.contains(e) && e.matches('button, a[href], input, textarea, label:has(input), [role=menuitem], [role=option]') && !e.closest('[data-sonner-toaster]'))
  for (const el of targets) {
    if (el.matches('input[type=checkbox]') && el.closest('label')) continue // its label is the target
    const inText = el.matches('a') && [...el.parentElement!.childNodes].some((n) => n.nodeType === Node.TEXT_NODE && n.textContent!.trim().length > 1)
    if (inText) continue
    if (el.matches(':disabled')) {
      if (el.getBoundingClientRect().height < 40) out.add(`only ${Math.round(el.getBoundingClientRect().height)} px high to tap: ${label(el)}`)
      continue
    }
    el.scrollIntoView({ block: 'center', behavior: 'instant' })
    const r = el.getBoundingClientRect()
    const hit = (dy: number) => {
      const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2 + dy)
      return !!at && (el.contains(at) || at.contains(el) && at.matches('label'))
    }
    if (!hit(0)) out.add(`covered, cannot be tapped: ${label(el)}`)
    else if (!hit(-19) || !hit(19)) out.add(`less than 40 px high to tap (${Math.round(r.height)} px): ${label(el)}`)
  }
  window.scrollTo(0, 0)
  return [...out]
}
