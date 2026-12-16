// preview.html: every asset of the kit on light, dark and checker grounds, plus the brand guide.
// Self-contained: fonts load from ./fonts, every image is a relative link into the kit (nothing embedded).
import { BRAND } from '../brand.config.mjs';
import { COLORS, VARIANT_NAMES, contrast } from './palette.mjs';
import { MARK, MARK_SMALL, SMALL_BELOW } from './mark.mjs';
import { LOGO, STACKED } from './lockups.mjs';
import { FONT_USE, FONT_ROLES, FAMILIES, WORDMARK, familyOf, weightOf } from './type.mjs';
import { MARK_SIZES, LOCKUP_HEIGHTS } from './sizes.mjs';
import { ELEMENTS, KIT, mascotFile } from './names.mjs';
import { webTiles, appTiles, ART, MASCOT_ICON } from './icons.mjs';
import { STYLE } from './social.mjs';
import { mascotPreviewSize } from './mascot.mjs';
import { tocBlock, brandSection, sloganHtml } from './guide/brand.mjs';
import { colorSection, SWATCH_KEYS } from './guide/color.mjs';
import { typeSection, WEIGHT } from './guide/type.mjs';
import { logoRulesSection, misuseSection } from './guide/logo-rules.mjs';
import { mascotSection, stylesSection } from './guide/mascot.mjs';
import { applicationsSection } from './guide/applications.mjs';
import { filesSection } from './guide/files.mjs';
import { GUIDE_CSS } from './guide/css.mjs';
import { esc, pctOf, tr } from './guide/html.mjs';

const name = esc(BRAND.name);

function elementInfo(el) {
  const tracking = BRAND.wordmark.tracking;
  return {
    'mark': ['Simge', `${MARK.grid}×${MARK.grid} ızgara · ${BRAND.guide.elementNote.mark}`],
    'mark-small': ['Küçük simge', `${SMALL_BELOW} px altı için · ${MARK_SMALL.grid} px ızgara, yeniden çizilmiş`],
    'logo': ['Yatay logo', `simge + yazı · yazı yüksekliği simgenin ${pctOf(LOGO.capRatio * 100)}`],
    'logo-stacked': ['Dikey logo', `simge üstte, yazı altta ortalı · yazı yüksekliği simgenin ${pctOf((STACKED?.capRatio ?? 0) * 100)}`],
    'wordmark': ['Yazı logo', `${familyOf(FONT_USE.wordmark)} ${WORDMARK.runs.map(([t, r]) => `${WORDMARK.runs.length > 1 ? `“${esc(t)}” ` : ''}${WEIGHT[weightOf(r)]}`).join(' + ')} · ${tracking < 0 ? '−' : tracking > 0 ? '+' : ''}${tr(Math.abs(tracking))} em · eğriye çevrilmiş`],
    'endorsement': [`“${BRAND.endorsement?.label} ${BRAND.name}” imzası`, 'ürün footer’ları için'],
  }[el];
}

const PALETTE = SWATCH_KEYS.map((r) => [BRAND.palette[r].name, COLORS[r], BRAND.palette[r].use]);

function card(el, v, files) {
  const svg = `svg/${el}/${KIT.file(el, v)}.svg`;
  const pngs = el === 'mark'
    ? MARK_SIZES.map((px) => [`${px}`, `png/mark/${KIT.file('mark', v)}-${px}.png`])
    : el === 'mark-small' ? [] : LOCKUP_HEIGHTS.map((h) => [`h${h}`, `png/${el}/${KIT.file(el, v)}-h${h}.png`]);
  const links = [['SVG', svg], ...pngs].filter(([, f]) => files.includes(f))
    .map(([label, f]) => `<a href="${f}" download>${label}</a>`).join('');
  const img = `<img src="${svg}" alt="${el} ${v}" class="${el}">`;
  return `<div class="card"><div class="swatches"><div class="bg light">${img}</div><div class="bg dark">${img}</div><div class="bg checker">${img}</div></div>` +
    `<div class="meta"><strong>${v}</strong><span class="links">${links}</span></div></div>`;
}

function fontFaces() {
  const seen = new Set();
  return Object.values(FONT_ROLES).filter(([fam, w]) => !seen.has(`${fam}${w}`) && seen.add(`${fam}${w}`))
    .map(([fam, w, file]) => `@font-face { font-family: '${FAMILIES[fam].name}'; src: url(fonts/${file}) format('truetype'); font-weight: ${w}; }`).join('\n');
}

// Raster artwork (the mascot) is shown from its smallest file. In print, the icon PNGs that carry the mascot are
// replaced by inline SVG tiles linking that small file, so the PDF never embeds 512–1024 px paintings.
const smallArt = ART === 'mascot' ? mascotFile(MASCOT_ICON.pose, mascotPreviewSize()) : null;
const inline = (svg) => svg.replace(/<title>.*?<\/title>/, '');

function appIconsStrip(has) {
  const items = [
    ['icons/app/ios-icon-1024.png', 'iOS 1024 · alfa kanalı yok'],
    ['icons/app/android-foreground-432.png', 'Android ön katman', 'fg'],
    ['icons/app/android-background-432.png', 'Android arka katman'],
    ['icons/app/android-monochrome-432.png', 'Android tek renk (tema)', 'mono'],
    ['icons/app/splash-icon-1024.png', 'Açılış ekranı ikonu', 'fg'],
  ].filter(([f]) => has(f));
  if (!items.length) return '';
  const screen = `<div class="lbl sp">Mobil uygulama <span>· icons/app/ (web sitesine kopyalanmaz)</span></div><div class="strip icons${smallArt ? ' screen-only' : ''}">${items.map(([f, cap, kind]) =>
    `<figure><img src="${f}" width="120" height="120" alt=""${kind === 'fg' ? ` style="background:${COLORS.ink};border-radius:24px"` : kind === 'mono' ? ` style="background:${COLORS.muted};border-radius:24px"` : ''}><figcaption>${cap}</figcaption></figure>`).join('')}</div>`;
  if (!smallArt) return screen;
  const a = appTiles(ART, smallArt);
  const fgOnInk = a.bg.replace('</svg>', inline(a.fg).replace(/^<svg[^>]*>/, ''));
  return `${screen}<div class="strip icons print-only inline-tiles">
    <figure>${inline(a.ios)}<figcaption>iOS 1024</figcaption></figure>
    <figure class="circle">${inline(fgOnInk)}<figcaption>Android uyarlanabilir</figcaption></figure>
    <figure>${inline(a.mono).replace('<svg ', `<svg style="background:${COLORS.muted}" `)}<figcaption>Android tek renk (tema)</figcaption></figure>
    <figure>${inline(a.splash).replace('<svg ', `<svg style="background:${COLORS.ink}" `)}<figcaption>Açılış ekranı ikonu</figcaption></figure></div>`;
}

function webIconsStrip() {
  const pngs = `<figure><img src="icons/apple-touch-icon.png" width="120" height="120" alt=""><figcaption>apple-touch-icon · 180</figcaption></figure>
      <figure><img src="icons/icon-192.png" width="120" height="120" alt=""><figcaption>icon-192</figcaption></figure>
      <figure><img src="icons/icon-512.png" width="120" height="120" alt=""><figcaption>icon-512</figcaption></figure>
      <figure><div class="mask"><img src="icons/icon-maskable-512.png" alt=""></div><figcaption>maskable · daire maskesiyle</figcaption></figure>`;
  const fav = `<figure><img src="icons/favicon.svg" width="48" height="48" alt=""><img src="icons/favicon.svg" width="32" height="32" alt=""><img src="icons/favicon.svg" width="16" height="16" alt=""><figcaption>favicon.svg · 48 / 32 / 16</figcaption></figure>
      <figure><a href="icons/favicon.ico" download>favicon.ico</a><br><a href="icons/site.webmanifest" download>site.webmanifest</a><figcaption>16/32/48</figcaption></figure>`;
  if (!smallArt) return `<div class="strip icons">${pngs}${fav}</div>`;
  const w = webTiles(ART, smallArt);
  return `<div class="strip icons screen-only">${pngs}${fav}</div>
    <div class="strip icons print-only inline-tiles"><figure>${inline(w.apple)}<figcaption>apple-touch-icon · 180</figcaption></figure>
      <figure class="round">${inline(w.tile)}<figcaption>icon-192 / icon-512</figcaption></figure>
      <figure class="circle">${inline(w.maskable)}<figcaption>maskable · daire maskesiyle</figcaption></figure>${fav}</div>`;
}

const socialNote = () => [
  'OG 1200×630 · X 1500×500 · LinkedIn 1128×191',
  `${BRAND.palette.ink.name} zemin`,
  STYLE.accent === 'highlight' ? `vurgu kelimesi ${BRAND.palette.accent.name} zemin üstünde` : `vurgu kelimesi ${BRAND.palette.accent.name}`,
  ...(STYLE.art === 'mascot' ? [`maskot “${STYLE.mascotPose}” pozu`] : STYLE.art === 'mark' ? ['sağda simge'] : []),
].join(' · ');

export function previewHtml(files) {
  const has = (f) => files.includes(f);
  const sections = ELEMENTS.map((el) => {
    const [title, note] = elementInfo(el);
    return `<section class="kind"${el === 'mark' ? ' id="logo"' : ''}><div class="kind-head"><h2>${esc(title)}</h2><p>${esc(note)}</p></div>` +
      `<div class="grid">${VARIANT_NAMES.map((v) => card(el, v, files)).join('')}</div></section>`;
  }).join('\n');
  const social = ['og-tr', 'og-en', 'x-header-tr', 'x-header-en', 'linkedin-cover-tr', 'linkedin-cover-en']
    .filter((s) => has(`social/${s}.png`))
    .map((s) => `<figure><img src="social/${s}.png" alt="${s}"><figcaption><a href="social/${s}.png" download>${s}.png</a> · <a href="social/${s}.svg" download>SVG</a></figcaption></figure>`).join('');
  const mono = FONT_USE.mono ? `'${familyOf(FONT_USE.mono)}', ` : '';
  return `<!doctype html>
<html lang="tr">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${esc(BRAND.guide.title)}</title>
<link rel="icon" href="icons/favicon.svg" type="image/svg+xml">
<style>
${fontFaces()}
:root { --ink: ${COLORS.ink}; --paper: ${COLORS.paper}; --accent: ${COLORS.accent}; --muted: ${COLORS.muted}; --accent-ink: ${COLORS.accentInk}; --on-accent: ${contrast(COLORS.accent, COLORS.white) > contrast(COLORS.accent, COLORS.ink) ? COLORS.white : COLORS.ink}; --line: ${BRAND.guide.tones?.line ?? '#e2ddd3'}; --caption: ${BRAND.guide.tones?.caption ?? '#6b665f'}; --check-a: ${BRAND.guide.tones?.checker?.[0] ?? '#cfcac0'}; --check-b: ${BRAND.guide.tones?.checker?.[1] ?? '#ece8e0'};  --text-2: ${BRAND.guide.tones?.text ?? "#3f3c38"}; --wash: ${BRAND.guide.tones?.wash ?? "#e9e4da"}; --wash-2: ${BRAND.guide.tones?.wash2 ?? "#faf8f4"};
  --font-sans: '${familyOf(FONT_USE.text)}', ui-sans-serif, system-ui, sans-serif; --font-head: '${familyOf(FONT_USE.heading)}', ui-sans-serif, system-ui, sans-serif;
  --font-mono: ${mono}ui-monospace, 'SF Mono', Menlo, Consolas, monospace; --head-weight: ${weightOf(FONT_USE.heading)}; }
* { box-sizing: border-box; }
body { margin: 0; background: var(--paper); color: var(--ink); font: 15px/1.5 var(--font-sans); }
main { max-width: 1240px; margin: 0 auto; padding: 48px 16px 96px; }
.top { display: flex; flex-wrap: wrap; align-items: end; justify-content: space-between; gap: 24px; border-bottom: 1px solid var(--line); padding-bottom: 32px; }
.top img { height: 44px; }
h1 { font-family: var(--font-head); font-weight: var(--head-weight); font-size: clamp(36px, 6vw, 68px); line-height: 1; letter-spacing: -0.03em; margin: 28px 0 0; }
h1 em { font-style: normal; color: var(--accent-ink); }
.lead { color: var(--text-2); max-width: 48ch; margin: 0; }
.mono, code, .meta, .links a, figcaption, .kind-head p, .chip code { font-family: var(--font-mono); }
.palette { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 12px; margin: 32px 0 8px; }
.chip { display: flex; gap: 12px; align-items: center; border: 1px solid var(--line); border-radius: 14px; padding: 12px; background: #fff; }
.chip .dot { width: 44px; height: 44px; border-radius: 10px; border: 1px solid rgba(0,0,0,.12); flex: none; }
.chip strong { display: block; } .chip code { font-size: 12px; } .chip small { display: block; color: var(--caption); font-size: 12px; }
.kind { margin-top: 56px; }
.kind-head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 6px 16px; margin-bottom: 16px; }
h2 { font-family: var(--font-head); font-weight: var(--head-weight); font-size: 30px; letter-spacing: -0.02em; line-height: 1.1; margin: 0; }
.kind-head p { color: var(--caption); margin: 0; font-size: 12px; }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 520px), 1fr)); gap: 16px; }
.card { border: 1px solid var(--line); border-radius: 16px; overflow: hidden; background: #fff; }
.swatches { display: grid; grid-template-columns: repeat(3, 1fr); }
.bg { display: flex; align-items: center; justify-content: center; min-height: 140px; padding: 20px 12px; }
.bg img { max-width: 100%; }
.bg img.mark, .bg img.mark-small { height: 88px; }
.bg img.logo, .bg img.endorsement { height: 40px; }
.bg img.logo-stacked { height: 96px; }
.bg img.wordmark { height: 30px; }
.bg img.pose { height: 140px; }
.light { background: var(--paper); } .dark { background: var(--ink); }
.checker { background: repeating-conic-gradient(var(--check-a) 0 25%, var(--check-b) 0 50%) 0 0 / 14px 14px; }
.meta { display: flex; flex-wrap: wrap; justify-content: space-between; gap: 8px; padding: 12px 14px; border-top: 1px solid var(--line); font-size: 13px; }
.links { display: flex; flex-wrap: wrap; gap: 4px; }
.links a { font-size: 11px; color: var(--ink); text-decoration: none; border: 1px solid var(--line); border-radius: 6px; padding: 1px 6px; }
.links a:first-child { background: var(--ink); color: var(--paper); border-color: var(--ink); }
.links a:hover { border-color: var(--ink); }
.strip { display: flex; flex-wrap: wrap; align-items: end; gap: 28px; border: 1px solid var(--line); border-radius: 16px; padding: 24px; background: #fff; }
.strip.dark-strip { background: var(--ink); } .strip.dark-strip figcaption { color: var(--paper); opacity: .75; }
figure { margin: 0; text-align: center; } figcaption { font-size: 11px; color: var(--caption); margin-top: 6px; }
figure img + img { margin-left: 8px; }
.icons figure { border: 1px solid var(--line); border-radius: 16px; padding: 16px; background: #fff; }
.mask { border-radius: 50%; overflow: hidden; width: 160px; height: 160px; } .mask img { width: 160px; height: 160px; display: block; }
.inline-tiles svg { width: 120px; height: 120px; display: block; border-radius: 24px; }
.inline-tiles .round svg, .inline-tiles .circle svg { border-radius: 0; } .inline-tiles .circle svg { border-radius: 50%; }
.print-only { display: none; }
.og { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 520px), 1fr)); gap: 16px; }
.og img { width: 100%; height: auto; border-radius: 12px; display: block; border: 1px solid var(--line); }
footer { margin-top: 72px; color: var(--caption); font-size: 13px; }
@media (max-width: 640px) { .swatches { grid-template-columns: 1fr; } }
${GUIDE_CSS}
/* Print / PDF: A4 portrait, full bleed (no page margins), one section per page. */
@page { size: A4 portrait; margin: 0; }
@media print {
  html, body { -webkit-print-color-adjust: exact; print-color-adjust: exact; background: var(--paper); }
  body { font-size: 12px; }
  main { max-width: none; padding: 0 40px; }
  .top { display: block; border: 0; padding: 140px 0 28px; }
  .top img { height: 64px; }
  h1 { font-size: 64px; margin-top: 56px; }
  .lead { margin-top: 28px; font-size: 14px; max-width: 52ch; }
  .palette { grid-template-columns: repeat(${SWATCH_KEYS.length > 6 ? 4 : 3}, 1fr); gap: 10px; margin-top: 36px; position: relative; }
  ${SWATCH_KEYS.length > 6 ? '.chip { padding: 8px; gap: 8px; } .chip .dot { width: 32px; height: 32px; } .chip small { display: none; }' : ''}
  .palette::after { content: ''; position: absolute; right: -10px; top: calc(100% + 30px); width: 330px; height: 330px;
    background: url(svg/mark/${KIT.file('mark', 'color')}.svg) center / contain no-repeat; }
  .kind { break-before: page; margin-top: 0; padding-top: 40px; }
  .kind.join { break-before: auto; padding-top: 36px; }
  .kind-head { break-after: avoid; margin-bottom: 14px; }
  h2 { font-size: 26px; }
  .grid, .og { grid-template-columns: repeat(2, 1fr); gap: 14px; }
  .og { gap: 14px 12px; }
  .card, .strip, figure, .chip { break-inside: avoid; }
  .bg { min-height: 196px; padding: 14px 8px; }
  .bg img.mark, .bg img.mark-small { height: 112px; }
  .bg img.logo, .bg img.endorsement { height: 30px; }
  .bg img.logo-stacked { height: 92px; }
  .bg img.wordmark { height: 24px; }
  .bg img.pose { height: 120px; }
  .meta { padding: 10px 12px; font-size: 11px; }
  .links { display: none; }
  .strip { gap: 18px; padding: 18px; }
  .icons figure { padding: 12px; }
  .screen-only { display: none; } .print-only { display: flex; }
  .inline-tiles svg { width: 96px; height: 96px; }
  footer { display: none; }
}
</style>
</head>
<body>
<main>
  <div class="top">
    <div>
      <img src="svg/logo/${KIT.file('logo', 'color')}.svg" alt="${name}">
      <h1>${sloganHtml()}</h1>
    </div>
    <p class="lead">${esc(BRAND.guide.lead)} Teknik ayrıntılar <a href="README.md">README.md</a> içinde.</p>
  </div>

  <div class="palette">${PALETTE.map(([pname, hex, use]) => `<div class="chip"><span class="dot" style="background:${hex}"></span><span><strong>${esc(pname)}</strong><code>${hex}</code><small>${esc(use)}</small></span></div>`).join('')}</div>
  ${tocBlock()}

${brandSection()}
${colorSection()}
${typeSection()}
${sections}

${logoRulesSection()}
${misuseSection()}
${mascotSection(files)}
${stylesSection()}

  <section class="kind" id="ikonlar"><div class="kind-head"><h2>Uygulama ve web ikonları</h2><p>icons/${ART === 'mascot' ? ' · uygulama ikonlarında maskot' : ''}</p></div>
    ${webIconsStrip()}${appIconsStrip(has)}</section>

  <section class="kind" id="sosyal"><div class="kind-head"><h2>Sosyal görseller</h2><p>${esc(socialNote())}</p></div>
    <div class="og">${social}</div></section>

  <section class="kind join"><div class="kind-head"><h2>E-posta imzası</h2><p>email/ · görseller ${esc(BRAND.email.base)} adresine yüklenmeli</p></div>
    <div class="strip">
      <figure><img src="email/${KIT.emailLogo}" height="40" alt="${name}"><figcaption>${KIT.emailLogo} · 40 px gösterim</figcaption></figure>
      <figure><img src="email/${KIT.emailMark}" width="48" height="48" alt=""><figcaption>${KIT.emailMark}</figcaption></figure>
      <figure><a href="email/signature.html">signature.html</a><figcaption>HTML imza şablonu</figcaption></figure>
    </div></section>

${applicationsSection()}
${filesSection(files)}

  <footer>Bu sayfa <code>scripts/build.mjs</code> tarafından üretilir; elle düzenlemeyin. Yeniden üretmek için: <code>cd scripts &amp;&amp; npm i &amp;&amp; npm run build</code></footer>
</main>
</body>
</html>
`;
}
