// The mark and the small mark, drawn by the hooks in brand.config.mjs, plus the grounded/transparent SVG frames.
//
// draw() may return either of two formats:
// - two-colour: { body: [d], accent: [d], transform?, bbox?, silhouette?, probes? } plus `mono` on the config entry
//   ('knockout': the accent is left out of one-colour variants, 'body': it is painted in the body colour);
// - layered (any number of colours): { layers: [{ fill, d: [d] }], mono: [d], transform?, bbox?, silhouette?,
//   probes?, parts?, clearShape? }. Colour variants paint the layers bottom → top; `fill` is 'body' (the variant's
//   body colour), 'accent' or any palette key (a fixed colour, the same on every ground). One-colour variants paint
//   `mono` in the body colour. Tests check that mono keeps the colour mark's outline (knock-outs only inside).
// Both formats resolve to { grid, layers, mono, ... }; the two-colour format renders exactly as it always did.
import { BRAND } from '../brand.config.mjs';
import { COLORS, VARIANTS } from './palette.mjs';
import { frame } from './frame.mjs';
import { svgBBox } from './raster.mjs';

const isPath = (d) => typeof d === 'string' && /^M/.test(d);

function resolve(spec, label) {
  const art = spec.draw();
  let g;
  if (art.layers) {
    if (!art.layers.length || !Array.isArray(art.mono) || !art.mono.length) throw new Error(`${label}.draw() must return layers: [{ fill, d }] and mono: [pathData, …]`);
    for (const l of art.layers) {
      if (!['body', 'accent'].includes(l.fill) && !COLORS[l.fill]) throw new Error(`${label}: unknown layer fill "${l.fill}" (use 'body', 'accent' or a palette key)`);
      if (!Array.isArray(l.d) || !l.d.every(isPath)) throw new Error(`${label}: layer "${l.fill}" needs d: [pathData, …]`);
    }
    if (!art.mono.every(isPath)) throw new Error(`${label}.mono must be absolute path data`);
    g = { grid: spec.grid, probes: [], ...art, format: 'layered' };
  } else {
    if (!Array.isArray(art.body) || !art.body.length) throw new Error(`${label}.draw() must return body: [pathData, …] (or layers + mono)`);
    const monoMode = spec.mono ?? 'knockout', accent = art.accent ?? [];
    if (!['knockout', 'body'].includes(monoMode)) throw new Error(`${label}.mono must be 'knockout' or 'body'`);
    g = {
      grid: spec.grid, probes: [], ...art, format: 'two-colour', monoMode,
      layers: [{ fill: 'accent', d: accent }, { fill: 'body', d: art.body }],
      mono: monoMode === 'body' ? [...accent, ...art.body] : art.body,
    };
  }
  if (!g.bbox) {
    const t = g.transform ? ` transform="${g.transform}"` : '';
    g.bbox = svgBBox(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${g.grid} ${g.grid}"><g${t}>${g.layers.flatMap((l) => l.d).map((d) => `<path d="${d}" fill="#000"/>`).join('')}</g></svg>`);
  }
  return g;
}

/** Resolved mark: { grid, layers, mono, format, transform?, bbox, silhouette?, probes, parts?, clearShape? } in grid units. */
export const MARK = resolve(BRAND.mark, 'mark');
/** Small sizes: a separate drawing on its own (16 px) grid so the details survive anti-aliasing. */
export const MARK_SMALL = resolve(BRAND.markSmall, 'markSmall');
/** Below this many pixels the small drawing is used: mark PNGs, favicon.ico layers (brand.config.mjs → markSmall.below). */
export const SMALL_BELOW = BRAND.markSmall.below ?? 24;
/** Clear-space unit, in MARK grid units. */
export const X = BRAND.mark.clear;
// Grounded small marks trade clear space for size, otherwise the details break up at 16 px.
export const SMALL_GROUND_PAD = 0.25;

export const markBBox = (g) => g.bbox;
/** Paths by role, for code that styles the parts itself (favicon.svg) and for tests. */
export const markParts = (g) => ({ layers: g.layers, mono: g.mono, transform: g.transform ?? '' });

/** Fill of a colour layer in a colour variant. */
export const layerFill = (fill, variant) => (fill === 'body' ? VARIANTS[variant].body : fill === 'accent' ? VARIANTS[variant].accent : COLORS[fill]);

/** The mark as a <g> fragment in its own grid coordinates (used by lockups, icons and the guide). */
export function markGroup(g, variant) {
  const { body, accent } = VARIANTS[variant];
  const t = g.transform ? ` transform="${g.transform}"` : '';
  const inner = accent
    ? g.layers.map((l) => l.d.map((d) => `<path d="${d}" fill="${layerFill(l.fill, variant)}"/>`).join('')).join('')
    : g.mono.map((d) => `<path d="${d}" fill="${body}"/>`).join('');
  return `<g${t}>${inner}</g>`;
}

export function markSvg(variant, { small = false } = {}) {
  const g = small ? MARK_SMALL : MARK;
  const inner = markGroup(g, variant);
  if (!VARIANTS[variant].bg) return frame({ inner, bbox: { x: 0, y: 0, w: g.grid, h: g.grid }, variant });
  // Grounded: a square around the artwork with X clear space on every side (X scaled to this drawing's grid).
  const b = g.bbox, side = Math.max(b.w, b.h);
  const clear = X * (g.grid / MARK.grid) * (small ? SMALL_GROUND_PAD : 1);
  const box = { x: b.x + b.w / 2 - side / 2, y: b.y + b.h / 2 - side / 2, w: side, h: side };
  return frame({ inner, bbox: box, variant, pad: clear });
}
