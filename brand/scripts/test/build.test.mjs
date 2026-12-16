import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { execFileSync } from 'node:child_process';
import { BRAND } from '../brand.config.mjs';
import { build, GENERATED, ZIP_INCLUDES_PDF, sizeWarnings } from '../build.mjs';
import { KIT, LOCKUPS, MASCOT, mascotFile, styleFile } from '../lib/names.mjs';
import { pngSize, pngColorType, pngToRgba, svgToPng, svgToRgba, encodePng, OPTIMIZE_PNG } from '../lib/raster.mjs';
import { MARK_SIZES, LOCKUP_HEIGHTS } from '../lib/sizes.mjs';
import { X, MARK, MARK_SMALL, SMALL_BELOW, markBBox, markSvg } from '../lib/mark.mjs';
import { tr, pctOf } from '../lib/guide/html.mjs';

const tmpDir = () => fs.mkdtemp(path.join(os.tmpdir(), `${KIT.slug}-kit-`));
const s = KIT.slug;
const reS = s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const README = new URL('../../README.md', import.meta.url);
const readme = await fs.readFile(README, 'utf8').catch(() => null);
// The README's language (brand.config.mjs → readme.lang, default Turkish) sets the number formats checked below.
const EN = BRAND.readme?.lang === 'en';
const needsReadme = (t) => { if (readme === null) { t.skip('README.md not written yet'); return true; } return false; };

// One shared build for the read-only checks; tests that mutate the output build their own.
const shared = await tmpDir();
const files = await build(shared);

test('GENERATED lists only build outputs (optional product folders only when configured)', () =>
  assert.deepEqual(GENERATED, ['svg', 'png', 'icons', 'social', 'email', ...(BRAND.mascot ? ['mascot'] : []), ...(BRAND.styles ? ['styles'] : []), 'preview.html', KIT.pdf, KIT.zip]));

test('writes the full svg/png matrix', async () => {
  const count = (re) => files.filter((f) => re.test(f)).length;
  const elements = 2 + LOCKUPS.length; // mark, mark-small + lockups
  assert.equal(count(new RegExp(`^svg/[a-z-]+/${reS}-[a-z-]+\\.svg$`)), elements * 8);
  assert.equal(count(new RegExp(`^png/mark/${reS}-mark-[a-z-]+-\\d+\\.png$`)), 8 * MARK_SIZES.length);
  assert.equal(count(new RegExp(`^png/(${LOCKUPS.join('|')})/${reS}-[a-z-]+-h\\d+\\.png$`)), LOCKUPS.length * 8 * LOCKUP_HEIGHTS.length);
  assert.ok(files.includes(`svg/mark/${s}-mark-color-on-ink.svg`));
  assert.ok(files.includes(`png/logo/${s}-logo-color-on-dark-h512.png`));
  for (const f of files) await fs.access(path.join(shared, f));
});

test('png sizes match their names', async () => {
  const size = async (f) => pngSize(await fs.readFile(path.join(shared, f)));
  assert.deepEqual(await size(`png/mark/${s}-mark-color-256.png`), { width: 256, height: 256 });
  assert.deepEqual(await size(`png/mark/${s}-mark-black-16.png`), { width: 16, height: 16 });
  assert.equal((await size(`png/logo/${s}-logo-color-h128.png`)).height, 128);
  assert.equal((await size(`png/wordmark/${s}-wordmark-white-h32.png`)).height, 32);
});

test('small-mark SVGs use the small grid', async () => {
  const small = await fs.readFile(path.join(shared, `svg/mark-small/${s}-mark-small-color.svg`), 'utf8');
  assert.match(small, new RegExp(`viewBox="0 0 ${MARK_SMALL.grid} ${MARK_SMALL.grid}"`));
});

test(`mark PNGs below markSmall.below (${SMALL_BELOW} px) are the small-geometry render, the rest the standard mark`, async () => {
  for (const v of ['color', 'color-on-ink', 'black'])
    for (const px of MARK_SIZES) {
      const png = await fs.readFile(path.join(shared, `png/mark/${s}-mark-${v}-${px}.png`));
      assert.ok(png.equals(svgToPng(markSvg(v, { small: px < SMALL_BELOW }), { width: px })), `${v} ${px}`);
    }
});

test('PNG encoding: optimised PNGs decode to exactly the rendered pixels; opaque images drop the alpha channel', async (t) => {
  const svg = markSvg('color'), opaque = markSvg('color-on-ink');
  const rendered = svgToRgba(svg, { width: 128 }), decoded = pngToRgba(encodePng(rendered));
  assert.ok(Buffer.from(decoded.data).equals(Buffer.from(rendered.data)), 'lossless (premultiplied alpha round-trips)');
  assert.equal(pngColorType(encodePng(svgToRgba(opaque, { width: 64 }))), 2);
  assert.equal(pngColorType(encodePng(rendered)), 6);
  if (!OPTIMIZE_PNG) return t.skip('optimizePng: false (resvg encoder)');
  const big = await fs.readFile(path.join(shared, `png/mark/${s}-mark-color-1024.png`));
  assert.ok(big.equals(encodePng(svgToRgba(svg, { width: 1024 }))), 'kit PNGs are encodePng output');
});

test('optional mascot poses and style samples are written at their configured sizes', async (t) => {
  if (!BRAND.mascot && !BRAND.styles) return t.skip('no mascot or styles');
  for (const pose of MASCOT) for (const px of BRAND.mascot.sizes) {
    const png = await fs.readFile(path.join(shared, mascotFile(pose, px)));
    assert.deepEqual(pngSize(png), { width: px, height: px }, `${pose} ${px}`);
    assert.equal(pngColorType(png), 6, `${pose} ${px}: transparent (RGBA)`);
  }
  assert.equal(files.filter((f) => f.startsWith('mascot/')).length, MASCOT.length * (BRAND.mascot?.sizes.length ?? 0));
  for (const [id] of BRAND.styles?.items ?? []) assert.equal(pngSize(await fs.readFile(path.join(shared, styleFile(id)))).width, BRAND.styles.width, id);
  assert.equal(files.filter((f) => f.startsWith('styles/')).length, BRAND.styles?.items.length ?? 0);
});

test('size budget: warnings only for a PDF or zip over budget', async () => {
  const tmp = await tmpDir();
  await fs.writeFile(path.join(tmp, KIT.zip), Buffer.alloc(3 * 2 ** 20));
  assert.deepEqual(sizeWarnings(tmp, { pdfMB: 1, zipMB: 4 }), []);
  const w = sizeWarnings(tmp, { pdfMB: 1, zipMB: 2 });
  assert.equal(w.length, 1);
  assert.match(w[0], new RegExp(`${KIT.zip.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')} is 3\\.0 MB`));
});

test('build includes icons, social images and the e-mail signature', () => {
  assert.equal(files.filter((f) => f.startsWith('icons/') && !f.startsWith('icons/app/')).length, 10);
  assert.equal(files.filter((f) => f.startsWith('icons/app/')).length, BRAND.surfaces?.mobile ? 9 : 0);
  assert.equal(files.filter((f) => f.startsWith('social/')).length, 13);
  assert.deepEqual(files.filter((f) => f.startsWith('email/')), [`email/${KIT.emailLogo}`, `email/${KIT.emailMark}`, 'email/signature.html'].sort());
});

test('no generated svg contains NaN or invalid tokens', async () => {
  for (const f of files.filter((f) => f.endsWith('.svg'))) {
    const svg = await fs.readFile(path.join(shared, f), 'utf8');
    assert.doesNotMatch(svg, /NaN|undefined|Infinity/, f);
  }
});

test('rebuild removes stale output but keeps README and fonts', async () => {
  const tmp = await tmpDir();
  await build(tmp);
  await fs.writeFile(path.join(tmp, 'svg/mark/stale.svg'), '<svg/>');
  await fs.writeFile(path.join(tmp, 'README.md'), 'keep');
  await fs.mkdir(path.join(tmp, 'fonts'), { recursive: true });
  await fs.writeFile(path.join(tmp, 'fonts/x.ttf'), 'keep');
  await build(tmp);
  await assert.rejects(fs.access(path.join(tmp, 'svg/mark/stale.svg')));
  assert.equal(await fs.readFile(path.join(tmp, 'README.md'), 'utf8'), 'keep');
  assert.equal(await fs.readFile(path.join(tmp, 'fonts/x.ttf'), 'utf8'), 'keep');
  const listed = execFileSync('zipinfo', ['-1', path.join(tmp, KIT.zip)], { encoding: 'utf8' });
  assert.doesNotMatch(listed, /stale\.svg/);
});

test('a failing generator leaves the existing kit untouched', async () => {
  const tmp = await tmpDir();
  await build(tmp);
  await assert.rejects(build(tmp, { generate: async () => { throw new Error('boom'); } }), /boom/);
  await fs.access(path.join(tmp, `svg/mark/${s}-mark-color.svg`));
  await fs.access(path.join(tmp, KIT.zip));
});

test('build with { pdf: true } prints an A4 portrait PDF into the kit and the zip', async (t) => {
  const { findChrome } = await import('../lib/pdf.mjs');
  if (!findChrome()) return t.skip('Chrome not installed (set CHROME_PATH)');
  const tmp = await tmpDir();
  const out = await build(tmp, { pdf: true });
  assert.ok(out.includes(KIT.pdf));
  assert.deepEqual(sizeWarnings(tmp), [], 'PDF and zip within the size budget');
  const pdf = await fs.readFile(path.join(tmp, KIT.pdf));
  assert.equal(pdf.subarray(0, 4).toString(), '%PDF');
  const [, w, h] = pdf.toString('latin1').match(/\/MediaBox\s*\[\s*0 0 ([\d.]+) ([\d.]+)\s*\]/).map(Number);
  assert.ok(Math.abs(w - 595.3) < 2 && Math.abs(h - 842) < 2, `MediaBox ${w}×${h}`);
  const listed = execFileSync('zipinfo', ['-1', path.join(tmp, KIT.zip)], { encoding: 'utf8' });
  assert.equal(listed.split('\n').includes(KIT.pdf), ZIP_INCLUDES_PDF, `zip.includePdf: ${ZIP_INCLUDES_PDF}`);
});

test('build.mjs can be imported without running the CLI', () => {
  const out = execFileSync(process.execPath, ['--input-type=module', '-e',
    `import { build } from ${JSON.stringify(new URL('../build.mjs', import.meta.url).href)}; console.log(typeof build)`], { encoding: 'utf8' });
  assert.equal(out.trim(), 'function');
});

test('README clear-space numbers match the geometry', (t) => {
  if (needsReadme(t)) return;
  const pct = (v) => (EN ? `${Math.round(v)}%` : `%${Math.round(v)}`);
  assert.ok(readme.includes(EN ? `${X} units` : `${tr(X)} birim`), 'X in units');
  assert.ok(readme.includes(pct((X / markBBox(MARK).h) * 100)), 'X as % of the mark height');
  assert.ok(readme.includes(pct((X / MARK.grid) * 100)), 'X as % of the grid');
});

test('README documents constants, the site-root icons, the zip without scripts', (t) => {
  if (needsReadme(t)) return;
  assert.match(readme, /`(scripts\/)?brand\.config\.mjs`/, 'brand.config.mjs');
  for (const name of ['MARK', 'MARK_SMALL', 'LOGO', 'COLORS', 'ICON', 'SOCIAL', 'SLOGAN', 'LOGO_PAD', 'MARK_SIZES', 'LOCKUP_HEIGHTS'])
    assert.ok(readme.includes(`\`${name}\``), name);
  if (BRAND.endorsement) assert.ok(readme.includes('`BY`'), 'BY');
  if (BRAND.stacked) assert.ok(readme.includes('`STACKED`'), 'STACKED');
  if (BRAND.appIconArt === 'mascot') assert.ok(readme.includes('`MASCOT_ICON`') && readme.includes('`appIconArt`'), 'MASCOT_ICON, appIconArt');
  assert.ok(readme.includes(`${SMALL_BELOW} px`), 'small-mark threshold');
  assert.match(readme, EN ? /to the site root/ : /sitenin köküne/);
  assert.match(readme, EN ? /zip.{0,80}scripts\/.{0,40}(not included|leaves out)/s : /zip.{0,80}scripts\/.{0,40}(yer almaz|içermez)/s);
  assert.ok(readme.includes(EN ? `${Math.round(BRAND.logo.capRatio * 100)}%` : pctOf(BRAND.logo.capRatio * 100)), 'logo ratio');
});
