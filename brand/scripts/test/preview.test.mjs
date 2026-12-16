import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { execFileSync } from 'node:child_process';
import { BRAND } from '../brand.config.mjs';
import { build } from '../build.mjs';
import { KIT, ELEMENTS, mascotFile, styleFile } from '../lib/names.mjs';
import { LOGO } from '../lib/lockups.mjs';
import { MARK, X, SMALL_BELOW } from '../lib/mark.mjs';
import { TYPE_SCALE, scaleSpec } from '../lib/guide/type.mjs';
import { TOC } from '../lib/guide/brand.mjs';
import { pctOf, tr } from '../lib/guide/html.mjs';

const tmp = await fs.mkdtemp(path.join(os.tmpdir(), `${KIT.slug}-kit-`));
await fs.writeFile(path.join(tmp, 'README.md'), '# test');
const files = await build(tmp);
const html = await fs.readFile(path.join(tmp, 'preview.html'), 'utf8');
const KIT_ROOT = path.join(path.dirname(new URL(import.meta.url).pathname), '../../');

test('preview links only to files that exist', async () => {
  const refs = [...html.matchAll(/(?:src|href)="([^"#:]+)"/g)].map((m) => m[1]);
  assert.ok(refs.length > 250, `only ${refs.length} refs`);
  for (const r of refs) assert.ok(files.includes(r) || r.startsWith('fonts/') || r === 'README.md', `broken: ${r}`);
  for (const r of refs.filter((r) => r.startsWith('fonts/'))) await fs.access(path.join(KIT_ROOT, r));
});

test('preview shows every lockup in all 8 variants on light, dark and checker grounds', () => {
  for (const el of ELEMENTS) assert.equal((html.match(new RegExp(`class="bg light"><img src="svg/${el}/`, 'g')) ?? []).length, 8, el);
  assert.ok(html.includes('class="bg dark"') && html.includes('class="bg checker"'));
});

test('preview is self-contained', () => {
  assert.doesNotMatch(html, /(?:src|href)="https?:/);
  assert.doesNotMatch(html, /data:image/, 'no embedded images: the page links the kit files');
  assert.ok(html.includes(`<title>${BRAND.guide.title}</title>`));
});

test('zip contains exactly the kit (no scripts, no node_modules)', () => {
  const listed = execFileSync('zipinfo', ['-1', path.join(tmp, KIT.zip)], { encoding: 'utf8' })
    .split('\n').filter((l) => l && !l.endsWith('/'));
  assert.ok(!listed.some((l) => l.startsWith('scripts/') || l.includes('node_modules') || l.endsWith('.DS_Store')));
  for (const f of files.filter((f) => f !== KIT.zip)) assert.ok(listed.includes(f), `missing in zip: ${f}`);
  assert.ok(listed.includes('README.md'));
});

test('preview prints full-bleed A4 portrait, one section per page', () => {
  assert.match(html, /@page\s*\{\s*size:\s*A4 portrait;\s*margin:\s*0;\s*\}/);
  assert.match(html, /print-color-adjust:\s*exact/);
  assert.match(html, /\.kind\s*\{[^}]*break-before:\s*page/);
});

test('preview palette lists every colour and numbers use Turkish formatting', () => {
  for (const r of Object.keys(BRAND.palette))
    assert.ok(html.includes(`<strong>${BRAND.palette[r].name}</strong><code>${BRAND.palette[r].hex}</code>`), r);
  assert.doesNotMatch(html, /\d%[’']/);
  assert.ok(html.includes(pctOf(LOGO.capRatio * 100)), 'logo ratio as a Turkish percentage');
  assert.ok(html.includes(`${tr(X)} birim`), 'X with a decimal comma');
});

// House sections plus the optional product sections, in page order.
const GUIDE_IDS = ['marka', 'renk', 'tipografi', 'logo', 'logo-kurallari', 'yanlis-kullanim', ...(BRAND.mascot ? ['maskot'] : []),
  ...(BRAND.styles ? ['stiller'] : []), 'ikonlar', 'sosyal', 'uygulamalar', 'dosyalar'];

test('guide has a table of contents linking to every guide section, in page order', () => {
  assert.deepEqual(TOC.map(([id]) => id), GUIDE_IDS);
  const at = GUIDE_IDS.map((id) => html.indexOf(`id="${id}"`));
  assert.deepEqual([...at].sort((a, b) => a - b), at, 'sections appear in TOC order');
  for (const id of GUIDE_IDS) {
    assert.match(html, new RegExp(`id="${id}"`), `section #${id}`);
    assert.match(html, new RegExp(`href="#${id}"`), `toc link #${id}`);
  }
});

test('typography section shows every family, Turkish characters and every type-scale step', () => {
  const sec = html.slice(html.indexOf('id="tipografi"'), html.indexOf('id="logo"'));
  for (const s of [...Object.values(BRAND.fonts.families).map((f) => f.name), 'ÇĞİÖŞÜ', 'çğıöşü']) assert.ok(sec.includes(s), s);
  for (const s of TYPE_SCALE) assert.ok(sec.includes(scaleSpec(s)), s.name);
  for (const k of Object.keys(BRAND.fonts.families).filter((k) => !(BRAND.fonts.turkish ?? [k]).includes(k)))
    assert.ok(sec.includes(`${BRAND.fonts.families[k].name} Türkçe harflerin hepsini içermez`), `${k}: logo-only note`);
});

test('logo rules show construction, clear space, minimum sizes and misuse examples', () => {
  const sec = html.slice(html.indexOf('id="logo-kurallari"'));
  assert.ok(sec.includes(`Izgara ${MARK.grid}×${MARK.grid} birim`));
  assert.ok(sec.includes('Koruma alanı şeması'));
  assert.ok(sec.includes(`≥ ${BRAND.minSizes.markPx} px`));
  assert.ok(sec.includes(`${SMALL_BELOW} px altında küçük simgeyi kullanın`), 'small-mark threshold from markSmall.below');
  if (BRAND.stacked) assert.ok(sec.includes(`Dikey logo ≥ ${BRAND.minSizes.stackedPx} px`), 'stacked minimum size');
  assert.ok((html.match(/class="misuse-item/g) ?? []).length >= 8);
});

test('mascot and style sections show every pose (all sizes linked) and every style sample', (t) => {
  if (!BRAND.mascot && !BRAND.styles) return t.skip('no mascot or styles');
  if (BRAND.mascot) {
    const sec = html.slice(html.indexOf('id="maskot"'), html.indexOf('id="ikonlar"'));
    for (const [pose] of BRAND.mascot.poses) for (const px of BRAND.mascot.sizes) assert.ok(sec.includes(`href="${mascotFile(pose, px)}"`), `${pose} ${px}`);
    for (const r of BRAND.mascot.rules ?? []) assert.ok(sec.includes(r.replace(/&/g, '&amp;').replace(/"/g, '&quot;')), r);
    // the page shows raster art from its smallest file only (keeps the page and the PDF light)
    const big = Math.max(...BRAND.mascot.sizes);
    if (big !== Math.min(...BRAND.mascot.sizes)) assert.doesNotMatch(html, new RegExp(`src="mascot/[^"]+-${big}\\.png"`));
  }
  if (BRAND.styles) {
    const st = html.slice(html.indexOf('id="stiller"'), html.indexOf('id="ikonlar"'));
    for (const [id, name] of BRAND.styles.items) assert.ok(st.includes(styleFile(id)) && st.includes(name), id);
  }
});

test('applications show business card, web header, product footer, social profile and e-mail', () => {
  for (const c of ['app-card', 'app-web', 'app-footer', 'app-social', 'app-mail']) assert.ok(html.includes(`class="app ${c}`), c);
});

test('voice section is marked as a draft until the team approves it', () => {
  const sec = html.slice(html.indexOf('id="marka"'), html.indexOf('id="renk"'));
  assert.equal(/Taslak/.test(sec), Boolean(BRAND.guide.essence.draft));
});

test('file guide lists every output folder with its file count', () => {
  const sec = html.slice(html.indexOf('id="dosyalar"'));
  for (const dir of ['svg', 'png', 'icons', 'social', 'email', ...(BRAND.mascot ? ['mascot'] : []), ...(BRAND.styles ? ['styles'] : [])]) {
    const count = files.filter((f) => f.startsWith(`${dir}/`)).length;
    assert.ok(sec.includes(`${dir}/</code>`) && sec.includes(`${count} dosya`), `${dir}: ${count}`);
  }
});
