import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { loadFonts, textPath, WORDMARK, FONT_USE, FONT_ROLES, TURKISH_FAMILIES } from '../lib/type.mjs';
import { TYPE_SCALE } from '../lib/guide/type.mjs';

const TURKISH = 'çğıöşüÇĞİÖŞÜ';
const missing = (font, text) => [...new Set(text.replace(/\s/g, ''))].filter((c) => font.charToGlyph(c).index === 0);
const familyOfRole = (role) => FONT_ROLES[role][0];

test('every font covers the text it sets (checked in the cmap, not on a specimen page)', async () => {
  const f = await loadFonts();
  assert.deepEqual(missing(f[FONT_USE.wordmark], BRAND.name), [], 'wordmark font vs the name');
  assert.deepEqual(missing(f[FONT_USE.slogan], [...BRAND.slogan.tr, ...BRAND.slogan.en].join('')), [], 'slogan font');
  if (BRAND.tagline) assert.deepEqual(missing(f[FONT_USE.tagline], BRAND.tagline.tr + BRAND.tagline.en), [], 'tagline font');
  assert.deepEqual(missing(f[FONT_USE.domain], BRAND.site.domain), [], 'domain font');
  if (BRAND.endorsement) assert.deepEqual(missing(f[BRAND.endorsement.font], BRAND.endorsement.label), [], 'endorsement label font');
});

test('families in fonts.turkish carry every Turkish letter', async () => {
  const f = await loadFonts();
  for (const [role, [fam]] of Object.entries(FONT_ROLES))
    if (TURKISH_FAMILIES.includes(fam)) assert.deepEqual(missing(f[role], TURKISH), [], `${role} (${fam})`);
});

test('a family exempt from the Turkish check sets the wordmark only', () => {
  const exempt = Object.keys(BRAND.fonts.families).filter((k) => !TURKISH_FAMILIES.includes(k));
  const uses = [...Object.entries(FONT_USE).filter(([k, r]) => r && k !== 'wordmark').map(([k, r]) => [`fonts.use.${k}`, r]),
    ...TYPE_SCALE.map((s) => [`typeScale ${s.name}`, s.role]), ...(BRAND.endorsement ? [['endorsement.font', BRAND.endorsement.font]] : [])];
  for (const [where, role] of uses) assert.ok(!exempt.includes(familyOfRole(role)), `${where} uses ${role}, a family without Turkish letters`);
});

test('textPath applies tracking between letters only', async () => {
  const f = await loadFonts();
  const font = f[WORDMARK.font], gaps = [...BRAND.name].length - 1;
  const a = textPath(font, BRAND.name, { size: 100 });
  const b = textPath(font, BRAND.name, { size: 100, tracking: -0.035 });
  assert.ok(Math.abs(a.width - b.width - gaps * 3.5) < 0.01, `diff ${a.width - b.width}`);
  assert.match(b.d, /^M/);
  assert.ok(b.capHeight > 0 && b.ascent >= b.capHeight);
});

test('wordmark constants come from brand.config.mjs', () => {
  assert.deepEqual(WORDMARK, { text: BRAND.name, tracking: BRAND.wordmark.tracking, font: BRAND.fonts.use?.wordmark ?? BRAND.wordmark.font });
});

test('textPath never emits NaN (opentype.js toPathData bug on values like 678.0000000000001)', async () => {
  const font = (await loadFonts())[FONT_USE.slogan];
  const slogan = BRAND.slogan.tr.join('');
  assert.doesNotMatch(textPath(font, 'm', { size: 64, x: 663.6000000000001, y: 338 }).d, /NaN/);
  for (let i = 0; i < 400; i++) {
    const d = textPath(font, slogan, { size: 20 + (i % 80) + i / 7, tracking: -0.025, x: i * 1.37, y: 100 + i / 3 }).d;
    assert.match(d, /^[MLQCZ0-9.\s-]+$/, `iteration ${i}`);
  }
});

test('a missing glyph fails loudly instead of drawing .notdef', async () => {
  const font = (await loadFonts())[FONT_USE.wordmark];
  assert.throws(() => textPath(font, '\u{10FFFD}', { size: 10 }), /no glyph/);
});
