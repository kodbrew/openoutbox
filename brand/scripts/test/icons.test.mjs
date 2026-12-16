import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { COLORS, DARK } from '../lib/palette.mjs';
import { buildIcons, buildAppIcons, webTiles, appTiles, faviconLayerSvg, APP_ICON, FAVICON_SIZES, ART, MASCOT_ICON } from '../lib/icons.mjs';
import { pngsToIco } from '../lib/ico.mjs';
import { pngSize, pngToRgba, pngColorType, svgToPng } from '../lib/raster.mjs';
import { markSvg, MARK_SMALL, SMALL_BELOW, layerFill } from '../lib/mark.mjs';
import { mascotFile } from '../lib/names.mjs';

const files = Object.fromEntries(buildIcons().map((e) => [e.path, e.data]));
const app = Object.fromEntries(buildAppIcons().map((e) => [e.path, e.data]));
const text = (p) => (files[p] ?? app[p]).toString();
const rgb = (h) => h.match(/[0-9a-f]{2}/gi).map((x) => parseInt(x, 16));
const ink = rgb(COLORS.ink);
const px = (buf, x, y) => { const r = pngToRgba(buf); return [...r.data.subarray((y * r.width + x) * 4, (y * r.width + x) * 4 + 4)]; };
const icoLayer = (ico, i) => { const len = ico.readUInt32LE(6 + 16 * i + 8), off = ico.readUInt32LE(6 + 16 * i + 12); return ico.subarray(off, off + len); };

test('icon set is complete', () =>
  assert.deepEqual(Object.keys(files).sort(), [
    'icons/apple-touch-icon.png', 'icons/favicon.ico', 'icons/favicon.svg', 'icons/icon-192.png', 'icons/icon-512.png',
    'icons/icon-maskable-512.png', 'icons/site.webmanifest',
    'icons/src/apple-touch-icon.svg', 'icons/src/icon-maskable.svg', 'icons/src/icon-tile.svg',
  ]));

test('pngsToIco writes a PNG-embedded ICO directory', () => {
  const ico = pngsToIco([16, 32].map((w) => svgToPng(markSvg('color'), { width: w })));
  assert.equal(ico.readUInt16LE(2), 1); // type: icon
  assert.equal(ico.readUInt16LE(4), 2); // count
  assert.equal(ico.readUInt8(6), 16); assert.equal(ico.readUInt8(22), 32);
  const off = ico.readUInt32LE(6 + 12);
  assert.equal(ico.subarray(off, off + 4).toString('latin1'), '\x89PNG');
});

test('favicon.ico has 16/32/48 layers; layers below markSmall.below use the small mark', () => {
  const ico = files['icons/favicon.ico'];
  assert.equal(ico.readUInt16LE(4), 3);
  assert.deepEqual([0, 1, 2].map((i) => ico.readUInt8(6 + 16 * i)), FAVICON_SIZES);
  FAVICON_SIZES.forEach((size, i) => {
    assert.equal(faviconLayerSvg(size).includes(markSvg('color-on-dark', { small: true }).match(/<g[^]*<\/g>/)[0]), size < SMALL_BELOW, `${size} px layer: small mark iff < ${SMALL_BELOW} px`);
    assert.ok(icoLayer(ico, i).equals(svgToPng(faviconLayerSvg(size), { alpha: true })), `${size} px layer`);
    assert.equal(pngColorType(icoLayer(ico, i)), 6, `${size} px layer is RGBA`);
  });
});

test('favicon.svg is the small mark; the body colour follows the OS theme, the other colours stay', () => {
  const svg = text('icons/favicon.svg');
  assert.match(svg, /prefers-color-scheme:\s*dark/);
  const fixed = MARK_SMALL.layers.filter((l) => l.fill !== 'body' && l.d.length).map((l) => layerFill(l.fill, 'color'));
  for (const c of [COLORS.ink, DARK.body, COLORS.accent, DARK.accent, ...fixed]) assert.match(svg, new RegExp(c, 'i'));
  assert.match(svg, new RegExp(`viewBox="0 0 ${MARK_SMALL.grid} ${MARK_SMALL.grid}"`));
  assert.doesNotMatch(svg, /<image/);
});

test('icon pngs have the right sizes', () => {
  const s = (p) => pngSize(files[p]);
  assert.deepEqual(s('icons/apple-touch-icon.png'), { width: 180, height: 180 });
  assert.deepEqual(s('icons/icon-192.png'), { width: 192, height: 192 });
  assert.deepEqual(s('icons/icon-512.png'), { width: 512, height: 512 });
  assert.deepEqual(s('icons/icon-maskable-512.png'), { width: 512, height: 512 });
});

test('apple and maskable icons are full-bleed ink; tiles have transparent corners', () => {
  assert.deepEqual(px(files['icons/apple-touch-icon.png'], 0, 0), [...ink, 255]);
  assert.deepEqual(px(files['icons/icon-maskable-512.png'], 0, 0), [...ink, 255]);
  assert.equal(px(files['icons/icon-512.png'], 0, 0)[3], 0);
});

test('maskable artwork fits the 80% safe circle', () => {
  const { width, data } = pngToRgba(files['icons/icon-maskable-512.png']);
  let outside = 0;
  for (let y = 0; y < width; y++) for (let x = 0; x < width; x++) {
    if (Math.hypot(x + 0.5 - 256, y + 0.5 - 256) <= 0.4 * 512) continue;
    const i = (y * width + x) * 4;
    if (data[i] !== ink[0] || data[i + 1] !== ink[1] || data[i + 2] !== ink[2]) outside++;
  }
  assert.equal(outside, 0);
});

test('manifest', () => {
  const m = JSON.parse(text('icons/site.webmanifest'));
  assert.deepEqual({ name: m.name, short_name: m.short_name, theme_color: m.theme_color, background_color: m.background_color, display: m.display },
    { name: BRAND.manifest.name, short_name: BRAND.manifest.short_name, theme_color: COLORS.ink, background_color: COLORS.paper, display: BRAND.manifest.display ?? 'standalone' });
  assert.ok(m.icons.some((i) => i.src === 'icon-maskable-512.png' && i.purpose === 'maskable'));
  for (const i of m.icons) assert.ok(files[`icons/${i.src}`], `manifest points to a missing ${i.src}`);
});

test('favicon.ico layers carry their own ink ground (visible on dark and light tabs)', () => {
  const ico = files['icons/favicon.ico'];
  for (const i of [0, 1, 2]) {
    const { width, height, data } = pngToRgba(icoLayer(ico, i));
    let opaque = 0;
    for (let p = 3; p < data.length; p += 4) if (data[p] === 255) opaque++;
    assert.ok(opaque / (width * height) > 0.75, `layer ${width}px: ${opaque}/${width * height} opaque`);
  }
});

// App icon art (BRAND.appIconArt): 'vector' or 'mascot'.
test('app icon art follows brand.config.mjs; every art the kit can use renders', () => {
  assert.equal(ART, BRAND.appIconArt ?? 'vector');
  for (const art of BRAND.mascot ? ['mascot', 'vector'] : ['vector']) {
    const w = webTiles(art), a = appTiles(art);
    for (const svg of [w.apple, w.tile, w.maskable, a.ios, a.fg, a.splash]) assert.equal(pngSize(svgToPng(svg, { width: 64 })).width, 64);
    assert.equal(/<image/.test(w.apple), art === 'mascot', `${art}: an image only in mascot art`);
  }
});

test('SVG sources link raster art in the kit instead of embedding it', () => {
  const srcs = [...Object.keys(files), ...Object.keys(app)].filter((p) => p.endsWith('.svg'));
  for (const p of srcs) {
    const svg = text(p);
    assert.doesNotMatch(svg, /data:image/, p);
    for (const [, href] of svg.matchAll(/<image[^>]*href="([^"]+)"/g)) {
      const depth = p.split('/').length - 1;
      assert.equal(href, `${'../'.repeat(depth)}${mascotFile(MASCOT_ICON.pose, Math.max(...BRAND.mascot.sizes))}`, `${p}: ${href}`);
    }
  }
});

test('mascot app icons show the illustration, not flat vector colours', (t) => {
  if (ART !== 'mascot') return t.skip('appIconArt is vector');
  const { width, data } = pngToRgba(app['icons/app/ios-icon-1024.png']);
  const vectorOnly = pngToRgba(svgToPng(appTiles('vector').ios)).data;
  let differ = 0;
  for (let i = 0; i < width * width * 4; i += 4 * 61) if (Math.abs(data[i] - vectorOnly[i]) + Math.abs(data[i + 1] - vectorOnly[i + 1]) > 24) differ++;
  assert.ok(differ > 100, `${differ} sampled pixels differ from the vector tile`);
});

// Mobile app icons (written only when BRAND.surfaces.mobile is true; always tested here).
test('mobile app icon set is complete and sized', () => {
  const sizes = Object.fromEntries(Object.entries(app).filter(([p]) => p.endsWith('.png')).map(([p, b]) => [p, pngSize(b).width]));
  assert.deepEqual(sizes, {
    [`icons/app/ios-icon-${APP_ICON.ios}.png`]: 1024,
    [`icons/app/android-foreground-${APP_ICON.adaptive}.png`]: 432,
    [`icons/app/android-background-${APP_ICON.adaptive}.png`]: 432,
    [`icons/app/android-monochrome-${APP_ICON.adaptive}.png`]: 432,
    [`icons/app/splash-icon-${APP_ICON.splash}.png`]: 1024,
  });
});

test('iOS icon is an RGB PNG without alpha channel, full-bleed ink', () => {
  const ios = app['icons/app/ios-icon-1024.png'];
  assert.equal(pngColorType(ios), 2);
  assert.deepEqual(px(ios, 0, 0), [...ink, 255]);
});

function insideCircle(buf, diameter) {
  const { width, data } = pngToRgba(buf);
  let outside = 0;
  for (let y = 0; y < width; y++) for (let x = 0; x < width; x++)
    if (Math.hypot(x + 0.5 - width / 2, y + 0.5 - width / 2) > diameter / 2 && data[(y * width + x) * 4 + 3] > 0) outside++;
  return outside;
}
test('Android adaptive foreground and monochrome stay inside the 66 dp safe circle; splash inside 2/3', () => {
  assert.equal(insideCircle(app['icons/app/android-foreground-432.png'], 432 * APP_ICON.adaptiveSafe), 0);
  assert.equal(insideCircle(app['icons/app/android-monochrome-432.png'], 432 * APP_ICON.adaptiveSafe), 0);
  assert.equal(insideCircle(app['icons/app/splash-icon-1024.png'], 1024 * APP_ICON.splashSafe), 0);
});

test('Android background layer is solid ink; monochrome layer is the single-colour vector mark', () => {
  assert.deepEqual(px(app['icons/app/android-background-432.png'], 5, 5), [...ink, 255]);
  const { data } = pngToRgba(app['icons/app/android-monochrome-432.png']);
  for (let i = 0; i < data.length; i += 4) if (data[i + 3] === 255) assert.deepEqual([data[i], data[i + 1], data[i + 2]], [255, 255, 255]);
  assert.doesNotMatch(text('icons/app/src/android-monochrome.svg'), /<image/);
});
