// Colour section: values (HEX/RGB/CMYK), usage proportions and computed WCAG contrast pairs.
import { BRAND } from '../../brand.config.mjs';
import { COLORS, EXTRA_KEYS, contrast } from '../palette.mjs';
import { esc, section, tr } from './html.mjs';

/** Naive screen → CMYK approximation (percent), as documented in the README. */
export function cmyk(hex) {
  const [r, g, b] = hex.match(/[0-9a-f]{2}/gi).map((h) => parseInt(h, 16) / 255);
  const k = 1 - Math.max(r, g, b);
  if (k >= 1) return [0, 0, 0, 100];
  return [...[r, g, b].map((v) => Math.round(((1 - v - k) / (1 - k)) * 100)), Math.round(k * 100)];
}
export const rgb = (hex) => hex.match(/[0-9a-f]{2}/gi).map((h) => parseInt(h, 16)).join(' ');

const P = BRAND.palette;
/** Every palette key in display order: grounds and accent first, then the brand's extra colours, then the tones. */
export const SWATCH_KEYS = ['ink', 'paper', 'accent', ...EXTRA_KEYS, 'muted', 'accentInk', 'white'];
/** [name, hex, role description, key] in display order. */
export const SWATCHES = SWATCH_KEYS.map((k) => [P[k].name, P[k].hex, P[k].role, k]);
export const USAGE = BRAND.usage.map(([role, pct]) => [P[role].name, P[role].hex, pct]);
const pair = ([fg, bg]) => ({ fg: COLORS[fg], bg: COLORS[bg], label: `${P[fg].name} / ${P[bg].name}` });
// brand.config.mjs → contrastPairs ([fg, bg] palette keys); otherwise the house set: two strong text pairs, the
// accent on both grounds, muted on both grounds.
export const CONTRAST_PAIRS = (BRAND.contrastPairs ?? [
  ['ink', 'paper'], ['paper', 'ink'], ['ink', 'white'], ['accent', 'ink'], ['accentInk', 'paper'], ['muted', 'ink'], ['muted', 'paper'], ['accent', 'paper'],
]).map(pair);
export const rating = (r) => r >= 7 ? ['ok', 'AAA · her metin'] : r >= 4.5 ? ['ok', 'AA · gövde metni'] : r >= 3 ? ['mid', 'Yalnızca büyük metin ve ikon'] : ['bad', 'Metin için kullanmayın'];
// Text colour on a swatch: whichever of ink / paper reads better.
const onSwatch = (hex) => (contrast(hex, COLORS.ink) >= contrast(hex, COLORS.paper) ? COLORS.ink : COLORS.paper);

export const colorSection = () => section({
  id: 'renk',
  title: 'Renk',
  note: 'CMYK değerleri ekrandan yaklaşık dönüşümdür; baskıda prova alın',
  body: `<div class="swatch-grid">${SWATCHES.map(([name, hex, role, key]) => {
    const [c, m, y, k] = cmyk(hex);
    return `<div class="swatch"><div class="chipbig" style="background:${hex};color:${onSwatch(hex)}">${esc(name)}${P[key].token ? `<small>${esc(P[key].token)}</small>` : ''}</div>
      <dl><dt>HEX</dt><dd>${hex}</dd><dt>RGB</dt><dd>${rgb(hex)}</dd><dt>CMYK</dt><dd>C${c} M${m} Y${y} K${k}</dd></dl><p>${role}</p></div>`;
  }).join('')}</div>
  <div class="lbl sp">Kullanım oranı</div>
  <div class="usage">${USAGE.map(([n, hex, p]) => `<div style="flex:${p};background:${hex};color:${onSwatch(hex)}" title="${esc(n)} %${p}">${p >= 4 ? `${esc(n)} %${p}` : ''}</div>`).join('')}</div>
  <p class="hint">Zemin renkleri: ${P.paper.name} ve ${P.ink.name}. ${P.accent.name} bir vurgu rengidir, asla geniş bir zemin ya da gövde metni değildir.</p>
  <div class="lbl sp">Erişilebilir eşleşmeler <span>· WCAG kontrast oranı, hesaplanmış</span></div>
  <div class="pairs">${CONTRAST_PAIRS.map(({ fg, bg, label }) => {
    const r = contrast(fg, bg), [cls, text] = rating(r);
    return `<div class="pair" style="background:${bg};color:${fg}"><div class="aa">Aa</div><div class="pl">${label}</div><div class="r ${cls}"><b>${tr(r.toFixed(1))}:1</b> ${text}</div></div>`;
  }).join('')}</div>`,
});
