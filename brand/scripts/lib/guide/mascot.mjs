// Optional product sections of the guide: the mascot (illustrated poses + rules) and the illustration styles.
// Copy comes from brand.config.mjs → mascot { name, intro, rules, where } and styles { title, note, hint, items }.
import { BRAND } from '../../brand.config.mjs';
import { mascotFile, styleFile, KIT } from '../names.mjs';
import { mascotPreviewSize } from '../mascot.mjs';
import { esc, section } from './html.mjs';

export const mascotSection = (files) => {
  const M = BRAND.mascot;
  if (!M) return '';
  const show = (pose) => mascotFile(pose, mascotPreviewSize()); // the smallest file keeps preview.html and the PDF light
  const cards = M.poses.map(([pose, label, use]) => {
    const img = `<img src="${show(pose)}" alt="${esc(M.name)} · ${esc(label)}" class="pose">`;
    const links = M.sizes.map((px) => [px, mascotFile(pose, px)]).filter(([, f]) => files.includes(f)).map(([px, f]) => `<a href="${f}" download>${px}</a>`).join('');
    return `<div class="card"><div class="swatches"><div class="bg light">${img}</div><div class="bg dark">${img}</div><div class="bg checker">${img}</div></div>` +
      `<div class="meta"><strong>${esc(label)} <span class="mono">${esc(`${M.prefix}-${pose}`)}</span></strong><span class="links">${links}</span></div><p class="use">${esc(use)}</p></div>`;
  }).join('');
  const where = M.where ?? [
    ['Logo, favicon, küçük boylar, tek renk baskı', 'vektör simge (svg/mark, svg/mark-small)'],
    ['Karşılama, boş ekran, bekleme, büyük illüstrasyon', 'maskot pozu (mascot/)'],
    ['Uygulama ikonu', BRAND.appIconArt === 'mascot' ? 'maskot (appIconArt: mascot)' : 'vektör simge (appIconArt: vector)'],
    ['Sosyal görsel', BRAND.social?.art === 'mascot' ? 'maskot (social.art: mascot)' : 'logo ve slogan'],
  ];
  return section({
    id: 'maskot',
    title: `Maskot · ${esc(M.name)}`,
    note: `illüstrasyon, şeffaf PNG · ${M.sizes.join(' / ')} px`,
    body: `${M.intro ? `<p class="intro">${esc(M.intro)}</p>` : ''}
    <div class="grid mascot">${cards}</div>
    <div class="g2 sp">
      <div class="box"><div class="lbl">Kurallar</div><ul class="rules">${(M.rules ?? []).map((r) => `<li>${esc(r)}</li>`).join('')}</ul></div>
      <div class="box"><div class="lbl">Simge mi, maskot mu?</div><table class="mini"><tbody>${where.map(([a, b]) => `<tr><td>${esc(a)}</td><td>${esc(b)}</td></tr>`).join('')}</tbody></table>
        <div class="pairup"><img src="svg/mark/${KIT.file('mark', 'color-on-dark')}.svg" alt=""><img src="${show(M.poses[0][0])}" alt=""></div></div>
    </div>`,
  });
};

export const stylesSection = () => {
  const S = BRAND.styles;
  if (!S) return '';
  return section({
    id: 'stiller',
    title: esc(S.title ?? 'Çizim stilleri'),
    note: esc(S.note ?? `örnek görseller · ${S.width} px`),
    body: `<div class="styles">${S.items.map(([id, name, , desc], i) => `<figure class="style"><img src="${styleFile(id)}" alt="${esc(name)}">` +
      `<figcaption><b>${esc(name)}</b>${i === 0 ? ' <i class="badge">varsayılan</i>' : ''}<code>${esc(id)}</code><span>${esc(desc)}</span></figcaption></figure>`).join('')}</div>
    ${S.hint ? `<p class="hint">${esc(S.hint)}</p>` : ''}`,
  });
};
