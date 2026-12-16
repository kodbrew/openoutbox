// Favicons, web app icons and the web manifest; optional mobile app icons (BRAND.surfaces.mobile).
//
// BRAND.appIconArt picks the artwork of the app and home-screen icons (apple-touch, icon-192/512, maskable and
// icons/app/): 'vector' (default) = the colour-on-dark vector mark, 'mascot' = the illustrated mascot
// (BRAND.mascot, pose mascot.iconPose) on the ink tile. Favicons (favicon.ico, favicon.svg) always use the vector
// mark (the small drawing below markSmall.below px), and the Android themed (monochrome) layer always uses the
// one-colour vector mark.
import { BRAND } from '../brand.config.mjs';
import { COLORS, DARK } from './palette.mjs';
import { MARK, MARK_SMALL, SMALL_BELOW, markBBox, markGroup, layerFill } from './mark.mjs';
import { n } from './frame.mjs';
import { svgToPng, svgToOpaquePng, pngDataUri } from './raster.mjs';
import { pngsToIco } from './ico.mjs';
import { mascotPng, mascotSizeFor, figureBounds, MASCOT_SIZES } from './mascot.mjs';
import { mascotFile } from './names.mjs';

// markH: mark size (its longer side) ÷ tile size · tileRadius: corner radius ÷ tile size (0 = full bleed, the OS rounds)
// maskableMarkH: inside Android's 80% safe circle · favicon*: the ICO fallback is a small ink tile so it reads on
// light and dark tab bars alike.
export const ICON = { markH: 0.6, tileRadius: 0.225, maskableMarkH: 0.6 * 0.8, faviconMarkH: 0.8, faviconRadius: 0.2 };
/** favicon.ico layer sizes; layers below SMALL_BELOW px use the small mark. */
export const FAVICON_SIZES = [16, 32, 48];
// Mobile app icons. Android adaptive layers are 108 dp (432 px at xxxhdpi); only the central 66 dp circle is safe.
// The splash icon follows Android 12: content inside the central 2/3 circle of the canvas.
export const APP_ICON = { ios: 1024, adaptive: 432, adaptiveSafe: 66 / 108, splash: 1024, splashSafe: 2 / 3, fill: 0.9 };
export const ART = BRAND.appIconArt ?? 'vector';
if (!['vector', 'mascot'].includes(ART)) throw new Error(`appIconArt must be 'vector' or 'mascot', not ${ART}`);
if (ART === 'mascot' && !BRAND.mascot) throw new Error("appIconArt 'mascot' needs BRAND.mascot");
// Mascot art: figure height ÷ tile size on full tiles (a soft glow around the figure may run further out); inside a
// safe circle the figure's bbox diagonal is `fill` × the circle, and the image fades out before the circle edge.
export const MASCOT_ICON = { pose: BRAND.mascot?.iconPose ?? BRAND.mascot?.poses[0][0], figureH: 0.74, fill: 0.92 };

const title = `<title>${BRAND.name}</title>`;
const longSide = (g) => Math.max(markBBox(g).w, markBBox(g).h);
const svgOpen = (size) => `<svg xmlns="http://www.w3.org/2000/svg" width="${size}" height="${size}" viewBox="0 0 ${size} ${size}" fill="none">${title}`;

/** The mark placed on a `size` square, scaled by `scale`, centred on its bbox centre. */
function placed(g, size, scale, variant) {
  const b = markBBox(g);
  const t = `translate(${n(size / 2 - (b.x + b.w / 2) * scale)} ${n(size / 2 - (b.y + b.h / 2) * scale)}) scale(${n(scale)})`;
  return `<g transform="${t}">${markGroup(g, variant)}</g>`;
}

/**
 * The mascot image on a `size` square: figure centred, its height `figureH × size` (full tiles) or its diagonal
 * `fill × circle` (safe circles, with a radial fade so a glow never crosses the circle). `href`: how the image is
 * referenced (a data URI for rendering, a relative path in SVG sources and preview.html). `id` keeps defs unique when
 * several icons are inlined in one page.
 */
function mascotArt(size, { figureH, circle, href, id = 'm' }) {
  const fb = figureBounds(MASCOT_ICON.pose);
  const side = circle ? (circle * MASCOT_ICON.fill) / Math.hypot(fb.w, fb.h) : (figureH * size) / fb.h;
  const x = size / 2 - (fb.x + fb.w / 2) * side, y = size / 2 - (fb.y + fb.h / 2) * side;
  const src = href ?? pngDataUri(mascotPng(MASCOT_ICON.pose, mascotSizeFor(side)));
  const img = `<image x="${n(x)}" y="${n(y)}" width="${n(side)}" height="${n(side)}" href="${src}"/>`;
  if (!circle) return img;
  const r = circle / 2 - 1;
  return `<defs><radialGradient id="${id}f" cx="${size / 2}" cy="${size / 2}" r="${n(r)}" gradientUnits="userSpaceOnUse"><stop offset="0.86" stop-color="#fff"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></radialGradient>` +
    `<mask id="${id}k" maskUnits="userSpaceOnUse" x="0" y="0" width="${size}" height="${size}"><circle cx="${size / 2}" cy="${size / 2}" r="${n(r)}" fill="url(#${id}f)"/></mask></defs><g mask="url(#${id}k)">${img}</g>`;
}

/** A square icon: ink ground + artwork (the colour-on-dark vector mark, or the mascot). `safe`: safe-circle diameter. */
export function tileSvg({ size, radius = 0, markH = ICON.markH, small = false, art = 'vector', safe = 0, href, id = 't' }) {
  const g = small ? MARK_SMALL : MARK;
  const r = radius ? ` rx="${n(radius * size)}"` : '';
  let inner;
  if (art === 'mascot') {
    const m = mascotArt(size, { figureH: (MASCOT_ICON.figureH * markH) / ICON.markH, circle: safe, href, id });
    inner = radius ? `<defs><clipPath id="${id}c"><rect width="${size}" height="${size}"${r}/></clipPath></defs><g clip-path="url(#${id}c)">${m}</g>` : m;
  } else inner = placed(g, size, (markH * size) / longSide(g), 'color-on-dark');
  return `${svgOpen(size)}<rect width="${size}" height="${size}"${r} fill="${COLORS.ink}"/>${inner}</svg>`;
}

/** Transparent square with the artwork inside a centred circle of `diameter` px. */
function inCircleSvg({ size, diameter, variant, art = 'vector', href, id = 'c' }) {
  if (art === 'mascot') return `${svgOpen(size)}${mascotArt(size, { circle: diameter, href, id })}</svg>`;
  const b = markBBox(MARK), s = (diameter * APP_ICON.fill) / Math.hypot(b.w, b.h);
  return `${svgOpen(size)}${placed(MARK, size, s, variant)}</svg>`;
}

/** favicon.svg: the small mark; parts in the body colour follow the OS theme, every other colour stays. */
function faviconSvg() {
  const g = MARK_SMALL, t = g.transform ? ` transform="${g.transform}"` : '';
  const cls = { body: 'b', accent: 'a' };
  const inner = g.layers.map((l) => l.d.map((d) => (cls[l.fill] ? `<path class="${cls[l.fill]}" d="${d}"/>` : `<path d="${d}" fill="${layerFill(l.fill, 'color')}"/>`)).join('')).join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${g.grid} ${g.grid}" fill="none">${title}` +
    `<style>.b{fill:${COLORS.ink}}.a{fill:${COLORS.accent}}@media (prefers-color-scheme:dark){.b{fill:${DARK.body}}.a{fill:${DARK.accent}}}</style>` +
    `<g${t}>${inner}</g></svg>`;
}

export const manifest = () => ({
  name: BRAND.manifest.name,
  short_name: BRAND.manifest.short_name,
  icons: [
    { src: 'icon-192.png', sizes: '192x192', type: 'image/png' },
    { src: 'icon-512.png', sizes: '512x512', type: 'image/png' },
    { src: 'icon-maskable-512.png', sizes: '512x512', type: 'image/png', purpose: 'maskable' },
  ],
  theme_color: COLORS.ink,
  background_color: COLORS.paper,
  display: BRAND.manifest.display ?? 'standalone',
});

/** One favicon.ico layer: an ink tile with the mark (the small drawing below SMALL_BELOW px). */
export const faviconLayerSvg = (size) => tileSvg({ size, radius: ICON.faviconRadius, markH: ICON.faviconMarkH, small: size < SMALL_BELOW });

/** The home-screen tiles as SVG for a given art (also inlined, with a small mascot href, by preview.html's print view). */
export function webTiles(art = ART, href) {
  return {
    apple: tileSvg({ size: 180, art, href, id: `a${art[0]}` }),
    tile: tileSvg({ size: 512, radius: ICON.tileRadius, art, href, id: `t${art[0]}` }),
    maskable: tileSvg({ size: 512, markH: ICON.maskableMarkH, art, safe: art === 'mascot' ? 0.8 * 512 : 0, href, id: `k${art[0]}` }),
  };
}

/**
 * SVG sources link the mascot PNG in the kit instead of embedding it (an SVG carrying a megabyte of base64 is not a
 * useful source). `depth`: folder depth of the SVG below the kit root (icons/src = 2, icons/app/src = 3).
 */
function srcSvg(svg, depth) {
  if (ART !== 'mascot') return svg;
  return svg.replace(/href="data:image\/png;base64,[^"]+"/g, `href="${'../'.repeat(depth)}${mascotFile(MASCOT_ICON.pose, Math.max(...MASCOT_SIZES))}"`);
}

export function buildIcons() {
  const { apple, tile, maskable } = webTiles();
  const ico = pngsToIco(FAVICON_SIZES.map((size) => svgToPng(faviconLayerSvg(size), { alpha: true })));
  return [
    { path: 'icons/favicon.ico', data: ico },
    { path: 'icons/favicon.svg', data: faviconSvg() },
    { path: 'icons/apple-touch-icon.png', data: svgToPng(apple) },
    { path: 'icons/icon-192.png', data: svgToPng(tile, { width: 192 }) },
    { path: 'icons/icon-512.png', data: svgToPng(tile) },
    { path: 'icons/icon-maskable-512.png', data: svgToPng(maskable) },
    { path: 'icons/site.webmanifest', data: JSON.stringify(manifest(), null, 2) + '\n' },
    { path: 'icons/src/apple-touch-icon.svg', data: srcSvg(apple, 2) },
    { path: 'icons/src/icon-tile.svg', data: srcSvg(tile, 2) },
    { path: 'icons/src/icon-maskable.svg', data: srcSvg(maskable, 2) },
  ];
}

/** The mobile app icon set as SVG for a given art. */
export function appTiles(art = ART, href) {
  const A = APP_ICON;
  return {
    ios: tileSvg({ size: A.ios, art, href, id: `i${art[0]}` }), // full bleed: iOS applies its own corner mask
    fg: inCircleSvg({ size: A.adaptive, diameter: A.adaptive * A.adaptiveSafe, variant: 'color-on-dark', art, href, id: `f${art[0]}` }),
    mono: inCircleSvg({ size: A.adaptive, diameter: A.adaptive * A.adaptiveSafe, variant: 'white' }),
    bg: `${svgOpen(A.adaptive)}<rect width="${A.adaptive}" height="${A.adaptive}" fill="${COLORS.ink}"/></svg>`,
    splash: inCircleSvg({ size: A.splash, diameter: A.splash * A.splashSafe, variant: 'color-on-dark', art, href, id: `s${art[0]}` }),
  };
}

/** Mobile app icons (icons/app/): not for the website root. */
export function buildAppIcons() {
  const A = APP_ICON, { ios, fg, mono, bg, splash } = appTiles();
  return [
    { path: `icons/app/ios-icon-${A.ios}.png`, data: svgToOpaquePng(ios, { background: COLORS.ink }) },
    { path: `icons/app/android-foreground-${A.adaptive}.png`, data: svgToPng(fg) },
    { path: `icons/app/android-background-${A.adaptive}.png`, data: svgToPng(bg) },
    { path: `icons/app/android-monochrome-${A.adaptive}.png`, data: svgToPng(mono) },
    { path: `icons/app/splash-icon-${A.splash}.png`, data: svgToPng(splash) },
    { path: 'icons/app/src/ios-icon.svg', data: srcSvg(ios, 3) },
    { path: 'icons/app/src/android-foreground.svg', data: srcSvg(fg, 3) },
    { path: 'icons/app/src/android-monochrome.svg', data: mono },
    { path: 'icons/app/src/splash-icon.svg', data: srcSvg(splash, 3) },
  ];
}
