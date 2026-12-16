import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { BRAND } from '../brand.config.mjs';
import { contrast } from '../lib/palette.mjs';
import { cmyk, CONTRAST_PAIRS, SWATCHES, colorSection } from '../lib/guide/color.mjs';
import { TYPE_SCALE, scaleSpec, lsSpec, typeSection } from '../lib/guide/type.mjs';
import { pctOf } from '../lib/guide/html.mjs';

// The kit README is hand-written; these tests keep it in sync with the constants once it exists.
const README = new URL('../../README.md', import.meta.url);
const readme = await readFile(README, 'utf8').catch(() => null);
const needsReadme = (t) => { if (readme === null) { t.skip('README.md not written yet'); return true; } return false; };

test('cmyk approximations are computed from the screen colours', () => {
  assert.deepEqual(cmyk('#000000'), [0, 0, 0, 100]);
  assert.deepEqual(cmyk('#FFFFFF'), [0, 0, 0, 0]);
  assert.deepEqual(cmyk('#FF0000'), [0, 100, 100, 0]);
  assert.deepEqual(cmyk('#0E0E0C'), [0, 0, 14, 95]);
  assert.deepEqual(cmyk('#FFB000'), [0, 31, 100, 0]);
});

test('every palette colour has a swatch', () => {
  assert.deepEqual(SWATCHES.map(([, , , k]) => k).sort(), Object.keys(BRAND.palette).sort());
});

test('contrast pairs show computed WCAG ratios, including a pair that must not carry text', () => {
  const html = colorSection();
  for (const { fg, bg } of CONTRAST_PAIRS) assert.ok(html.includes(`${contrast(fg, bg).toFixed(1).replace('.', ',')}:1`), `${fg} on ${bg}`);
  assert.ok(CONTRAST_PAIRS.some(({ fg, bg }) => contrast(fg, bg) >= 7), 'no AAA pair: is ink dark enough?');
});

test('type scale comes from brand.config.mjs: every step in order, line ≥ size, spec strings in the guide', () => {
  assert.deepEqual(TYPE_SCALE.map((s) => s.name), BRAND.typeScale.map((s) => s.name));
  const html = typeSection();
  for (const s of TYPE_SCALE) {
    assert.ok(s.line >= s.size, s.name);
    assert.ok(html.includes(`${scaleSpec(s)} · ${lsSpec(s)}`), `${s.name}: ${scaleSpec(s)} · ${lsSpec(s)}`);
  }
});

test('type-scale spec strings follow the unit of each step', () => {
  assert.equal(scaleSpec({ size: 64, line: 68 }), '64/68');
  assert.equal(scaleSpec({ size: 64, lh: 1.05 }), '64 / 1,05');
  assert.equal(lsSpec({ tracking: -0.03 }), '−0,03 em');
  assert.equal(lsSpec({ ls: 1.2 }), '+1,2 px');
  assert.equal(lsSpec({ tracking: 0 }), '0');
});

test('Turkish percentages carry the right suffix', () => {
  assert.deepEqual([70, 36, 25, 19, 40, 100, 42].map(pctOf), ['%70’i', '%36’sı', '%25’i', '%19’u', '%40’ı', '%100’ü', '%42’si']);
});

test('README colour table uses the computed CMYK values', (t) => {
  if (needsReadme(t)) return;
  for (const [name, hex] of SWATCHES) {
    const [c, m, y, k] = cmyk(hex);
    assert.ok(readme.includes(`\`${hex}\``) && readme.includes(`C${c} M${m} Y${y} K${k}`), `${name}: \`${hex}\` C${c} M${m} Y${y} K${k}`);
  }
});

test('README documents the type scale (size/line and letter spacing of every step)', (t) => {
  if (needsReadme(t)) return;
  // An English README writes decimals with a point ("−0.03 em", "64 / 1.05").
  const en = (v) => (BRAND.readme?.lang === 'en' ? v.replace(/(\d),(\d)/g, '$1.$2') : v);
  for (const s of TYPE_SCALE) assert.ok(readme.includes(en(scaleSpec(s))) && readme.includes(en(lsSpec(s))), `${s.name}: ${en(scaleSpec(s))} ${en(lsSpec(s))}`);
});
