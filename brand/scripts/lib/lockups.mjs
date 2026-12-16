// Wordmark, horizontal logo, optional stacked logo and the "by <name>" endorsement, all in the mark's grid units.
import { COLORS, VARIANTS } from './palette.mjs';
import { BRAND } from '../brand.config.mjs';
import { frame } from './frame.mjs';
import { MARK, MARK_SMALL, X, markGroup } from './mark.mjs';
import { textPath, wordmarkPath, WORDMARK } from './type.mjs';

// capRatio: wordmark ink height above the baseline ÷ mark height · gapRatio: mark→text ink gap ÷ mark width
export const LOGO = BRAND.logo;
// Endorsement label (company kits only; null in product kits): font role, matched to the wordmark x-height.
export const BY = BRAND.endorsement;

const bean = MARK.bbox;
const inkH = LOGO.capRatio * bean.h;
const gap = LOGO.gapRatio * bean.w;
// Optical centring: the block from the baseline up to the top of the word's ink shares the mark's vertical centre
// (descenders hang below it, like in running text).
const baseline = bean.y + bean.h / 2 + inkH / 2;

const wordFont = (fonts) => fonts[WORDMARK.font];
const sizeCache = new WeakMap();
/** Font size at which the wordmark's ink above the baseline is exactly `inkH` tall (all runs together). */
function wordSize(fonts) {
  if (!sizeCache.has(fonts)) {
    const probe = wordmarkPath(fonts, { size: 100, tracking: WORDMARK.tracking });
    sizeCache.set(fonts, (inkH * 100) / -probe.bbox.y1);
  }
  return sizeCache.get(fonts);
}
const word = (fonts, x = 0) => wordmarkPath(fonts, { size: wordSize(fonts), tracking: WORDMARK.tracking, x, y: baseline });
const pathEl = (d, fill, extra = '') => `<path d="${d}" fill="${fill}"${extra}/>`;

function placeWord(fonts) {
  const probe = word(fonts);
  return word(fonts, bean.x + bean.w + gap - probe.bbox.x1); // first letter's ink starts exactly `gap` after the mark
}

export function logoMetrics(fonts) {
  const w = placeWord(fonts);
  return { ascenderH: baseline - w.bbox.y1, markH: bean.h, gap: w.bbox.x1 - (bean.x + bean.w), markW: bean.w, baseline, markCy: bean.y + bean.h / 2 };
}

export function wordmarkSvg(fonts, variant) {
  const w = word(fonts);
  const bbox = { x: w.bbox.x1, y: w.bbox.y1, w: w.bbox.x2 - w.bbox.x1, h: w.bbox.y2 - w.bbox.y1 };
  const pad = VARIANTS[variant].bg ? 1.5 * (w.capHeight / 2) : 0; // wordmark X = half the cap height
  return frame({ inner: pathEl(w.d, VARIANTS[variant].body), bbox, variant, pad });
}

// The endorsement lives in 12–16 px footers, so its mark uses the small-mark geometry,
// scaled to the standard mark's height and centred on the same point.
function smallMarkGroup(variant) {
  const sb = MARK_SMALL.bbox, s = bean.h / sb.h;
  const cx = bean.x + bean.w / 2, cy = bean.y + bean.h / 2;
  const t = `translate(${+(cx - (sb.x + sb.w / 2) * s).toFixed(4)} ${+(cy - (sb.y + sb.h / 2) * s).toFixed(4)}) scale(${+s.toFixed(4)})`;
  return `<g transform="${t}">${markGroup(MARK_SMALL, variant)}</g>`;
}

function logoParts(fonts, variant, { small = false } = {}) {
  const w = placeWord(fonts);
  const inner = (small ? smallMarkGroup(variant) : markGroup(MARK, variant)) + pathEl(w.d, VARIANTS[variant].body);
  const top = Math.min(bean.y, w.bbox.y1), bottom = Math.max(bean.y + bean.h, w.bbox.y2);
  return { inner, bbox: { x: bean.x, y: top, w: w.bbox.x2 - bean.x, h: bottom - top } };
}

// Stacked lockup (optional, BRAND.stacked): the mark centred over the wordmark, with its own word size. capRatio: the
// word's ink above the baseline ÷ mark height; gapRatio: mark ink → word ink gap ÷ mark height.
export const STACKED = BRAND.stacked ?? null;
function stackedParts(fonts, variant) {
  const S = STACKED;
  const probe = wordmarkPath(fonts, { size: 100, tracking: WORDMARK.tracking });
  const size = (S.capRatio * bean.h * 100) / -probe.bbox.y1;
  const top = bean.y + bean.h + S.gapRatio * bean.h, base = top + S.capRatio * bean.h;
  const p2 = wordmarkPath(fonts, { size, tracking: WORDMARK.tracking, y: base });
  const x = bean.x + bean.w / 2 - (p2.bbox.x1 + p2.bbox.x2) / 2; // ink centred under the mark's ink
  const w = wordmarkPath(fonts, { size, tracking: WORDMARK.tracking, x, y: base });
  const inner = markGroup(MARK, variant) + pathEl(w.d, VARIANTS[variant].body);
  const x1 = Math.min(bean.x, w.bbox.x1), x2 = Math.max(bean.x + bean.w, w.bbox.x2);
  return { inner, bbox: { x: x1, y: bean.y, w: x2 - x1, h: w.bbox.y2 - bean.y }, word: w, baseline: base };
}

export function stackedMetrics(fonts) {
  const { word, baseline: base } = stackedParts(fonts, 'color');
  return { inkH: base - word.bbox.y1, gap: word.bbox.y1 - (bean.y + bean.h), markH: bean.h, markCx: bean.x + bean.w / 2, wordCx: (word.bbox.x1 + word.bbox.x2) / 2 };
}

export function stackedSvg(fonts, variant) {
  if (!STACKED) throw new Error('BRAND.stacked is not set');
  const { inner, bbox } = stackedParts(fonts, variant);
  return frame({ inner, bbox, variant, pad: VARIANTS[variant].bg ? 1.5 * X : 0 });
}

export function logoSvg(fonts, variant, { pad } = {}) {
  const { inner, bbox } = logoParts(fonts, variant);
  return frame({ inner, bbox, variant, pad: pad ?? (VARIANTS[variant].bg ? 1.5 * X : 0) });
}

function byStyle(variant) {
  if (variant === 'color' || variant === 'color-on-white') return { fill: COLORS.muted, extra: '' };
  if (variant === 'color-on-dark' || variant === 'color-on-ink') return { fill: COLORS.paper, extra: ' fill-opacity="0.7"' };
  return { fill: VARIANTS[variant].body, extra: '' };
}

function byText(fonts) {
  if (!BY) throw new Error('BRAND.endorsement is null: product kits use the company kit’s endorsement');
  const xh = (font) => font.tables.os2.sxHeight / font.unitsPerEm;
  const byFont = fonts[BY.font], wf = wordFont(fonts);
  const size = (wordSize(fonts) * xh(wf) * BY.xHeightRatio) / xh(byFont);
  const probe = textPath(byFont, BY.label, { size, y: baseline });
  return textPath(byFont, BY.label, { size, y: baseline, x: bean.x - gap - probe.bbox.x2 });
}

export const endorsementMetrics = (fonts) => ({ by: byText(fonts).bbox });

export function endorsementSvg(fonts, variant) {
  const logo = logoParts(fonts, variant, { small: true });
  const by = byText(fonts);
  const { fill, extra } = byStyle(variant);
  const top = Math.min(logo.bbox.y, by.bbox.y1), bottom = Math.max(logo.bbox.y + logo.bbox.h, by.bbox.y2);
  const bbox = { x: by.bbox.x1, y: top, w: logo.bbox.x + logo.bbox.w - by.bbox.x1, h: bottom - top };
  return frame({ inner: pathEl(by.d, fill, extra) + logo.inner, bbox, variant, pad: VARIANTS[variant].bg ? 1.5 * X : 0 });
}
