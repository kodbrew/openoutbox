// SVG → PNG/RGBA via resvg, a PNG encoder, and tiny PNG helpers (no extra decoder dependency).
import { Resvg } from '@resvg/resvg-js';
import zlib from 'node:zlib';
import { BRAND } from '../brand.config.mjs';

/**
 * true (default): every PNG is re-encoded by encodePng (adaptive filters, deflate 9; RGB when fully opaque).
 * false: resvg's own encoder (larger files; the Kodbrew reference kit was built this way, so its bytes need it).
 */
export const OPTIMIZE_PNG = BRAND.optimizePng ?? true;

function render(svg, { width, height, background } = {}) {
  const fitTo = width ? { mode: 'width', value: width } : height ? { mode: 'height', value: height } : { mode: 'original' };
  return new Resvg(svg, { fitTo, background, font: { loadSystemFonts: false } }).render();
}

/** Renders `svg` to a PNG. `alpha`: 'auto' (RGB if every pixel is opaque), true (always RGBA) or false (RGB). */
export function svgToPng(svg, { alpha = 'auto', ...opts } = {}) {
  const img = render(svg, opts);
  if (!OPTIMIZE_PNG && alpha !== false) return Buffer.from(img.asPng());
  return encodePng({ width: img.width, height: img.height, data: img.pixels }, { alpha });
}

/** RGBA pixels as resvg renders them (premultiplied alpha). */
export function svgToRgba(svg, opts = {}) {
  const img = render(svg, opts);
  return { width: img.width, height: img.height, data: img.pixels };
}

/** Ink bounds of everything drawn in `svg`, in its user units (transforms applied). */
export function svgBBox(svg) {
  const b = new Resvg(svg, { font: { loadSystemFonts: false } }).getBBox();
  if (!b) throw new Error('svgBBox: nothing drawn');
  return { x: b.x, y: b.y, w: b.width, h: b.height };
}

export function pngSize(buf) {
  return { width: buf.readUInt32BE(16), height: buf.readUInt32BE(20) };
}

/** PNG colour type (byte 25): 2 = RGB (no alpha channel), 6 = RGBA. */
export const pngColorType = (buf) => buf.readUInt8(25);

/** An <image> href for a PNG buffer (for rendering raster artwork inside an SVG). */
export const pngDataUri = (buf) => `data:image/png;base64,${buf.toString('base64')}`;

export function pngToRgba(buf) {
  const { width, height } = pngSize(buf);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}"><image width="${width}" height="${height}" href="${pngDataUri(buf)}"/></svg>`;
  return svgToRgba(svg);
}

/**
 * PNG encoder: per-row adaptive filtering (None/Sub/Up/Average/Paeth, smallest sum of absolute differences) and
 * deflate level 9. Takes resvg's premultiplied RGBA and writes straight alpha. `alpha`: true = RGBA (colour type 6),
 * false = RGB (type 2, composited pixels must already be opaque), 'auto' = RGB when every pixel is opaque.
 */
export function encodePng({ width, height, data }, { alpha = 'auto' } = {}) {
  if (alpha === 'auto') {
    alpha = false;
    for (let i = 3; i < data.length; i += 4) if (data[i] !== 255) { alpha = true; break; }
  }
  const ch = alpha ? 4 : 3, stride = width * ch;
  const out = Buffer.alloc(height * (stride + 1));
  let prev = Buffer.alloc(stride), cur = Buffer.alloc(stride);
  const cand = [0, 1, 2, 3, 4].map(() => Buffer.alloc(stride));
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const s = (y * width + x) * 4, d = x * ch, a = data[s + 3];
      for (let c = 0; c < 3; c++) {
        const v = data[s + c];
        // demultiply the way resvg's own PNG writer does (round half up); fully transparent pixels become 0
        cur[d + c] = a === 255 ? v : a === 0 ? 0 : Math.min(255, Math.floor((v * 255) / a + 0.5));
      }
      if (alpha) cur[d + 3] = a;
    }
    let best = 0, bestSum = Infinity;
    for (let f = 0; f < 5; f++) {
      const o = cand[f];
      let sum = 0;
      for (let i = 0; i < stride; i++) {
        const a = i >= ch ? cur[i - ch] : 0, b = prev[i], c = i >= ch ? prev[i - ch] : 0;
        let p = 0;
        if (f === 1) p = a; else if (f === 2) p = b; else if (f === 3) p = (a + b) >> 1;
        else if (f === 4) { const pa = Math.abs(b - c), pb = Math.abs(a - c), pc = Math.abs(a + b - 2 * c); p = pa <= pb && pa <= pc ? a : pb <= pc ? b : c; }
        const v = (cur[i] - p) & 255;
        o[i] = v; sum += v < 128 ? v : 256 - v;
      }
      if (sum < bestSum) { bestSum = sum; best = f; }
    }
    out[y * (stride + 1)] = best;
    cand[best].copy(out, y * (stride + 1) + 1);
    [prev, cur] = [cur, prev];
  }
  const chunk = (type, body) => {
    const len = Buffer.alloc(4); len.writeUInt32BE(body.length);
    const tb = Buffer.concat([Buffer.from(type, 'latin1'), body]);
    const crc = Buffer.alloc(4); crc.writeUInt32BE(zlib.crc32(tb));
    return Buffer.concat([len, tb, crc]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0); ihdr.writeUInt32BE(height, 4);
  ihdr.writeUInt8(8, 8); ihdr.writeUInt8(alpha ? 6 : 2, 9); // 8-bit, colour type 6 (RGBA) or 2 (RGB)
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(out, { level: 9, memLevel: 9 })), chunk('IEND', Buffer.alloc(0)),
  ]);
}

/**
 * Renders `svg` onto an opaque `background` and writes an RGB PNG without an alpha channel
 * (App Store icons are rejected when the PNG has alpha, even if every pixel is opaque).
 */
export function svgToOpaquePng(svg, { background, ...opts }) {
  if (!background) throw new Error('svgToOpaquePng needs a background colour');
  return encodePng(svgToRgba(svg, { ...opts, background }), { alpha: false });
}

/** Resizes a PNG to `width` px (aspect kept) and re-encodes it (raster artwork: mascot poses, style samples). */
export function resizePng(buf, width, { alpha = 'auto' } = {}) {
  const { width: w0, height: h0 } = pngSize(buf);
  const height = Math.round((width * h0) / w0);
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${w0} ${h0}"><image width="${w0}" height="${h0}" href="${pngDataUri(buf)}"/></svg>`;
  return svgToPng(svg, { alpha, width });
}

/** Bounds (px) of the pixels whose alpha exceeds `min`: the solid figure of an illustration without its soft glow. */
export function alphaBounds({ width, height, data }, min = 128) {
  let x1 = width, y1 = height, x2 = -1, y2 = -1;
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) if (data[(y * width + x) * 4 + 3] > min) {
    if (x < x1) x1 = x; if (x > x2) x2 = x; if (y < y1) y1 = y; if (y > y2) y2 = y;
  }
  if (x2 < 0) throw new Error('alphaBounds: image is empty');
  return { x: x1, y: y1, w: x2 - x1 + 1, h: y2 - y1 + 1 };
}
