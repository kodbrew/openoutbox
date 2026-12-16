// Application mock-ups: business card, website header, product footer, social profile, e-mail.
import { BRAND } from '../../brand.config.mjs';
import { KIT, MASCOT, mascotFile } from '../names.mjs';
import { mascotPreviewSize } from '../mascot.mjs';
import { esc, section } from './html.mjs';
import { sloganHtml } from './brand.mjs';

const svgOf = (el, v) => `svg/${el}/${KIT.file(el, v)}.svg`;

export const applicationsSection = () => {
  const name = esc(BRAND.name), domain = esc(BRAND.site.domain), A = BRAND.guide.apps;
  const slogan = esc(BRAND.slogan.tr.join(''));
  const year = new Date().getFullYear();
  const at = '@'; // contact strings are assembled so the source holds no literal address
  // optional copy (guide.apps.menu / cta: website mock-up) and hero art (mascot.heroPose, default the first pose)
  const menu = A.menu ?? ['Ürünler', 'Hakkımızda', 'İletişim'], cta = A.cta ?? ['Ürünleri gör', 'Hikâyemiz'];
  const heroPose = BRAND.mascot ? (BRAND.mascot.heroPose ?? MASCOT[0]) : null;
  const heroArt = heroPose ? `<img class="hero-art" src="${mascotFile(heroPose, mascotPreviewSize())}" alt="">` : '';

  const card = `<div class="app app-card"><div class="cap">Kartvizit · 85 × 55 mm</div><div class="bc-row">
  <div class="bc front"><img src="${svgOf('logo', 'color-on-dark')}" alt="${name}"><span class="tag">${slogan}</span></div>
  <div class="bc back"><img src="${svgOf('mark', 'color')}" alt="">
    <div><div class="name">Ad Soyad</div><div class="role">${esc(A.role)} · ${name}</div></div>
    <div class="contact">+90 5xx xxx xx xx<br>${A.email === null ? '' : `${esc(A.email ?? `ad${at}${BRAND.site.domain}`)}<br>`}${domain}</div></div>
</div></div>`;

  const web = `<div class="app app-web"><div class="cap">Web sitesi</div><div class="browser">
  <div class="bar"><i></i><i></i><i></i><span class="url">${domain}</span></div>
  <div class="site"><nav><img src="${svgOf('logo', 'color')}" alt="${name}"><div class="menu">${menu.map((m) => `<span>${esc(m)}</span>`).join('')}</div><span class="btn">${esc(A.contact ?? 'Bize yazın')}</span></nav>
    <div class="hero-row"><div class="hero"><div class="eyebrow">${esc(A.eyebrow)}</div><h3>${sloganHtml()}</h3><p>${esc(A.hero)}</p>
      <div class="ctas">${cta.map((c, i) => `<span class="btn${i ? ' ghost' : ''}">${esc(c)}</span>`).join('')}</div></div>${heroArt}</div></div>
</div></div>`;

  // Company kits show their own endorsement. Product kits show the product's logo and name the company; the
  // company's endorsement file (BRAND.company.endorsement) lives in the company kit, so it is named, not linked.
  const C = BRAND.company;
  const sign = (v) => BRAND.endorsement
    ? `<img src="${svgOf('endorsement', v)}" alt="${esc(BRAND.endorsement.label)} ${name}">`
    : `<img src="${svgOf('logo', v)}" alt="${name}">`;
  const by = !BRAND.endorsement && C ? ` · Bir ${esc(C.name)} ürünü` : '';
  const footer = `<div class="app app-footer"><div class="cap">Ürün footer’ı${BRAND.endorsement ? ` · “${esc(BRAND.endorsement.label)} ${name}”` : C?.endorsement ? ` · çatı imzası: ${esc(C.endorsement.split('/').pop())}` : ''}</div>
  <div class="fstrip l"><span>${esc(A.product)} © ${year}${by} · Gizlilik · Şartlar</span>${sign('color')}</div>
  <div class="fstrip d"><span>${esc(A.product)} © ${year}${by} · Destek</span>${sign('color-on-dark')}</div></div>`;

  const social = `<div class="app app-social"><div class="cap">Sosyal profil · X / LinkedIn</div><div class="profile">
  <img class="cover" src="social/x-header-tr.png" alt="">
  <div class="who"><div class="avatar"><img src="png/mark/${KIT.file('mark', 'color-on-ink')}-256.png" alt=""></div>
    <div class="nm">${name}</div><div class="handle">${BRAND.social.handle ? `${at}${esc(BRAND.social.handle)}` : esc(BRAND.site.domain)}</div><p class="bio">${slogan} ${esc(A.bio)}</p></div>
</div></div>`;

  const mail = `<div class="app app-mail"><div class="cap">E-posta imzası</div><div class="mail">
  <div class="meta2">Kime: ortak${at}ornek.com · Konu: Haftalık güncelleme</div>
  <p>Merhaba,</p><p>${esc(A.mailBody)}</p>
  <div class="sig"><img src="email/${KIT.emailLogo}" alt="${name}"><div class="n">Ad Soyad</div><div class="r">Unvan · ${name}</div><div class="c">+90 5xx xxx xx xx · ${domain}</div><div class="s">${slogan}</div></div>
</div></div>`;

  return section({
    id: 'uygulamalar',
    title: 'Uygulama örnekleri',
    note: 'kitteki dosyalarla, gerçek boyuta yakın maketler',
    body: `<div class="apps">${card}${web}<div class="g2">${social}${mail}</div>${footer}</div>`,
  });
};
