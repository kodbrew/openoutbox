import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { loadFonts } from '../lib/type.mjs';
import { COLORS, VARIANTS, VARIANT_NAMES } from '../lib/palette.mjs';
import { MARK_SMALL, X, markParts } from '../lib/mark.mjs';
import { svgToPng } from '../lib/raster.mjs';
import { LOCKUPS } from '../lib/names.mjs';
import { LOGO, BY, STACKED, wordmarkSvg, logoSvg, stackedSvg, endorsementSvg, logoMetrics, stackedMetrics, endorsementMetrics } from '../lib/lockups.mjs';

const fonts = await loadFonts();
const FN = { 'wordmark': wordmarkSvg, 'logo': logoSvg, 'logo-stacked': stackedSvg, 'endorsement': endorsementSvg };
const box = (svg) => svg.match(/viewBox="([^"]+)"/)[1].split(' ').map(Number);

for (const name of LOCKUPS)
  for (const v of VARIANT_NAMES)
    test(`${name}/${v} is outlined and renders`, () => {
      const svg = FN[name](fonts, v);
      assert.doesNotMatch(svg, /<text|<image/);
      assert.ok(svgToPng(svg, { height: 64 }).length > 0);
    });

test('lockup list follows the config (stacked logo when set, endorsement only in company kits)', () =>
  assert.deepEqual(LOCKUPS, ['logo', ...(BRAND.stacked ? ['logo-stacked'] : []), 'wordmark', ...(BRAND.endorsement ? ['endorsement'] : [])]));

test('wordmark has no accent colour and is one colour', () => {
  for (const v of ['color', 'color-on-dark']) {
    const fills = new Set([...wordmarkSvg(fonts, v).matchAll(/fill="(#[0-9A-F]{6})"/gi)].map((m) => m[1].toUpperCase()));
    assert.deepEqual([...fills], [VARIANTS[v].body.toUpperCase()], v);
  }
});

test('stacked logo: word centred under the mark, ratios from STACKED', (t) => {
  if (!STACKED) return t.skip('no stacked logo (BRAND.stacked)');
  const m = stackedMetrics(fonts);
  assert.ok(Math.abs(m.inkH / m.markH - STACKED.capRatio) < 0.01, `ink/mark ${m.inkH / m.markH}`);
  assert.ok(Math.abs(m.gap / m.markH - STACKED.gapRatio) < 0.01, `gap/mark ${m.gap / m.markH}`);
  assert.ok(Math.abs(m.wordCx - m.markCx) < 1e-3, 'centred');
});

test('without BRAND.stacked there is no stacked logo', (t) => {
  if (STACKED) return t.skip('stacked logo configured');
  assert.throws(() => stackedSvg(fonts, 'color'), /stacked/);
});

test('logo proportions follow LOGO (ink height, gap) and the text is optically centred', () => {
  const { ascenderH, markH, gap, markW, baseline, markCy } = logoMetrics(fonts);
  assert.ok(Math.abs(ascenderH / markH - LOGO.capRatio) < 0.01, `ink/mark ${ascenderH / markH}`);
  assert.ok(Math.abs(gap / markW - LOGO.gapRatio) < 0.01, `gap/mark ${gap / markW}`);
  assert.ok(Math.abs(baseline - ascenderH / 2 - markCy) < 1e-6, 'baseline→ink-top block centred on the mark');
});

test('grounded lockups keep 1.5X padding', () => {
  for (const name of ['logo', ...(STACKED ? ['logo-stacked'] : []), ...(BY ? ['endorsement'] : [])]) {
    const [, , wT, hT] = box(FN[name](fonts, 'color'));
    const [, , wG, hG] = box(FN[name](fonts, 'color-on-ink'));
    assert.ok(Math.abs(wG - wT - 3 * X) < 0.01 && Math.abs(hG - hT - 3 * X) < 0.01, name);
  }
});

test('endorsement label: muted on light, paper on dark', (t) => {
  if (!BY) return t.skip('product kit: no endorsement');
  assert.match(endorsementSvg(fonts, 'color'), new RegExp(COLORS.muted, 'i'));
  assert.match(endorsementSvg(fonts, 'color-on-dark'), new RegExp(`${COLORS.paper}" fill-opacity="0.7"`, 'i'));
});

test('endorsement viewBox contains the label’s descender', (t) => {
  if (!BY) return t.skip('product kit: no endorsement');
  for (const v of ['color', 'color-on-ink']) {
    const [, vy, , vh] = box(endorsementSvg(fonts, v));
    const { by } = endorsementMetrics(fonts);
    assert.ok(vy + vh >= by.y2 - 1e-6, `${v}: viewBox bottom ${vy + vh} < descender ${by.y2}`);
  }
});

test('endorsement uses the small-mark geometry (it lives in 12–16 px footers)', (t) => {
  if (!BY) return t.skip('product kit: no endorsement');
  const svg = endorsementSvg(fonts, 'color');
  const p = markParts(MARK_SMALL);
  for (const d of p.layers.flatMap((l) => l.d)) assert.ok(svg.includes(d), 'small-mark path missing');
});

test('product kits refuse to draw an endorsement', async (t) => {
  if (BY) return t.skip('company kit');
  assert.throws(() => endorsementSvg(fonts, 'color'), /endorsement/);
});
