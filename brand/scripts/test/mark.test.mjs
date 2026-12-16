import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { COLORS, DARK, VARIANTS, VARIANT_NAMES, contrast, assertContrast } from '../lib/palette.mjs';
import { MARK, MARK_SMALL, X, SMALL_BELOW, markParts, markBBox, markSvg, markGroup, layerFill } from '../lib/mark.mjs';
import { svgToRgba, svgToPng, svgBBox, pngSize, pngToRgba } from '../lib/raster.mjs';

const hex = (h) => h.match(/[0-9a-f]{2}/gi).map((x) => parseInt(x, 16));
const dist = (a, b) => Math.hypot(a[0] - b[0], a[1] - b[1], a[2] - b[2]);
const wrap = (g, inner) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${g.grid} ${g.grid}">${inner}</svg>`;
const MARKS = [MARK, MARK_SMALL];

test('8 variants in house order', () =>
  assert.deepEqual(VARIANT_NAMES, ['color', 'color-on-dark', 'black', 'white', 'black-on-white', 'white-on-black', 'color-on-white', 'color-on-ink']));

test('variant table maps palette roles', () => {
  assert.deepEqual(VARIANTS['color'], { body: COLORS.ink, accent: COLORS.accent, bg: null });
  assert.deepEqual(VARIANTS['color-on-dark'], { body: DARK.body, accent: DARK.accent, bg: null });
  assert.deepEqual(VARIANTS['white-on-black'], { body: COLORS.white, accent: null, bg: COLORS.ink });
  assert.deepEqual(VARIANTS['color-on-ink'], { body: DARK.body, accent: DARK.accent, bg: COLORS.ink });
  // dark-ground tones (brand.config.mjs → onDark) default to paper and the accent
  assert.deepEqual(DARK, { body: COLORS[BRAND.onDark?.body] ?? COLORS.paper, accent: COLORS[BRAND.onDark?.accent] ?? COLORS.accent });
});

test('text roles are readable on paper (WCAG AA)', () => {
  assert.ok(contrast(COLORS.accentInk, COLORS.paper) >= 4.5);
  assert.ok(contrast(COLORS.ink, COLORS.paper) >= 4.5);
});

test('assertContrast guards accent ink on paper (checked at build time)', () => {
  assert.doesNotThrow(() => assertContrast(COLORS));
  assert.throws(() => assertContrast({ ...COLORS, accentInk: '#BBBBBB', paper: '#FFFFFF' }), /contrast/i);
});

test('mark geometry: grids, clear space, small-mark threshold', () => {
  assert.equal(MARK.grid, BRAND.mark.grid);
  assert.equal(MARK_SMALL.grid, 16);
  assert.equal(SMALL_BELOW, BRAND.markSmall.below ?? 24);
  assert.equal(X, BRAND.mark.clear);
  assert.ok(X > 0 && X < MARK.grid / 2);
});

test('declared bboxes match the drawn ink (resvg)', () => {
  for (const g of MARKS) {
    const measured = svgBBox(wrap(g, markGroup(g, 'color')));
    for (const k of ['x', 'y', 'w', 'h']) assert.ok(Math.abs(measured[k] - g.bbox[k]) < 0.05 * (g.grid / 16), `${g.grid}-grid bbox.${k}: declared ${g.bbox[k]}, drawn ${measured[k]}`);
  }
});

test('mark stays inside its grid', () => {
  for (const g of MARKS) {
    const b = markBBox(g);
    assert.ok(b.x > 0 && b.y > 0 && b.x + b.w < g.grid && b.y + b.h < g.grid, `${g.grid}: ${JSON.stringify(b)}`);
  }
});

test('colour marks carry the accent; one-colour marks use the body colour only', () => {
  const re = new RegExp(COLORS.accent, 'i');
  assert.match(markSvg('color'), re);
  for (const v of ['black', 'white', 'black-on-white', 'white-on-black']) for (const small of [false, true]) {
    const fills = new Set([...markSvg(v, { small }).matchAll(/<path[^>]*fill="(#[0-9A-F]{6})"/gi)].map((m) => m[1].toUpperCase()));
    assert.deepEqual([...fills], [VARIANTS[v].body.toUpperCase()], `${v}${small ? ' small' : ''}: one colour`);
  }
});

// Mono is the silhouette of colour. Two-colour marks with mono: 'knockout' leave the accent out, so their mono body
// paths are the colour body paths; every other mark (layered, or mono: 'body') must keep the colour mark's exact
// outline, with knock-outs only inside.
test('two-colour knockout marks: one-colour body paths equal the colour body paths', (t) => {
  const knockout = MARKS.filter((g) => g.format === 'two-colour' && g.monoMode === 'knockout');
  if (!knockout.length) return t.skip('no two-colour knockout mark');
  for (const g of knockout) {
    const body = (v) => [...markGroup(g, v).matchAll(new RegExp(`<path d="([^"]+)" fill="${VARIANTS[v].body}"`, 'gi'))].map((m) => m[1]);
    assert.ok(body('color').length >= 1);
    assert.deepEqual(body('black'), body('color'), `${g.grid}-grid`);
  }
});

test('one-colour marks keep the exact outline of the colour mark (knock-outs are interior only)', (t) => {
  const exact = MARKS.filter((g) => g.format === 'layered' || g.monoMode === 'body');
  if (!exact.length) return t.skip('two-colour knockout marks: the accent knock-out may open the outline');
  for (const g of exact) {
    const W = 512, a = svgToRgba(wrap(g, markGroup(g, 'color')), { width: W }).data, m = svgToRgba(wrap(g, markGroup(g, 'black')), { width: W }).data;
    const A = (d, x, y) => (x < 0 || y < 0 || x >= W || y >= W ? 0 : d[(y * W + x) * 4 + 3]);
    let outside = 0, edge = 0, missed = 0;
    for (let y = 0; y < W; y++) for (let x = 0; x < W; x++) {
      if (A(m, x, y) > 200 && A(a, x, y) < 20) outside++;
      if (A(a, x, y) === 255 && [[-3, 0], [3, 0], [0, -3], [0, 3]].some(([dx, dy]) => A(a, x + dx, y + dy) === 0)) {
        edge++;
        if (A(m, x, y) < 128) missed++;
      }
    }
    assert.ok(outside < 20, `${g.grid}-grid: ${outside} one-colour pixels outside the colour mark`);
    assert.ok(missed / edge < 0.01, `${g.grid}-grid: ${missed}/${edge} outline pixels lost in one colour`);
  }
});

test('colour mark has no anti-aliasing seams inside (colours that fill a hole run under its edge)', () => {
  for (const g of MARKS) {
    const W = 512, a = svgToRgba(wrap(g, markGroup(g, 'color')), { width: W }).data;
    const A = (x, y) => a[(y * W + x) * 4 + 3];
    let seams = 0;
    for (let y = 3; y < W - 3; y++) for (let x = 3; x < W - 3; x++)
      if (A(x, y) < 250 && A(x - 3, y) === 255 && A(x + 3, y) === 255 && A(x, y - 3) === 255 && A(x, y + 3) === 255) seams++;
    assert.ok(seams < 10, `${g.grid}-grid: ${seams} seam pixels`);
  }
});

test('colour mark outline equals its declared silhouette (no gaps)', (t) => {
  const declared = MARKS.filter((g) => g.silhouette);
  if (!declared.length) return t.skip('no silhouette declared');
  for (const g of declared) {
    const sil = wrap(g, `<g${g.transform ? ` transform="${g.transform}"` : ''}><path d="${g.silhouette}" fill="#000"/></g>`);
    const a = svgToRgba(wrap(g, markGroup(g, 'color')), { width: 512 }).data, b = svgToRgba(sil, { width: 512 }).data;
    let off = 0;
    for (let i = 3; i < a.length; i += 4) if (Math.abs(a[i] - b[i]) > 96) off++;
    assert.ok(off < 20, `${g.grid}-grid: ${off} pixels differ from the silhouette`);
  }
});

test('grounded mark keeps X clearance around the artwork', () => {
  const svg = markSvg('color-on-ink');
  const [vx, vy, vw, vh] = svg.match(/viewBox="([^"]+)"/)[1].split(' ').map(Number);
  const b = markBBox(MARK);
  assert.equal(vw, vh);
  assert.ok(b.x - vx >= X - 1e-6 && b.y - vy >= X - 1e-6);
  assert.ok(vx + vw - (b.x + b.w) >= X - 1e-6 && vy + vh - (b.y + b.h) >= X - 1e-6);
  assert.match(svg, new RegExp(`<rect[^>]*fill="${COLORS.ink}"`, 'i'));
});

test('every mark svg renders', () => {
  for (const v of VARIANT_NAMES) for (const small of [false, true]) {
    const png = svgToPng(markSvg(v, { small }), { width: 64 });
    assert.equal(pngSize(png).width, 64);
  }
});

test('pngToRgba round-trips size and alpha', () => {
  const png = svgToPng(markSvg('color-on-white'), { width: 40 });
  const { width, height, data } = pngToRgba(png);
  assert.equal(width, 40); assert.equal(height, 40);
  assert.equal(data[3], 255);
});

test('markParts exposes colour layers, mono artwork and transform', () => {
  const p = markParts(MARK);
  assert.ok(p.layers.length >= 1 && p.layers.some((l) => l.fill === 'accent'));
  assert.ok(p.mono.length >= 1 && p.mono.every((d) => /^M/.test(d)));
  assert.equal(typeof p.transform, 'string');
});

// At 16 px every probe (a point inside the accent) must stay accent in colour variants. In one-colour variants it
// must keep what the one-colour drawing does there: a knock-out (ground shows) or a solid part (body colour).
function probeColours(svg, g, size = 16) {
  const [vx, vy, vw] = svg.match(/viewBox="([^"]+)"/)[1].split(' ').map(Number);
  const rgba = svgToRgba(svg, { width: size });
  return g.probes.map(([x, y]) => {
    const i = (Math.floor(((y - vy) * size) / vw) * size + Math.floor(((x - vx) * size) / vw)) * 4;
    return [rgba.data[i], rgba.data[i + 1], rgba.data[i + 2], rgba.data[i + 3]];
  });
}
test('16 px small marks keep the accent and the one-colour detail at every probe', (t) => {
  const g = MARK_SMALL;
  if (!g.probes.length) return t.skip('no probes declared');
  const W = 512, mono = svgToRgba(wrap(g, markGroup(g, 'black')), { width: W }).data;
  const solid = g.probes.map(([x, y]) => mono[(Math.floor((y * W) / g.grid) * W + Math.floor((x * W) / g.grid)) * 4 + 3] > 128);
  for (const v of VARIANT_NAMES) {
    const { body, accent, bg } = VARIANTS[v];
    const px = probeColours(markSvg(v, { small: true }), g);
    let ok;
    if (accent) {
      const others = [...new Set(g.layers.filter((l) => l.fill !== 'accent' && l.d.length).map((l) => layerFill(l.fill, v)))].map(hex);
      ok = px.filter((p) => p[3] > 128 && others.every((o) => dist(p, hex(accent)) < dist(p, o))).length;
    } else {
      ok = px.filter((p, i) => solid[i]
        ? p[3] > 128 && dist(p, hex(body)) < dist(p, hex(bg ?? '#808080'))
        : (bg ? dist(p, hex(bg)) < dist(p, hex(body)) : p[3] < 128)).length;
    }
    assert.equal(ok, px.length, `${v}: ${ok}/${px.length} probes`);
  }
});
