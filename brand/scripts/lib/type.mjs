// Font loading and text → SVG path conversion (all text in the kit is outlined).
import opentype from 'opentype.js';
import { readFile } from 'node:fs/promises';
import { BRAND } from '../brand.config.mjs';

const FONTS_DIR = new URL('../../fonts/', import.meta.url);

/** role → [family key, weight, file] (brand.config.mjs → fonts.roles; family keys and role names are free). */
export const FONT_ROLES = BRAND.fonts.roles;
/** family key → { name, use?, sample?, license } */
export const FAMILIES = BRAND.fonts.families;

/**
 * Which role sets each kind of text (brand.config.mjs → fonts.use). Outlined: wordmark, slogan (social images),
 * tagline (OG line under the slogan), domain (OG). Guide page only: heading, text, mono (optional; without it the
 * guide falls back to the system monospace). Missing entries fall back down this chain.
 */
export const FONT_USE = (() => {
  const u = { ...(BRAND.fonts.use ?? {}) };
  u.wordmark ??= BRAND.wordmark?.font; // older configs named the wordmark role in wordmark.font
  u.slogan ??= u.wordmark;
  u.tagline ??= u.slogan;
  u.heading ??= u.slogan;
  u.text ??= u.tagline;
  u.domain ??= u.mono ?? u.text;
  for (const [k, role] of Object.entries(u)) if (role && !FONT_ROLES[role]) throw new Error(`fonts.use.${k}: unknown font role "${role}"`);
  return u;
})();
/** Families whose fonts must carry every Turkish letter. A family left out (a logo-only display face) may set the wordmark only. */
export const TURKISH_FAMILIES = BRAND.fonts.turkish ?? Object.keys(FAMILIES);
/** Family display name and weight of a role. */
export const familyOf = (role) => FAMILIES[FONT_ROLES[role][0]].name;
export const weightOf = (role) => FONT_ROLES[role][1];

export const WORDMARK = { text: BRAND.name, tracking: BRAND.wordmark.tracking, font: FONT_USE.wordmark };
/**
 * The wordmark as runs of [text, font role] (brand.config.mjs → wordmark.runs, e.g. a light and a bold half).
 * Without runs the whole name is one run in fonts.use.wordmark. Not enumerable, so WORDMARK keeps its shape.
 */
Object.defineProperty(WORDMARK, 'runs', { value: BRAND.wordmark.runs ?? [[BRAND.name, FONT_USE.wordmark]] });
if (WORDMARK.runs.map(([t]) => t).join('') !== BRAND.name) throw new Error('wordmark.runs must spell the name exactly');
for (const [, r] of WORDMARK.runs) if (!FONT_ROLES[r]) throw new Error(`wordmark.runs: unknown font role "${r}"`);

async function load(file) {
  let buf;
  try {
    buf = await readFile(new URL(file, FONTS_DIR));
  } catch (e) {
    if (e.code === 'ENOENT') throw new Error(`font ${file} missing in fonts/ — run "npm run fonts" first`);
    throw e;
  }
  return opentype.parse(buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength));
}

let cache;
/** role → opentype.js font, for every role in brand.config.mjs → fonts.roles. */
export function loadFonts() {
  cache ??= Promise.all(Object.entries(FONT_ROLES).map(async ([role, [, , file]]) => [role, await load(file)]))
    .then(Object.fromEntries);
  return cache;
}

/**
 * Serialises opentype path commands ourselves: opentype.js 2.0.0's toPathData() emits "NaN" for values
 * such as 678.0000000000001, which makes renderers drop the rest of the path.
 */
const num = (v) => {
  if (!Number.isFinite(v)) throw new Error(`non-finite path coordinate: ${v}`);
  return String(+v.toFixed(2));
};
function pathData(commands) {
  return commands.map((c) => {
    switch (c.type) {
      case 'M': case 'L': return `${c.type}${num(c.x)} ${num(c.y)}`;
      case 'Q': return `Q${num(c.x1)} ${num(c.y1)} ${num(c.x)} ${num(c.y)}`;
      case 'C': return `C${num(c.x1)} ${num(c.y1)} ${num(c.x2)} ${num(c.y2)} ${num(c.x)} ${num(c.y)}`;
      case 'Z': return 'Z';
      default: throw new Error(`unknown path command ${c.type}`);
    }
  }).join('');
}

/**
 * One glyph per character straight from the cmap, without GSUB shaping. Logo and slogan text must not get
 * ligatures anyway, and opentype.js 2.0.0's stringToGlyphs() throws on some fonts' GSUB tables (Inter's ccmp:
 * "lookupType: 6 - substFormat: 2 is not yet supported"). Kerning is still applied (getKerningValue).
 * A missing glyph fails the build instead of drawing .notdef boxes.
 */
function toGlyphs(font, text) {
  return [...text].map((c) => {
    const g = font.charToGlyph(c);
    if (!g || g.index === 0) throw new Error(`${font.names?.fullName?.en ?? 'font'} has no glyph for "${c}" (U+${c.codePointAt(0).toString(16).toUpperCase().padStart(4, '0')})`);
    return g;
  });
}

/**
 * Outlines `text` with kerning and tracking (em). `y` is the baseline.
 * `width` is the advance width without the trailing tracking.
 */
export function textPath(font, text, { size, tracking = 0, x = 0, y = 0 }) {
  const scale = size / font.unitsPerEm;
  const glyphs = toGlyphs(font, text);
  let cursor = x;
  let d = '';
  const bbox = { x1: Infinity, y1: Infinity, x2: -Infinity, y2: -Infinity };
  glyphs.forEach((g, i) => {
    const p = g.getPath(cursor, y, size);
    d += pathData(p.commands);
    const b = p.getBoundingBox();
    if (b.x2 > b.x1) Object.assign(bbox, {
      x1: Math.min(bbox.x1, b.x1), y1: Math.min(bbox.y1, b.y1), x2: Math.max(bbox.x2, b.x2), y2: Math.max(bbox.y2, b.y2),
    });
    const next = glyphs[i + 1];
    cursor += g.advanceWidth * scale;
    if (next) cursor += font.getKerningValue(g, next) * scale + tracking * size;
  });
  return {
    d,
    width: cursor - x,
    ascent: font.ascender * scale,
    capHeight: font.tables.os2.sCapHeight * scale,
    bbox, // ink bounds, y down
  };
}

/**
 * Outlines the wordmark runs one after another (each run in its own font, kerning inside a run, tracking between
 * every pair of letters, also across runs). Same result shape as textPath(); capHeight and ascent of the last run.
 */
export function wordmarkPath(fonts, { size, tracking = 0, x = 0, y = 0 }) {
  let cursor = x, d = '', last;
  const bbox = { x1: Infinity, y1: Infinity, x2: -Infinity, y2: -Infinity };
  WORDMARK.runs.forEach(([text, role], i) => {
    if (i) cursor += tracking * size;
    last = textPath(fonts[role], text, { size, tracking, x: cursor, y });
    d += last.d;
    bbox.x1 = Math.min(bbox.x1, last.bbox.x1); bbox.y1 = Math.min(bbox.y1, last.bbox.y1);
    bbox.x2 = Math.max(bbox.x2, last.bbox.x2); bbox.y2 = Math.max(bbox.y2, last.bbox.y2);
    cursor += last.width;
  });
  return { d, width: cursor - x, ascent: last.ascent, capHeight: last.capHeight, bbox };
}
