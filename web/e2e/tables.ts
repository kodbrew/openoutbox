/** What a view's table must be. */
export interface TableSpec {
  /** Its column headers, in order; '' for a column of buttons and links. */
  columns: string[]
  /** The column that tells a row's state: from 1024 px it is in view without scrolling sideways. */
  state?: string
}

/** Every cell of every table as one can see it: its text and the names of its links and buttons, by row. */
export type Contents = string[][][]

interface Options {
  tables: TableSpec[]
  /** Placeholder rows: only the headers and the cards are checked. */
  loading: boolean
  /** The state columns must be in view, and what is out of view must not make a row taller. */
  wide: boolean
  /** Nothing may need scrolling sideways, be cut, or break an address other than before its "@": for values of ordinary length. */
  fits: boolean
}

/** Runs in the page (page.evaluate): what is wrong with its tables, and what they show. */
export function readTables({ tables, loading, wide, fits }: Options): { problems: string[]; contents: Contents } {
  const problems = new Set<string>()
  /** Seen on the screen: not hidden, and not one clipped pixel for screen readers. */
  const seen = (el: Element | null) => {
    // An element without a box of its own is seen when the one around it is.
    while (el && getComputedStyle(el).display === 'contents') el = el.parentElement
    if (!el?.checkVisibility({ visibilityProperty: true, opacityProperty: true })) return false
    for (let e: Element | null = el; e; e = e.parentElement) if (getComputedStyle(e).clipPath === 'inset(50%)') return false
    return true
  }
  /** Read by a screen reader: clipped is fine, hidden is not. */
  const inTree = (el: Element) => el.checkVisibility({ visibilityProperty: true }) && !el.closest('[aria-hidden=true]')
  const texts = (el: Element) => {
    const out: Text[] = []
    for (const w = document.createTreeWalker(el, NodeFilter.SHOW_TEXT); w.nextNode(); ) if (w.currentNode.textContent!.trim()) out.push(w.currentNode as Text)
    return out
  }
  const squash = (s: string | null) => (s ?? '').trim().replace(/\s+/g, ' ')

  const found = [...document.querySelectorAll('[role=table]')].filter((t) => (t.querySelector('tbody[aria-busy]') !== null) === loading)
  // A page may load without placeholder rows, or with them in some of its tables only.
  if (!loading && found.length !== tables.length) problems.add(`${found.length} tables with ${loading ? 'placeholders' : 'data'}, not ${tables.length}`)
  const contents = found.map((table, n) => {
    const spec = tables[n]
    const heads = [...table.querySelectorAll('[role=columnheader]')].filter(inTree).map((h) => squash(h.textContent))
    if (spec && heads.join('|') !== spec.columns.join('|')) problems.add(`the columns are "${heads.join('", "')}", not "${spec.columns.join('", "')}"`)
    const box = table.parentElement!
    box.scrollLeft = 0
    const view = box.getBoundingClientRect()
    if (fits && box.scrollWidth > box.clientWidth) problems.add(`"${heads[0]}" table scrolls sideways (${box.scrollWidth} in ${box.clientWidth})`)
    const cards = box.clientWidth < 672
    const rows = [...table.querySelectorAll('tbody > tr')]
    if (rows.length === 0) problems.add(`no rows in the "${heads[0]}" table`)
    return rows.map((row, r) => {
      const at = (i: number) => `row ${r + 1}, ${heads[i] ? `"${heads[i]}"` : `column ${i + 1}`}`
      if (cards && getComputedStyle(row).display === 'table-row') problems.add(`row ${r + 1} is not a card in a box of ${box.clientWidth} px`)
      const cells = [...row.children]
      const read = cells.filter((c) => c.matches('[role=cell]') && inTree(c)).reduce((sum, c) => sum + Number(c.getAttribute('aria-colspan') ?? 1), 0)
      if (read !== heads.length) problems.add(`row ${r + 1} has ${read} cells for a screen reader, not ${heads.length}`)
      if (loading) return []
      if (fits)
        cells.forEach((c, i) => {
          for (const el of c.querySelectorAll('*')) {
            const s = getComputedStyle(el)
            const cut = s.overflowX !== 'visible' && (el.scrollWidth > el.clientWidth + 1 || (s.webkitLineClamp !== 'none' && el.scrollHeight > el.clientHeight + 1))
            if (cut) problems.add(`cut: "${squash(el.textContent)}" of ${at(i)}`)
          }
          for (const t of texts(c)) {
            const range = document.createRange()
            range.selectNodeContents(t)
            const lines = new Set([...range.getClientRects()].map((b) => Math.round(b.top)))
            // The part before the "@" has a <wbr> after it.
            const part = /^\S*@\S+$/.test(t.textContent!.trim()) || t.parentElement!.nextElementSibling?.tagName === 'WBR'
            if (part && lines.size > 1) problems.add(`the address breaks inside a part: "${t.textContent!.trim()}" of ${at(i)}`)
          }
        })

      const need = cells.map((c) => {
        const range = document.createRange()
        range.selectNodeContents(c)
        // WebKit leaves the box of a button, or of a link drawn as one, out of the range's.
        const boxes = [range, ...c.querySelectorAll('a, button')].map((x) => x.getBoundingClientRect()).filter((b) => b.height > 0)
        return Math.max(0, ...boxes.map((b) => b.bottom)) - Math.min(...boxes.map((b) => b.top), Infinity)
      })
      const inView = cells.map((c) => c.getBoundingClientRect().right <= view.right + 1)
      const spare = row.getBoundingClientRect().height - 21 - Math.max(...need.filter((_, i) => inView[i]))
      if (wide && spare > 6) problems.add(`row ${r + 1} is ${Math.round(spare)} px taller than what is in view of it needs`)

      return cells.map((c, i) => {
        const [label, value] = c.children.length > 1 ? [c.children[0], c.children[1]] : [null, c.children[0] ?? c]
        const height = (part: Node) => {
          const range = document.createRange()
          range.selectNode(part)
          return range.getBoundingClientRect().height
        }
        const parts = [...texts(value), ...value.querySelectorAll('a, button, [role=meter]')]
        const hidden = parts.find((p) => !seen(p instanceof Element ? p : p.parentElement) || height(p) === 0)
        if (hidden) problems.add(`not visible: "${squash(hidden.textContent)}" of ${at(i)}`)
        if (cards && label && parts.length > 0 && (!seen(label) || squash(label.textContent) !== heads[i]))
          problems.add(`the label is "${seen(label) ? squash(label.textContent) : ''}", not the header: ${at(i)}`)
        if (wide && spec?.state !== undefined && heads[i] === spec.state && !inView[i])
          problems.add(`the state is out of view by ${Math.round(c.getBoundingClientRect().right - view.right)} px: ${at(i)}`)
        const controls = [...value.querySelectorAll('a, button')].filter(seen).map((b) => `[${squash(b.getAttribute('aria-label') ?? b.textContent)}]`)
        return [...texts(value).filter((t) => seen(t.parentElement)).map((t) => squash(t.textContent)), ...controls].join(' ')
      })
    })
  })
  for (const { state, columns } of loading ? [] : tables) if (state !== undefined && !columns.includes(state)) problems.add(`no column "${state}"`)
  return { problems: [...problems], contents }
}

/** Runs in the page: what cannot be pressed in the open dialog, however it is scrolled, on a screen that is very low. */
export function unreachable(): string[] {
  const dialog = [...document.querySelectorAll('[role=dialog]')].at(-1)
  if (!dialog || document.querySelector('[role=menu], [role=listbox]')) return []
  const out: string[] = []
  const r = dialog.getBoundingClientRect()
  if (r.top < 0 || r.bottom > innerHeight) out.push(`the dialog is outside the screen (${Math.round(r.top)} to ${Math.round(r.bottom)} of ${innerHeight})`)
  for (const el of dialog.querySelectorAll('h2, a[href], button, input, textarea')) {
    if (el.closest('[aria-hidden=true]') || el.matches(':disabled') || !el.checkVisibility() || el.clientWidth <= 1) continue
    el.scrollIntoView({ block: 'center', behavior: 'instant' })
    const b = el.getBoundingClientRect()
    const at = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2)
    if (!at || !(el.contains(at) || el.closest('label')?.contains(at)))
      out.push(`cannot be reached: ${(el.getAttribute('aria-label') || el.textContent || el.id).trim().slice(0, 50)}`)
  }
  return out
}
