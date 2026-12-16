// Writes the README's diagrams (docs/public/diagrams/readme-*-{light,dark}.svg) from the built site, so the README
// and the documentation draw the same thing from one source: the Vue diagrams in .vitepress/theme/diagrams.
//
//   npm run build && npm run readme-diagrams
//
// It takes the wide drawing of a diagram from a built page and gives it fixed colours for GitHub's light and dark
// themes (an SVG shown with <img> cannot read the site's CSS variables).
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const dist = join(root, '.vitepress', 'dist')
const out = join(root, 'public', 'diagrams')

// [output name, built page, index of the diagram on that page, title]
const diagrams = [
  ['readme-system', 'how-it-works/index.html', 0, 'The path of a message through OpenOutbox'],
  ['readme-feedback', 'concepts/feedback/index.html', 0, 'How SES events reach OpenOutbox and what they change'],
]

const themes = {
  light: { text: '#3c3c43', muted: '#67676c', bg: '#ffffff', border: '#c2c2c4', divider: '#e2e2e3', soft: '#f6f6f7', brand: '#be185d', accentFill: '#f9e7ef' },
  dark: { text: '#dfdfd6', muted: '#a0a0a8', bg: '#16171c', border: '#4a4e55', divider: '#2e2e32', soft: '#22232a', brand: '#f472b6', accentFill: '#3a1d2b' },
}

const sans = `-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Noto Sans', Helvetica, Arial, sans-serif`
const mono = `ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace`
const style = (c) => `
text { font-family: ${sans}; fill: ${c.text}; }
.t-muted { fill: ${c.muted}; } .t-strong { font-weight: 600; } .t-code { font-family: ${mono}; } tspan.t-code { font-size: 0.93em; }
rect, .shape { stroke-width: 1.5; }
.b-node, .shape { fill: ${c.bg}; stroke: ${c.border}; }
.b-accent { fill: ${c.accentFill}; stroke: ${c.brand}; }
.b-note { fill: ${c.soft}; stroke: none; }
.b-group { fill: none; stroke: ${c.border}; stroke-dasharray: 6 4; }
.a-line, .link { fill: none; stroke: ${c.muted}; stroke-width: 1.5; stroke-linecap: round; stroke-linejoin: round; }
.a-head, .dot { fill: ${c.muted}; }
.a-dashed .a-line { stroke-dasharray: 6 5; }
.a-accent .a-line { stroke: ${c.brand}; } .a-accent .a-head { fill: ${c.brand}; }
.sep { stroke: ${c.divider}; stroke-width: 1; }
.ring { fill: none; stroke: ${c.muted}; stroke-width: 1.5; }
.knock { fill: ${c.bg}; stroke: none; }
`

const esc = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;')

// Removes every match of re, again and again, until nothing matches (one pass can leave a new match behind).
const stripAll = (s, re) => {
  for (let prev; prev !== s; ) {
    prev = s
    s = s.replace(re, '')
  }
  return s
}

mkdirSync(out, { recursive: true })
for (const [name, page, index, title] of diagrams) {
  const html = readFileSync(join(dist, page), 'utf8')
  const figures = [...html.matchAll(/<figure class="oo-dg"[\s\S]*?<\/figure>/g)].map((m) => m[0])
  const fig = figures[index]
  if (!fig) throw new Error(`${page}: no diagram ${index}`)
  const desc = stripAll(fig.match(/<div class="oo-dg-sr">([\s\S]*?)<\/div>/)[1].replace(/<\/li>/g, ' '), /<[^>]*>/g)
    .replace(/[<>]/g, '').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
    .replace(/\s+/g, ' ').trim()
  const wide = fig.match(/<div class="oo-dg-wide"[^>]*>([\s\S]*?)<\/div>/)[1]
  let svg = stripAll(wide.match(/<svg[\s\S]*<\/svg>/)[0], /<!--[\s\S]*?-->/g)
  const [, , , w, h] = svg.match(/viewBox="([\d.-]+) ([\d.-]+) ([\d.]+) ([\d.]+)"/).map(Number)
  svg = svg.replace(/<svg[^>]*>/, (open) => {
    const viewBox = open.match(/viewBox="[^"]+"/)[0]
    return `<svg xmlns="http://www.w3.org/2000/svg" ${viewBox} width="${w}" height="${h}" role="img" aria-labelledby="t d">`
  })
  for (const [theme, colours] of Object.entries(themes)) {
    const file = svg.replace(/(<svg[^>]*>)/, `$1\n<title id="t">${esc(title)}</title>\n<desc id="d">${esc(desc)}</desc>\n<style>${style(colours)}</style>\n`)
    writeFileSync(join(out, `${name}-${theme}.svg`), file + '\n')
    console.log(`public/diagrams/${name}-${theme}.svg`)
  }
}
