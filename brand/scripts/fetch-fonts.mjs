// Downloads the static TTFs and OFL texts listed in brand.config.mjs (fonts.roles, fonts.families) into ../fonts.
// Google Fonts serves one full static TTF per weight to user agents without woff2 support.
import { writeFile, mkdir } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { BRAND } from './brand.config.mjs';

const FONTS_DIR = fileURLToPath(new URL('../fonts/', import.meta.url));
const UA = 'Mozilla/5.0 (X11; Linux x86_64) brand-kit';
const { families, roles } = BRAND.fonts;

// family name → weight → file
const FILES = {};
for (const [fam, weight, file] of Object.values(roles)) (FILES[families[fam].name] ??= {})[weight] = file;
const CSS_URL = 'https://fonts.googleapis.com/css2?' + Object.entries(FILES)
  .map(([name, w]) => `family=${name.replace(/ /g, '+')}:wght@${Object.keys(w).sort((a, b) => a - b).join(';')}`).join('&');
const LICENSES = Object.fromEntries(Object.values(families).map((f) => [f.license.file, f.license.url]));

async function get(url, as = 'buffer') {
  const res = await fetch(url, { headers: { 'User-Agent': UA } });
  if (!res.ok) throw new Error(`${res.status} ${url}`);
  return as === 'text' ? res.text() : Buffer.from(await res.arrayBuffer());
}

await mkdir(FONTS_DIR, { recursive: true });
const css = await get(CSS_URL, 'text');
const faces = [...css.matchAll(/font-family: '([^']+)';[\s\S]*?font-weight: (\d+);[\s\S]*?url\(([^)]+\.ttf)\)/g)];
if (/unicode-range/.test(css)) throw new Error('Google returned subsetted CSS; fetch static TTFs from upstream instead.');

let written = 0;
for (const [, family, weight, url] of faces) {
  const name = FILES[family]?.[weight];
  if (!name) continue;
  await writeFile(path.join(FONTS_DIR, name), await get(url));
  written++;
}
const expected = Object.values(FILES).reduce((n, w) => n + Object.keys(w).length, 0);
if (written !== expected) throw new Error(`expected ${expected} fonts, wrote ${written} (check family names and weights in brand.config.mjs)`);
for (const [name, url] of Object.entries(LICENSES)) await writeFile(path.join(FONTS_DIR, name), await get(url));
console.log(`fonts: ${written} TTF + ${Object.keys(LICENSES).length} licences → ${FONTS_DIR}`);
