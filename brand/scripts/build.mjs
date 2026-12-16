// Builds the whole kit into an output directory (default: the folder above scripts/). Generated files are never
// edited by hand: change brand.config.mjs or a constant, then run `npm run build`.
import fs from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { execFileSync } from 'node:child_process';
import { existsSync, statSync } from 'node:fs';
import { BRAND } from './brand.config.mjs';
import { VARIANT_NAMES, assertContrast } from './lib/palette.mjs';
import { markSvg, SMALL_BELOW } from './lib/mark.mjs';
import { loadFonts } from './lib/type.mjs';
import { wordmarkSvg, logoSvg, stackedSvg, endorsementSvg } from './lib/lockups.mjs';
import { svgToPng } from './lib/raster.mjs';
import { buildIcons, buildAppIcons } from './lib/icons.mjs';
import { buildSocial } from './lib/social.mjs';
import { buildEmail } from './lib/email.mjs';
import { buildMascot, buildStyles } from './lib/mascot.mjs';
import { previewHtml } from './lib/preview.mjs';
import { MARK_SIZES, LOCKUP_HEIGHTS } from './lib/sizes.mjs';
import { KIT, LOCKUPS } from './lib/names.mjs';
import { findChrome, printPdf } from './lib/pdf.mjs';

const ZIP = KIT.zip;
const PDF = KIT.pdf;
// Optional product folders exist only when configured, so a build never deletes a hand-made folder of that name.
const EXTRA = [...(BRAND.mascot ? ['mascot'] : []), ...(BRAND.styles ? ['styles'] : [])];
/** Whether the zip carries the PDF too (brand.config.mjs → zip.includePdf, default true). */
export const ZIP_INCLUDES_PDF = BRAND.zip?.includePdf ?? true;
const ZIP_CONTENTS = ['README.md', 'preview.html', ...(ZIP_INCLUDES_PDF ? [PDF] : []), 'svg', 'png', 'icons', 'social', 'email', ...EXTRA, 'fonts'];
/** Size budget in MB (brand.config.mjs → budget). Over budget the build warns; it never fails. */
export const BUDGET = { pdfMB: 8, zipMB: 25, ...BRAND.budget };

// The only paths a build may delete. README.md, fonts/ and scripts/ are never touched.
export const GENERATED = ['svg', 'png', 'icons', 'social', 'email', ...EXTRA, 'preview.html', PDF, ZIP];

async function clean(outDir) {
  for (const rel of GENERATED) {
    const target = path.resolve(outDir, rel);
    if (path.relative(outDir, target).startsWith('..')) throw new Error(`refusing to delete outside ${outDir}: ${target}`);
    await fs.rm(target, { recursive: true, force: true });
  }
}

const LOCKUP_FN = { 'logo': logoSvg, 'logo-stacked': stackedSvg, 'wordmark': wordmarkSvg, 'endorsement': endorsementSvg };

function svgAndPng(fonts) {
  const out = [];
  for (const v of VARIANT_NAMES) {
    const mark = markSvg(v), small = markSvg(v, { small: true });
    out.push({ path: `svg/mark/${KIT.file('mark', v)}.svg`, data: mark });
    out.push({ path: `svg/mark-small/${KIT.file('mark-small', v)}.svg`, data: small });
    for (const px of MARK_SIZES)
      out.push({ path: `png/mark/${KIT.file('mark', v)}-${px}.png`, data: svgToPng(px < SMALL_BELOW ? small : mark, { width: px }) });
    for (const name of LOCKUPS) {
      const svg = LOCKUP_FN[name](fonts, v);
      out.push({ path: `svg/${name}/${KIT.file(name, v)}.svg`, data: svg });
      for (const h of LOCKUP_HEIGHTS) out.push({ path: `png/${name}/${KIT.file(name, v)}-h${h}.png`, data: svgToPng(svg, { height: h }) });
    }
  }
  return out;
}

async function write(outDir, entries) {
  for (const { path: rel, data } of entries) {
    const file = path.join(outDir, rel);
    await fs.mkdir(path.dirname(file), { recursive: true });
    await fs.writeFile(file, data);
  }
  return entries.map((e) => e.path);
}

/** Every generated entry ({ path, data }), computed in memory. */
export async function generateEntries() {
  assertContrast();
  const fonts = await loadFonts();
  const entries = [...svgAndPng(fonts), ...buildIcons(), ...(BRAND.surfaces?.mobile ? buildAppIcons() : []), ...buildSocial(fonts), ...buildEmail(fonts),
    ...buildMascot(), ...buildStyles()];
  entries.push({ path: 'preview.html', data: previewHtml(entries.map((e) => e.path)) });
  return entries;
}

/** Warnings for a PDF or zip over BUDGET (MB). */
export function sizeWarnings(outDir, budget = BUDGET) {
  const mb = (f) => (existsSync(path.join(outDir, f)) ? statSync(path.join(outDir, f)).size / 2 ** 20 : 0);
  return [[PDF, budget.pdfMB], [ZIP, budget.zipMB]].filter(([f, max]) => mb(f) > max)
    .map(([f, max]) => `${f} is ${mb(f).toFixed(1)} MB (budget ${max} MB): check for large images in preview.html and the zip contents`);
}

export async function build(outDir, { generate = generateEntries, pdf = false } = {}) {
  outDir = path.resolve(outDir);
  // Generate first: if anything throws, the existing kit on disk is left untouched.
  const entries = await generate();
  await clean(outDir);
  const files = await write(outDir, entries);
  if (pdf) {
    // The PDF is preview.html printed by Chrome (A4 portrait, full bleed). Without Chrome the build still succeeds.
    if (findChrome()) {
      printPdf(path.join(outDir, 'preview.html'), path.join(outDir, PDF));
      files.push(PDF);
    } else console.warn(`⚠ Chrome/Chromium not found (set CHROME_PATH) — skipping ${PDF}`);
  }
  const present = ZIP_CONTENTS.filter((p) => existsSync(path.join(outDir, p)));
  execFileSync('zip', ['-r', '-X', '-q', ZIP, ...present, '-x', '*.DS_Store'], { cwd: outDir });
  files.push(ZIP);
  return files.sort();
}

if (import.meta.main) {
  const outDir = fileURLToPath(new URL('../', import.meta.url));
  const files = await build(outDir, { pdf: true });
  const counts = {};
  for (const f of files) {
    const key = f.split('/').slice(0, 2).join('/').replace(/\.[a-z]+$/, '');
    counts[key] = (counts[key] ?? 0) + 1;
  }
  console.table(counts);
  console.log(`${files.length} files → ${outDir}`);
  for (const w of sizeWarnings(outDir)) console.warn(`⚠ ${w}`);
}
