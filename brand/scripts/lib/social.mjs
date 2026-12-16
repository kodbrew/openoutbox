// Open Graph images and X / LinkedIn covers in TR and EN. All text is outlined.
//
// House layout: ink ground, colour-on-dark logo, the slogan in one line with the accent run in the accent colour.
// Options (brand.config.mjs → social), all optional:
//   accentStyle 'highlight' — the accent run sits on an accent-coloured pill in ink (instead of accent-coloured text)
//   lines 2                 — OG and X set the slogan on two lines, broken after the first ", " of the lead
//   art 'mascot' | 'mark'   — hero art on the right of OG and X (the text column moves left); mascotPose picks the pose
//   glow <palette key>      — a soft radial glow of that colour behind the hero art
//   domainColor <key>       — colour of the OG domain line (default muted) · tracking (em, default −0.025)
// BRAND.tagline { tr, en } adds a line under the OG slogan.
import { BRAND } from '../brand.config.mjs';
import { COLORS, DARK } from './palette.mjs';
import { n } from './frame.mjs';
import { textPath, FONT_USE } from './type.mjs';
import { logoSvg } from './lockups.mjs';
import { MARK, markGroup } from './mark.mjs';
import { svgToPng, pngDataUri } from './raster.mjs';
import { mascotPng, mascotSizeFor, figureBounds } from './mascot.mjs';
import { mascotFile } from './names.mjs';

// safe: where content may go — X hides the bottom-left under the avatar, LinkedIn the left under the page logo.
export const SOCIAL = {
  og: { w: 1200, h: 630, safe: { x: 80, y: 64, w: 1040, h: 502 } },
  x: { w: 1500, h: 500, safe: { x: 400, y: 80, w: 1020, h: 340 } },
  linkedin: { w: 1128, h: 191, safe: { x: 300, y: 28, w: 788, h: 135 } },
};

// [lead, accent, tail] per language (brand.config.mjs → slogan)
export const SLOGAN = BRAND.slogan;
export const LANGS = ['tr', 'en'];
export const KINDS = ['og', 'x', 'linkedin'];

const OPT = BRAND.social ?? {};
/** The kit's social style, resolved from brand.config.mjs → social. */
export const STYLE = {
  tracking: OPT.tracking ?? -0.025,
  lines: OPT.lines ?? 1,
  accent: OPT.accentStyle ?? 'color',
  art: OPT.art ?? null,
  domainColor: OPT.domainColor ?? 'muted',
  glow: OPT.glow ?? null,
  mascotPose: OPT.mascotPose ?? BRAND.mascot?.poses[0][0],
};
if (![1, 2].includes(STYLE.lines)) throw new Error('social.lines must be 1 or 2');
if (!['color', 'highlight'].includes(STYLE.accent)) throw new Error("social.accentStyle must be 'color' or 'highlight'");
if (![null, 'mascot', 'mark'].includes(STYLE.art)) throw new Error("social.art must be 'mascot', 'mark' or left out");
if (STYLE.art === 'mascot' && !BRAND.mascot) throw new Error("social.art 'mascot' needs BRAND.mascot");
for (const k of ['domainColor', 'glow']) if (STYLE[k] && !COLORS[STYLE[k]]) throw new Error(`social.${k}: unknown palette key ${STYLE[k]}`);

const TRACKING = STYLE.tracking;
const HL = STYLE.accent === 'highlight' ? { padX: 0.16, top: 0.1, bottom: 0.2, radius: 0.2 } : null; // em of the slogan size
// Canvas px per kind. max: largest slogan size · baseline: baseline of the (last) slogan line · lineGap: line step ÷
// size · logoH / logoTop: logo height and top · tagline: OG tagline size · with hero art: colRight = right edge of the
// text column, art = the box the art's figure is fitted into (centred).
export const LAYOUT = STYLE.art ? {
  og: { max: 92, baseline: 372, lineGap: 1.08, logoH: 60, tagline: 30, colRight: 740, art: { x1: 770, y1: 92, x2: 1110, y2: 544 } },
  x: { max: 66, baseline: 336, lineGap: 1.1, logoH: 56, logoTop: 104, colRight: 1130, art: { x1: 1160, y1: 95, x2: 1410, y2: 413 } },
  linkedin: { max: 34, logoH: 50 },
} : {
  og: { max: 96, baseline: 372, lineGap: 1.08, logoH: 60, tagline: 30 },
  x: { max: 64, baseline: 338, lineGap: 1.1, logoH: 76, logoTop: STYLE.lines > 1 ? 96 : 150 },
  linkedin: { max: 34, logoH: 50 },
};
const LOGO_GAP_LINKEDIN = 48;
const URL_SIZE = 26;

const sloganFont = (fonts) => fonts[FONT_USE.slogan];

/** The slogan as lines of [text, isAccent] runs (empty runs dropped). Two lines break the lead after its first ", ". */
export function sloganLines(lang, lines = 1) {
  const [lead, accent, tail] = SLOGAN[lang];
  const runs = [[lead, false], [accent, true], [tail, false]].filter(([t]) => t);
  if (lines === 1) return [runs];
  const i = lead.indexOf(', ');
  if (i < 0) throw new Error(`slogan.${lang}: no ", " in the lead to break the slogan on two lines (social.lines: 2)`);
  return [[[lead.slice(0, i + 1), false]], [[lead.slice(i + 2), false], [accent, true], [tail, false]].filter(([t]) => t)];
}

let ascCache;
/** Ascender height of the slogan font (top of "dl"), in em: the highlight's top follows it. */
const ascender = (fonts) => (ascCache ??= -textPath(sloganFont(fonts), 'dl', { size: 100 }).bbox.y1 / 100);

/** Advance width of a line: run widths plus tracking between runs (the reference kit's measure), plus highlight pads. */
function lineWidth(fonts, runs, size) {
  const r = lineRuns(fonts, runs, size, 0, 0).runs;
  let w = r.reduce((s, t) => s + t.width, 0) + (r.length - 1) * TRACKING * size;
  if (HL) runs.forEach(([, accent], i) => { if (accent || runs[i - 1]?.[1]) w += HL.padX * size; if (accent && i === runs.length - 1) w += HL.padX * size; });
  return w;
}

/** Outlines one line of runs from x on baseline y: outlined runs and highlight boxes. */
function lineRuns(fonts, runs, size, x, y) {
  let cursor = x;
  const out = [], marks = [];
  runs.forEach(([text, accent], i) => {
    // the highlight's pad sits outside the word's own spacing, so neighbouring words never touch the pill
    if (HL && (accent || runs[i - 1]?.[1])) cursor += HL.padX * size;
    const t = textPath(sloganFont(fonts), text, { size, tracking: TRACKING, x: cursor, y });
    out.push({ ...t, accent });
    if (HL && accent) marks.push({ x1: t.bbox.x1 - HL.padX * size, x2: t.bbox.x2 + HL.padX * size, y1: y - (ascender(fonts) + HL.top) * size, y2: y + HL.bottom * size });
    cursor += t.width + TRACKING * size;
  });
  return { runs: out, marks };
}

function logoSize(fonts, kind) {
  const [, , vw, vh] = logoSvg(fonts, 'color-on-dark').match(/viewBox="([^"]+)"/)[1].split(' ').map(Number);
  return { h: LAYOUT[kind].logoH, w: (LAYOUT[kind].logoH * vw) / vh };
}

export function logoLayout(fonts, kind) {
  const { safe } = SOCIAL[kind], L = LAYOUT[kind];
  const { w, h } = logoSize(fonts, kind);
  if (kind === 'og') return { x: safe.x, y: safe.y, w, h };
  if (kind === 'x') return { x: STYLE.art ? safe.x + 20 : safe.x + (safe.w - w) / 2, y: L.logoTop, w, h };
  return { x: safe.x, y: safe.y + (safe.h - h) / 2, w, h };
}

/** Left edge and available width of the slogan column. */
function column(fonts, kind) {
  const { safe } = SOCIAL[kind], L = LAYOUT[kind];
  if (kind === 'linkedin') {
    const logo = logoSize(fonts, kind);
    return { left: safe.x + logo.w + LOGO_GAP_LINKEDIN, avail: safe.w - logo.w - LOGO_GAP_LINKEDIN };
  }
  if (L.colRight) { const left = logoLayout(fonts, kind).x; return { left, avail: L.colRight - left }; }
  return { left: safe.x, avail: safe.w };
}

/** Slogan layout: size, lines (outlined runs, highlight boxes, x, width, baseline) and the overall extent. */
export function sloganLayout(fonts, lang, kind) {
  const { safe } = SOCIAL[kind], L = LAYOUT[kind];
  const lines = sloganLines(lang, kind === 'linkedin' ? 1 : STYLE.lines), col = column(fonts, kind);
  const size = Math.min(L.max, (col.avail / Math.max(...lines.map((r) => lineWidth(fonts, r, 100)))) * 100);
  const laid = lines.map((r, i) => {
    const width = lineWidth(fonts, r, size);
    let x, y;
    if (kind === 'linkedin') { x = safe.x + safe.w - width; y = safe.y + safe.h / 2 + size * 0.35; }
    else {
      x = kind === 'x' && !STYLE.art ? safe.x + (safe.w - width) / 2 : col.left;
      y = L.baseline - (lines.length - 1 - i) * L.lineGap * size;
    }
    return { ...lineRuns(fonts, r, size, x, y), x, width, y };
  });
  const ys = laid.flatMap((l) => [...l.runs.flatMap((t) => [t.bbox.y1, t.bbox.y2]), ...l.marks.flatMap((m) => [m.y1, m.y2])]);
  const x = Math.min(...laid.map((l) => l.x)), right = Math.max(...laid.map((l) => l.x + l.width));
  return { size, lines: laid, x, width: right - x, right, y: laid.at(-1).y, top: Math.min(...ys), bottom: Math.max(...ys) };
}

/** The tagline under the OG slogan (BRAND.tagline), shrunk to the text column if needed. */
export function taglineLayout(fonts, lang) {
  if (!BRAND.tagline) return null;
  const L = LAYOUT.og, S = sloganLayout(fonts, lang, 'og'), col = column(fonts, 'og');
  const font = fonts[FONT_USE.tagline], text = BRAND.tagline[lang];
  const size = Math.min(L.tagline, (col.avail / textPath(font, text, { size: 100 }).width) * 100);
  const t = textPath(font, text, { size, x: col.left, y: S.bottom + 22 + size * 0.8 });
  return { ...t, size, right: t.bbox.x2, top: t.bbox.y1, bottom: t.bbox.y2 };
}

/** The domain line at the bottom-left of the OG safe area. */
export function urlLayout(fonts) {
  const { safe } = SOCIAL.og;
  const t = textPath(fonts[FONT_USE.domain], BRAND.site.domain, { size: URL_SIZE, x: safe.x, y: safe.y + safe.h });
  return { ...t, x: safe.x, right: t.bbox.x2, top: t.bbox.y1, bottom: t.bbox.y2 };
}

/** Hero art fitted into LAYOUT[kind].art: its figure bounds (`fig`) and how to place it. null without art. */
export function artLayout(kind) {
  const box = LAYOUT[kind].art;
  if (!box || !STYLE.art) return null;
  const bw = box.x2 - box.x1, bh = box.y2 - box.y1, cx = (box.x1 + box.x2) / 2, cy = (box.y1 + box.y2) / 2;
  if (STYLE.art === 'mascot') {
    const fb = figureBounds(STYLE.mascotPose), side = Math.min(bh / fb.h, bw / fb.w);
    const x = cx - (fb.x + fb.w / 2) * side, y = cy - (fb.y + fb.h / 2) * side;
    return { kind: 'mascot', pose: STYLE.mascotPose, side, x, y, fig: { x1: x + fb.x * side, y1: y + fb.y * side, x2: x + (fb.x + fb.w) * side, y2: y + (fb.y + fb.h) * side } };
  }
  const b = MARK.bbox, s = Math.min(bh / b.h, bw / b.w);
  return { kind: 'mark', s, x: cx - (b.x + b.w / 2) * s, y: cy - (b.y + b.h / 2) * s, fig: { x1: cx - (b.w * s) / 2, y1: cy - (b.h * s) / 2, x2: cx + (b.w * s) / 2, y2: cy + (b.h * s) / 2 } };
}

function artSvg(A, href) {
  const f = A.fig, cx = n((f.x1 + f.x2) / 2), cy = n((f.y1 + f.y2) / 2), r = n(0.8 * Math.max(f.x2 - f.x1, f.y2 - f.y1));
  const glow = STYLE.glow ? `<defs><radialGradient id="glow" cx="${cx}" cy="${cy}" r="${r}" gradientUnits="userSpaceOnUse"><stop offset="0" stop-color="${COLORS[STYLE.glow]}"/><stop offset="1" stop-color="${COLORS.ink}" stop-opacity="0"/></radialGradient></defs>` +
    `<circle cx="${cx}" cy="${cy}" r="${r}" fill="url(#glow)"/>` : '';
  if (A.kind === 'mark') return `${glow}<g transform="translate(${n(A.x)} ${n(A.y)}) scale(${n(A.s)})">${markGroup(MARK, 'color-on-dark')}</g>`;
  return `${glow}<image x="${n(A.x)}" y="${n(A.y)}" width="${n(A.side)}" height="${n(A.side)}" href="${href ?? pngDataUri(mascotPng(A.pose, mascotSizeFor(A.side)))}"/>`;
}

function placeLogo(fonts, kind) {
  const { x, y, w, h } = logoLayout(fonts, kind);
  return logoSvg(fonts, 'color-on-dark').replace('<svg ', `<svg x="${n(x)}" y="${n(y)}" width="${n(w)}" height="${n(h)}" `);
}

/** `href`: how a mascot image is referenced (default: embedded data URI, for rendering). */
export function socialSvg(fonts, lang, kind, { href } = {}) {
  const { w, h } = SOCIAL[kind];
  const S = sloganLayout(fonts, lang, kind), A = artLayout(kind);
  const parts = [`<rect width="${w}" height="${h}" fill="${COLORS.ink}"/>`];
  if (A) parts.push(artSvg(A, href));
  parts.push(placeLogo(fonts, kind));
  if (kind === 'og') {
    parts.push(`<path d="${urlLayout(fonts).d}" fill="${COLORS[STYLE.domainColor]}"/>`);
    if (BRAND.tagline) parts.push(`<path d="${taglineLayout(fonts, lang).d}" fill="${DARK.body}" fill-opacity="0.82"/>`);
  }
  for (const l of S.lines) {
    for (const m of l.marks) parts.push(`<rect x="${n(m.x1)}" y="${n(m.y1)}" width="${n(m.x2 - m.x1)}" height="${n(m.y2 - m.y1)}" rx="${n(HL.radius * S.size)}" fill="${DARK.accent}"/>`);
    for (const r of l.runs) parts.push(`<path d="${r.d}" fill="${r.accent ? (HL ? COLORS.ink : DARK.accent) : DARK.body}"/>`);
  }
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" fill="none"><title>${BRAND.name}</title>${parts.join('')}</svg>`;
}

export const SOCIAL_NAMES = { og: 'og', x: 'x-header', linkedin: 'linkedin-cover' };

export function buildSocial(fonts) {
  const out = [];
  for (const kind of KINDS)
    for (const lang of LANGS) {
      const A = artLayout(kind), mascot = A?.kind === 'mascot';
      // the SVG source links the mascot PNG in the kit (../mascot/…); the PNG is rendered with it embedded
      const svg = socialSvg(fonts, lang, kind, mascot ? { href: `../${mascotFile(A.pose, mascotSizeFor(A.side))}` } : {});
      const png = svgToPng(mascot ? socialSvg(fonts, lang, kind) : svg);
      out.push({ path: `social/${SOCIAL_NAMES[kind]}-${lang}.svg`, data: svg }, { path: `social/${SOCIAL_NAMES[kind]}-${lang}.png`, data: png });
      if (kind === 'og' && lang === LANGS[0]) out.push({ path: 'social/og-default.png', data: png }); // default language
    }
  return out;
}
