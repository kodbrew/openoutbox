// Validates brand.config.mjs before anything is drawn, so a half-filled config fails with a clear message.
// Optional fields (stacked, tagline, contrastPairs, typeScale units, mascot, styles, appIconArt, social options,
// company, zip, budget) are checked only when present.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { BRAND } from '../brand.config.mjs';

const HEX = /^#[0-9A-F]{6}$/i;
const KIT_ROOT = new URL('../../', import.meta.url);
const isPath = (d) => typeof d === 'string' && /^M/.test(d);

test('identity', () => {
  assert.ok(BRAND.name && typeof BRAND.name === 'string');
  assert.match(BRAND.slug, /^[a-z0-9]+(-[a-z0-9]+)*$/, 'slug: lowercase a-z, 0-9 and single dashes');
  assert.ok(['company', 'product'].includes(BRAND.kind));
  assert.equal(BRAND.kind === 'company', Boolean(BRAND.endorsement), 'company kits have an endorsement, product kits set it to null');
  if (BRAND.kind === 'product') {
    assert.ok(BRAND.company?.name, 'product kits name their company (company.name)');
    // optional: a kit that must stand on its own (public repository) names the company without linking its files
    if (BRAND.company?.endorsement != null) assert.match(BRAND.company.endorsement, /-endorsement-color\.svg$/, 'company.endorsement: path or https URL of the company kit’s …-endorsement-color.svg');
  }
  assert.ok(Array.isArray(BRAND.wrongSpellings) && BRAND.wrongSpellings.length >= 1 && !BRAND.wrongSpellings.includes(BRAND.name));
  assert.match(BRAND.site.url, /^https:\/\//);
  assert.ok(BRAND.site.url.includes(BRAND.site.domain));
});

test('slogans: [lead, accent, tail] in TR and EN; optional tagline in both', () => {
  for (const lang of ['tr', 'en']) {
    const s = BRAND.slogan[lang];
    assert.ok(Array.isArray(s) && s.length === 3 && s.every((p) => typeof p === 'string'), lang);
    assert.ok(s[1].trim().length > 0, `${lang}: accent run is empty`);
    if (BRAND.tagline) assert.ok(BRAND.tagline[lang], `tagline.${lang}`);
    if (BRAND.social?.lines === 2) assert.ok(s[0].includes(', '), `${lang}: two-line slogans break after the first ", " of the lead`);
  }
});

test('palette: six roles plus optional extra colours, usage shares, contrast pairs', () => {
  for (const r of ['ink', 'paper', 'accent', 'muted', 'accentInk', 'white']) assert.ok(BRAND.palette[r], `palette.${r}`);
  for (const [k, c] of Object.entries(BRAND.palette)) {
    assert.ok(c.name && c.use && c.role, `palette.${k} needs name, use and role`);
    assert.match(c.hex, HEX, `palette.${k}.hex`);
  }
  assert.equal(BRAND.usage.reduce((n, [, p]) => n + p, 0), 100, 'usage shares add up to 100');
  for (const [r] of BRAND.usage) assert.ok(BRAND.palette[r], `usage key ${r}`);
  for (const [fg, bg] of BRAND.contrastPairs ?? []) assert.ok(BRAND.palette[fg] && BRAND.palette[bg], `contrast pair ${fg}/${bg}`);
});

test('fonts: roles map to families with OFL licences; every text use is a role', () => {
  const { families, roles, use = {}, turkish } = BRAND.fonts;
  for (const [role, [fam, weight, file]] of Object.entries(roles)) {
    assert.ok(families[fam], `${role}: unknown family ${fam}`);
    assert.ok(Number.isInteger(weight) && weight >= 100 && weight <= 900, `${role}: weight`);
    assert.match(file, /\.ttf$/, `${role}: static TTF file name`);
  }
  for (const [key, f] of Object.entries(families)) {
    assert.ok(f.name, key);
    assert.match(f.license.file, /^OFL-.+\.txt$/, `${key}: licence file name`);
    assert.match(f.license.url, /^https:\/\//, `${key}: licence url`);
    assert.ok(f.license.copyright, `${key}: copyright line for the README`);
  }
  assert.ok(roles[use.wordmark ?? BRAND.wordmark.font], 'fonts.use.wordmark is a role');
  for (const [k, role] of Object.entries(use)) assert.ok(roles[role], `fonts.use.${k}: ${role} is not a role`);
  for (const k of turkish ?? []) assert.ok(families[k], `fonts.turkish: unknown family ${k}`);
  if (BRAND.endorsement) assert.ok(roles[BRAND.endorsement.font], 'endorsement.font is a role');
});

test('type scale: roles, sizes, one line-height unit and at most one tracking unit per step', () => {
  assert.ok(Array.isArray(BRAND.typeScale) && BRAND.typeScale.length >= 4, 'typeScale');
  for (const s of BRAND.typeScale) {
    assert.ok(s.name && BRAND.fonts.roles[s.role], `${s.name}: role ${s.role}`);
    assert.ok(s.size > 0 && s.sample, `${s.name}: size and sample`);
    assert.ok((s.line != null) !== (s.lh != null), `${s.name}: line (px) or lh (ratio)`);
    assert.ok(s.line == null || s.line >= s.size, `${s.name}: line ≥ size`);
    assert.ok(s.lh == null || (s.lh >= 1 && s.lh < 3), `${s.name}: lh is a ratio`);
    assert.ok(!(s.tracking != null && s.ls != null), `${s.name}: tracking (em) or ls (px), not both`);
  }
});

test('mark hooks', () => {
  for (const key of ['mark', 'markSmall']) {
    const m = BRAND[key];
    assert.ok(Number.isFinite(m.grid) && typeof m.draw === 'function', key);
    const art = m.draw();
    if (art.layers) {
      assert.ok(art.layers.length && art.layers.some((l) => l.fill === 'accent'), `${key}: layers with an accent layer`);
      for (const l of art.layers) {
        assert.ok(['body', 'accent'].includes(l.fill) || BRAND.palette[l.fill], `${key}: layer fill ${l.fill}`);
        assert.ok(l.d.length && l.d.every(isPath), `${key}: layer ${l.fill} path data`);
      }
      assert.ok(art.mono?.length && art.mono.every(isPath), `${key}.mono`);
    } else {
      assert.ok(Array.isArray(art.body) && art.body.length && art.body.every(isPath), `${key}.body`);
      assert.ok(!art.accent || art.accent.every(isPath), `${key}.accent`);
      assert.ok(['knockout', 'body', undefined].includes(m.mono), `${key}.mono`);
    }
  }
  assert.equal(BRAND.markSmall.grid, 16, 'the small mark is drawn on a 16 px grid');
  const below = BRAND.markSmall.below ?? 24;
  assert.ok(Number.isInteger(below) && below > 16 && below <= 64, 'markSmall.below: px threshold of the small mark');
  assert.ok(BRAND.mark.clear > 0 && BRAND.mark.clearNote, 'mark.clear (X) and mark.clearNote');
  assert.ok(BRAND.logo.capRatio > 0 && BRAND.logo.capRatio < 1 && BRAND.logo.gapRatio > 0);
  if (BRAND.stacked) {
    assert.ok(BRAND.stacked.capRatio > 0 && BRAND.stacked.capRatio < 1 && BRAND.stacked.gapRatio > 0, 'stacked ratios');
    assert.ok(BRAND.minSizes.stackedPx && BRAND.minSizes.stackedMm, 'minSizes.stackedPx / stackedMm');
  }
});

test('product additions: mascot poses and illustration styles exist', (t) => {
  const M = BRAND.mascot, S = BRAND.styles;
  if (!M && !S) return t.skip('no mascot or styles');
  if (M) {
    assert.ok(M.name && M.prefix && M.dir && M.sizes?.length && M.poses?.length, 'mascot: name, prefix, dir, sizes, poses');
    for (const [pose, label, use] of M.poses) {
      assert.ok(label && use, `${pose}: label and use`);
      assert.ok(existsSync(new URL(`${M.dir}/${M.prefix}-${pose}.png`, KIT_ROOT)), `${M.dir}/${M.prefix}-${pose}.png (relative to the kit root)`);
    }
    for (const k of ['iconPose', 'heroPose']) if (M[k]) assert.ok(M.poses.some(([p]) => p === M[k]), `mascot.${k}`);
  }
  if (S) {
    assert.ok(S.width > 0 && S.items?.length, 'styles: width, items');
    for (const [id, name, src] of S.items) {
      assert.match(id, /^[a-z0-9-]+$/, `style id ${id}`);
      assert.ok(name && existsSync(new URL(src, KIT_ROOT)), `${id}: ${src} (relative to the kit root)`);
    }
  }
});

test('surfaces, options and copy', () => {
  assert.match(BRAND.email.base, /^https:\/\/.+\/$/, 'email.base is an absolute https URL ending in /');
  assert.ok(BRAND.manifest.name && BRAND.manifest.short_name);
  assert.ok(!(BRAND.social.handle ?? '').startsWith('@'), 'social.handle (optional) without the @');
  assert.ok(['vector', 'mascot', undefined].includes(BRAND.appIconArt), "appIconArt: 'vector' or 'mascot'");
  if (BRAND.appIconArt === 'mascot' || BRAND.social?.art === 'mascot') assert.ok(BRAND.mascot, 'mascot art needs BRAND.mascot');
  if (BRAND.social?.mascotPose) assert.ok(BRAND.mascot?.poses.some(([p]) => p === BRAND.social.mascotPose), 'social.mascotPose');
  if (BRAND.zip) assert.equal(typeof BRAND.zip.includePdf, 'boolean', 'zip.includePdf');
  for (const k of ['pdfMB', 'zipMB']) if (BRAND.budget?.[k] != null) assert.ok(BRAND.budget[k] > 0, `budget.${k}`);
  const g = BRAND.guide;
  for (const k of ['title', 'lead', 'elementNote', 'essence', 'apps']) assert.ok(g[k], `guide.${k}`);
});
