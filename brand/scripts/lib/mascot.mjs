// Optional product additions: an illustrated mascot (PNG poses) and illustration-style samples.
// Sources live outside the generated folders (BRAND.mascot.dir, BRAND.styles.items: paths relative to the kit root);
// the build writes re-encoded copies at fixed sizes into mascot/ and styles/. The vector mark is NOT traced from
// these: they ship as illustrations with their own usage rules (README "Maskot").
import { readFileSync } from 'node:fs';
import { BRAND } from '../brand.config.mjs';
import { mascotFile, styleFile } from './names.mjs';
import { pngSize, pngToRgba, resizePng, alphaBounds } from './raster.mjs';

const KIT_ROOT = new URL('../../', import.meta.url);
const read = (rel) => {
  try {
    return readFileSync(new URL(rel, KIT_ROOT));
  } catch (e) {
    if (e.code === 'ENOENT') throw new Error(`source illustration ${rel} not found (paths in brand.config.mjs are relative to the kit root)`);
    throw e;
  }
};

const M = BRAND.mascot;
export const MASCOT_SIZES = M?.sizes ?? [];
export const POSES = M?.poses ?? [];

const cache = new Map();
const memo = (key, fn) => { if (!cache.has(key)) cache.set(key, fn()); return cache.get(key); };

/** Source PNG of a pose: <mascot.dir>/<mascot.prefix>-<pose>.png (square, transparent). */
export const mascotSource = (pose) => memo(`src:${pose}`, () => read(`${M.dir}/${M.prefix}-${pose}.png`));
/** Re-encoded PNG of a pose at `px` (square, transparent). */
export const mascotPng = (pose, px) => memo(`png:${pose}:${px}`, () => resizePng(mascotSource(pose), px, { alpha: true }));
/** The smallest generated size that covers `px` on screen. */
export const mascotSizeFor = (px) => [...MASCOT_SIZES].sort((a, b) => a - b).find((s) => s >= px) ?? Math.max(...MASCOT_SIZES);
/** The smallest generated size (what preview.html and the PDF show). */
export const mascotPreviewSize = () => Math.min(...MASCOT_SIZES);

/**
 * Where the figure sits inside a pose image, as fractions of the image side: the bounds of clearly opaque pixels,
 * which leaves out a soft glow or shadow around it. Used to size the mascot on app icons and social images.
 */
export const figureBounds = (pose) => memo(`fig:${pose}`, () => {
  const src = mascotPng(pose, mascotPreviewSize()), { width } = pngSize(src);
  const b = alphaBounds(pngToRgba(src), 200);
  return { x: b.x / width, y: b.y / width, w: b.w / width, h: b.h / width };
});

export function buildMascot() {
  if (!M) return [];
  const out = [];
  for (const [pose] of POSES) {
    const { width, height } = pngSize(mascotSource(pose));
    if (width !== height) throw new Error(`mascot pose ${pose}: source must be square (is ${width}×${height})`);
    for (const px of MASCOT_SIZES) out.push({ path: mascotFile(pose, px), data: mascotPng(pose, px) });
  }
  return out;
}

export function buildStyles() {
  const S = BRAND.styles;
  if (!S) return [];
  return S.items.map(([id, , src]) => ({ path: styleFile(id), data: memo(`style:${id}`, () => resizePng(read(src), S.width)) }));
}
