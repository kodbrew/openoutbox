// Table of contents + brand essence and voice (draft copy from brand.config.mjs → guide.essence).
import { BRAND } from '../../brand.config.mjs';
import { esc, section } from './html.mjs';

// House sections, plus the optional product sections (mascot, illustration styles) when the brand has them.
export const TOC = [
  ['marka', 'Marka özü ve ses tonu'],
  ['renk', 'Renk'],
  ['tipografi', 'Tipografi'],
  ['logo', 'Logo ve varyantlar'],
  ['logo-kurallari', 'Logo kuralları'],
  ['yanlis-kullanim', 'Yanlış kullanım'],
  ...(BRAND.mascot ? [['maskot', `Maskot · ${BRAND.mascot.name}`]] : []),
  ...(BRAND.styles ? [['stiller', BRAND.styles.title ?? 'Çizim stilleri']] : []),
  ['ikonlar', 'Uygulama ve web ikonları'],
  ['sosyal', 'Sosyal görseller ve e-posta'],
  ['uygulamalar', 'Uygulama örnekleri'],
  ['dosyalar', 'Dosya rehberi'],
];

export const tocBlock = () =>
  `<nav class="toc" aria-label="İçindekiler"><div class="lbl">İçindekiler</div><ol>${TOC.map(([id, t], i) =>
    `<li><a href="#${id}"><span>${String(i + 1).padStart(2, '0')}</span>${esc(t)}</a></li>`).join('')}</ol></nav>`;

/** The slogan with its accent run wrapped in <em> (styled in the accent-ink colour, never italic). */
export const sloganHtml = (lang = 'tr') => {
  const [lead, accent, tail] = BRAND.slogan[lang];
  return `${esc(lead)}<em>${esc(accent)}</em>${esc(tail)}`;
};

export const brandSection = () => {
  const E = BRAND.guide.essence;
  const name = esc(BRAND.name), C = BRAND.company;
  const company = C ? (C.endorsement ? ` Ürünlerin çatı imzası: “by ${esc(C.name)}” (<code>${esc(C.endorsement)}</code>).` : ` ${name}, ${esc(C.name)} tarafından yayımlanan bir projedir; kit kendi başına durur ve ${esc(C.name)} dosyalarına bağlantı vermez.`) : '';
  return section({
    id: 'marka',
    title: 'Marka özü ve ses tonu',
    note: E.draft ? '<span class="draft">Taslak · ekip tarafından düzenlenecek</span>' : '',
    body: `<div class="g3">
    <div class="box"><div class="lbl">Biz kimiz</div><p>${esc(E.who)}</p></div>
    <div class="box"><div class="lbl">Sözümüz</div><p class="promise">${sloganHtml()}</p><p class="promise-en">${sloganHtml('en')}</p><p>${esc(E.promiseNote)}</p></div>
    <div class="box"><div class="lbl">Değerlerimiz</div><ul class="vals">${E.values.map(([t, d]) => `<li><b>${esc(t)}</b>${esc(d)}</li>`).join('')}</ul></div>
  </div>
  <div class="lbl sp">Ses tonu</div>
  <div class="g4">${E.traits.map(([t, d]) => `<div class="box trait"><b>${esc(t)}</b><p>${esc(d)}</p></div>`).join('')}</div>
  <div class="g2 sp">
    <div class="box say"><div class="lbl">Böyle yazarız</div><ul>${E.say.map((s) => `<li>“${esc(s)}”</li>`).join('')}</ul></div>
    <div class="box dont"><div class="lbl">Böyle yazmayız</div><ul>${E.dont.map((s) => `<li>“${esc(s)}”</li>`).join('')}</ul></div>
  </div>
  <div class="box sp name-rule"><div class="lbl">İsim yazımı</div><p><b>${name}</b> her zaman bu şekilde yazılır; cümle başında da: “${name} ekibi…”. ${BRAND.wrongSpellings.map((w) => `<s>${esc(w)}</s>`).join(', ')} yazmayın.${BRAND.endorsement ? ` Ürünler kendi adıyla anılır; çatı imzası: “${esc(BRAND.endorsement.label)} ${name}”.` : company}</p></div>`,
  });
};
