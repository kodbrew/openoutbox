// Shared SVG document wrapper: viewBox around the artwork plus an optional ground.
import { BRAND } from '../brand.config.mjs';
import { VARIANTS } from './palette.mjs';

export const n = (v) => +v.toFixed(3);

export function frame({ inner, bbox, variant, pad = 0, title = BRAND.name }) {
  // Round outward so rounding never eats into the clear space.
  const lo = (v) => Math.floor(v * 1000) / 1000, hi = (v) => Math.ceil(v * 1000) / 1000;
  const x = lo(bbox.x - pad), y = lo(bbox.y - pad);
  const w = n(hi(bbox.x + bbox.w + pad) - x), h = n(hi(bbox.y + bbox.h + pad) - y);
  const bg = VARIANTS[variant]?.bg;
  const ground = bg ? `<rect x="${x}" y="${y}" width="${w}" height="${h}" fill="${bg}"/>` : '';
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${x} ${y} ${w} ${h}" fill="none"><title>${title}</title>${ground}${inner}</svg>`;
}
