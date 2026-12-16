// Logo rules (construction, clear space, minimum sizes, small sizes) and misuse examples.
import { BRAND } from '../../brand.config.mjs';
import { COLORS } from '../palette.mjs';
import { MARK, MARK_SMALL, X, SMALL_BELOW, markBBox, markGroup } from '../mark.mjs';
import { KIT, ELEMENTS } from '../names.mjs';
import { FONT_USE, familyOf } from '../type.mjs';
import { n } from '../frame.mjs';
import { esc, pctOf, section, tr } from './html.mjs';

const svgOf = (el, v = 'color') => `svg/${el}/${KIT.file(el, v)}.svg`;
// Optional guide shapes from the mark hook: `parts` (named shapes drawn dashed on the construction grid) and
// `clearShape` (the feature X is measured from, drawn dashed on the clear-space diagram). Each is path data or an
// object with path() (lib/shapes.mjs Ellipse).
const pathOf = (s) => (typeof s === 'string' ? s : s.path());

function constructionDiagram() {
  const g = MARK.grid, lines = [], step = g / 16, major = g / 4, sw = g / 32;
  for (let i = 0; i <= g + 1e-9; i += step) {
    const strong = Math.abs(i / major - Math.round(i / major)) < 1e-9, s = strong ? '#cfc8bb' : '#e7e2d8', w = (strong ? 0.09 : 0.05) * sw;
    lines.push(`<path d="M${n(i)} 0V${g}M0 ${n(i)}H${g}" stroke="${s}" stroke-width="${n(w)}"/>`);
  }
  const b = markBBox(MARK), cx = b.x + b.w / 2, cy = b.y + b.h / 2;
  const guide = Object.values(MARK.parts ?? {}).map((p) => `<path d="${pathOf(p)}" fill="none" stroke="${COLORS.ink}" stroke-width="${n(0.06 * sw)}" stroke-dasharray="${n(0.3 * sw)} ${n(0.2 * sw)}"/>`).join('');
  return `<svg viewBox="${-sw} ${-sw} ${g + 2 * sw} ${g + 2 * sw}" role="img" aria-label="Simge inşa ızgarası">
    <rect x="0" y="0" width="${g}" height="${g}" fill="#fff"/>${lines.join('')}
    <g opacity=".92">${markGroup(MARK, 'color')}</g>${guide}
    <rect x="${n(b.x)}" y="${n(b.y)}" width="${n(b.w)}" height="${n(b.h)}" fill="none" stroke="${COLORS.muted}" stroke-width="${n(0.12 * sw)}" stroke-dasharray="${n(0.5 * sw)} ${n(0.35 * sw)}"/>
    <path d="M${n(cx)} ${n(0.5 * sw)}V${n(g - 0.5 * sw)}M${n(0.5 * sw)} ${n(cy)}H${n(g - 0.5 * sw)}" stroke="${COLORS.accentInk}" stroke-width="${n(0.1 * sw)}" stroke-dasharray="${n(0.7 * sw)} ${n(0.4 * sw)}"/>
    <circle cx="${n(cx)}" cy="${n(cy)}" r="${n(0.35 * sw)}" fill="${COLORS.ink}"/></svg>`;
}

function clearSpaceDiagram() {
  const b = markBBox(MARK), side = Math.max(b.w, b.h), cx = b.x + b.w / 2, cy = b.y + b.h / 2, u = MARK.grid / 32;
  const box = { x: cx - side / 2 - X, y: cy - side / 2 - X, w: side + 2 * X, h: side + 2 * X };
  const vb = `${n(box.x - 2 * u)} ${n(box.y - 2 * u)} ${n(box.w + 4 * u)} ${n(box.h + 4 * u)}`;
  const inner = { x: cx - side / 2, y: cy - side / 2 };
  const label = (x, y) => `<text x="${n(x)}" y="${n(y)}" font-size="${n(2.2 * u)}" text-anchor="middle" fill="${COLORS.muted}" font-family="${familyOf(FONT_USE.mono ?? FONT_USE.text)}">X</text>`;
  const xShape = MARK.clearShape ? `<path d="${pathOf(MARK.clearShape)}" fill="none" stroke="${COLORS.accentInk}" stroke-width="${n(0.15 * u)}" stroke-dasharray="${n(0.5 * u)} ${n(0.3 * u)}"/>` : '';
  return `<svg viewBox="${vb}" role="img" aria-label="Koruma alanı şeması"><rect x="${n(box.x)}" y="${n(box.y)}" width="${n(box.w)}" height="${n(box.h)}" fill="#fff" stroke="${COLORS.muted}" stroke-width="${n(0.15 * u)}" stroke-dasharray="${n(0.6 * u)} ${n(0.4 * u)}"/>` +
    `<rect x="${n(inner.x)}" y="${n(inner.y)}" width="${n(side)}" height="${n(side)}" fill="none" stroke="${COLORS.accentInk}" stroke-width="${n(0.15 * u)}"/>` +
    markGroup(MARK, 'color') + xShape + label(box.x + X / 2, cy + 0.8 * u) + label(cx, box.y + X / 2 + 0.8 * u) + `</svg>`;
}

export const logoRulesSection = () => {
  const xPctMark = Math.round((X / markBBox(MARK).h) * 100);
  const M = BRAND.minSizes, BY = BRAND.endorsement, stacked = ELEMENTS.includes('logo-stacked');
  // pairs around the small-mark threshold, on light and on dark
  const sizes = SMALL_BELOW > 32 ? [16, 24, 32, SMALL_BELOW] : [16, 20, 24, 32];
  const pairs = (v) => sizes.map((px) =>
    `<figure><img src="${svgOf('mark', v)}" width="${px}" height="${px}" alt=""><img src="${svgOf('mark-small', v)}" width="${px}" height="${px}" alt=""><figcaption>${px} px${px < SMALL_BELOW ? ' · küçük' : ''}</figcaption></figure>`).join('');
  const legend = [`Izgara ${MARK.grid}×${MARK.grid} birim`, ...BRAND.mark.legend, `Küçük simge · ${MARK_SMALL.grid} px ızgara · ${BRAND.markSmall.legend}`];
  return section({
    id: 'logo-kurallari',
    title: 'Logo kuralları',
    note: 'inşa, koruma alanı, minimum boyut, küçük boy',
    body: `<div class="g2">
      <div class="box construct"><div class="lbl">İnşa ızgarası</div>${constructionDiagram()}
        <ul class="legend">${legend.map((l) => `<li>${esc(l)}</li>`).join('')}</ul></div>
      <div class="box clear"><div class="lbl">Koruma alanı</div>${clearSpaceDiagram()}
        <p>X = ${tr(n(X))} birim: ${esc(BRAND.mark.clearNote)}, yani simge yüksekliğinin yaklaşık ${pctOf(xPctMark)}. Simgenin çevresinde en az <b>X</b>, ${stacked ? 'yatay ve dikey logoda' : 'yatay logo'}${BY ? (stacked ? ', imzada' : ' ve imzada') : (stacked ? '' : 'da')} en az <b>1,5X</b> boş alan bırakın.</p></div>
    </div>
    <div class="lbl sp">Minimum boyutlar</div>
    <div class="strip minsize">
      <figure><img src="${svgOf('mark-small')}" width="${M.markPx}" height="${M.markPx}" alt=""><figcaption>Simge ≥ ${M.markPx} px · baskı ≥ ${M.markMm} mm</figcaption></figure>
      <figure><img src="${svgOf('logo')}" style="width:${M.logoPx}px;height:auto" alt=""><figcaption>Yatay logo ≥ ${M.logoPx} px · ≥ ${M.logoMm} mm</figcaption></figure>
      ${stacked ? `<figure><img src="${svgOf('logo-stacked')}" style="width:${M.stackedPx}px;height:auto" alt=""><figcaption>Dikey logo ≥ ${M.stackedPx} px · ≥ ${M.stackedMm} mm</figcaption></figure>` : ''}
      <figure><img src="${svgOf('wordmark')}" style="width:${M.wordmarkPx}px;height:auto" alt=""><figcaption>Yazı logo ≥ ${M.wordmarkPx} px · ≥ ${M.wordmarkMm} mm</figcaption></figure>
      ${BY ? `<figure><img src="${svgOf('endorsement')}" style="height:${M.endorsementTextPx + 2}px;width:auto" alt=""><figcaption>“${esc(BY.label)} ${esc(BRAND.name)}” ≥ ${M.endorsementTextPx} px yazı</figcaption></figure>` : ''}
    </div>
    <div class="lbl sp">Küçük boy <span>· her çiftte solda standart, sağda küçük simge; ${SMALL_BELOW} px altında küçük simgeyi kullanın</span></div>
    <div class="strip">${pairs('color')}</div>
    <div class="strip sp dark-strip">${pairs('color-on-dark')}</div>`,
  });
};

export const misuseSection = () => {
  const LOGO = svgOf('logo');
  const MISUSE = [
    ['Esnetmeyin, sıkıştırmayın', `<img src="${LOGO}" style="width:190px;height:20px" alt="">`],
    ['Döndürmeyin', `<img src="${LOGO}" style="height:28px;transform:rotate(-14deg)" alt="">`],
    ['Renkleri değiştirmeyin', `<img src="${LOGO}" style="height:28px;filter:hue-rotate(175deg) saturate(1.6)" alt="">`],
    ['Gölge ve efekt eklemeyin', `<img src="${LOGO}" style="height:28px;filter:drop-shadow(3px 4px 2px rgba(0,0,0,.45))" alt="">`],
    ['Koyu zeminde açık zemin sürümünü kullanmayın', `<img src="${LOGO}" style="height:28px" alt="">`, `background:${COLORS.ink}`],
    ['Karmaşık zeminde zeminsiz kullanmayın', `<img src="${LOGO}" style="height:28px" alt="">`, 'background:repeating-linear-gradient(45deg,#b8925a 0 9px,#6b4a2f 9px 18px)'],
    ['Simge ile yazının yerini değiştirmeyin', `<span class="swap"><img src="${svgOf('wordmark')}" style="height:21px" alt=""><img src="${svgOf('mark')}" style="height:40px" alt=""></span>`],
    ['Yazıyı başka fontla yazmayın', `<span class="swap"><img src="${svgOf('mark')}" style="height:40px" alt=""><span style="font:italic 700 26px Georgia,serif">${esc(BRAND.wrongSpellings[0])}</span></span>`],
  ];
  return section({
    id: 'yanlis-kullanim',
    title: 'Yanlış kullanım',
    note: 'logo dosyaları olduğu gibi kullanılır; değiştirmeyin',
    body: `<div class="misuse">
    <figure class="misuse-ok"><div class="mz"><img src="${LOGO}" style="height:28px" alt=""></div><figcaption><b>✓</b>Doğru: dosyayı olduğu gibi, uygun zeminde</figcaption></figure>
    ${MISUSE.map(([cap, inner, bg]) => `<figure class="misuse-item"><div class="mz"${bg ? ` style="${bg}"` : ''}>${inner}</div><figcaption><b>✕</b>${cap}</figcaption></figure>`).join('')}
  </div>`,
  });
};
