// File guide: what lives where (with counts from the actual build) and which file to use for what.
import { BRAND } from '../../brand.config.mjs';
import { KIT, ELEMENTS } from '../names.mjs';
import { SMALL_BELOW } from '../mark.mjs';
import { esc, section } from './html.mjs';

const LOCKUP_NAMES = { 'mark': 'simge', 'mark-small': 'küçük simge', 'logo': 'yatay logo', 'logo-stacked': 'dikey logo', 'wordmark': 'yazı logo', 'endorsement': 'imza' };

export const filesSection = (files) => {
  const s = KIT.slug, BY = BRAND.endorsement, C = BRAND.company, M = BRAND.mascot;
  const FOLDERS = [
    ['svg', `Vektör logolar: ${ELEMENTS.map((e) => LOCKUP_NAMES[e]).join(', ')} · 8 renk varyantı`],
    ['png', 'Ekran için PNG’ler: simge 16–1024 px, logolar h32–h512'],
    ['icons', BRAND.surfaces?.mobile ? 'favicon, web uygulama ikonları, web manifest; app/ altında mobil uygulama ikonları' : 'favicon, uygulama ikonları, web manifest'],
    ['social', 'Open Graph, X ve LinkedIn kapakları (TR/EN)'],
    ['email', 'E-posta imzası görselleri ve HTML şablonu'],
    ...(M ? [['mascot', `${esc(M.name)} pozları, şeffaf PNG (${M.sizes.join(' / ')} px)`]] : []),
    ...(BRAND.styles ? [['styles', `${esc(BRAND.styles.title ?? 'Çizim stilleri')}: örnek görseller`]] : []),
  ];
  const NEEDS = [
    ['Web sitesi, uygulama, sunum (açık zemin)', `svg/logo/${s}-logo-color.svg`],
    ['Koyu zemin, koyu tema', `svg/logo/${s}-logo-color-on-dark.svg`],
    ...(ELEMENTS.includes('logo-stacked') ? [['Dar ve uzun alan, kapak, açılış ekranı', `svg/logo-stacked/${s}-logo-stacked-color.svg`]] : []),
    ...(BY ? [['Ürün footer’ı', `svg/endorsement/${s}-endorsement-color.svg`]] : C?.endorsement ? [[`Ürün footer’ı (${esc(C.name)} çatı imzası)`, C.endorsement]] : []),
    ['Profil fotoğrafı, avatar', `png/mark/${s}-mark-color-on-ink-1024.png`],
    ['Tek renk baskı, gravür, damga', `svg/*/${s}-*-black.svg · …-white.svg`],
    ['Zemini bilinmeyen yerler', '…-color-on-white · …-color-on-ink'],
    [`${SMALL_BELOW} px’ten küçük`, 'svg/mark-small/'],
    ...(M ? [['Karşılama, boş ekran, büyük illüstrasyon', `mascot/${M.prefix}-<poz>-<px>.png`]] : []),
    ['Link önizlemesi (og:image)', 'social/og-tr.png · social/og-en.png'],
    ['Matbaa, büyük baskı', 'her zaman SVG'],
  ];
  const fam = BRAND.fonts.families;
  const fontFiles = new Set(Object.values(BRAND.fonts.roles).map(([, , f]) => f)).size + Object.keys(fam).length;
  return section({
    id: 'dosyalar',
    title: 'Dosya rehberi',
    note: `${KIT.zip} içindekiler`,
    body: `<div class="files g2">
    <table><thead><tr><th>Klasör</th><th>İçerik</th><th>Adet</th></tr></thead><tbody>${FOLDERS.map(([dir, what]) =>
      `<tr><td><code>${dir}/</code></td><td>${what}</td><td>${files.filter((f) => f.startsWith(`${dir}/`)).length} dosya</td></tr>`).join('')}
      <tr><td><code>fonts/</code></td><td>${Object.values(fam).map((f) => esc(f.name)).join(', ')} + OFL lisansları</td><td>${fontFiles} dosya</td></tr></tbody></table>
    <table><thead><tr><th>İhtiyaç</th><th>Dosya</th></tr></thead><tbody>${NEEDS.map(([need, file]) => `<tr><td>${need}</td><td><code>${esc(file)}</code></td></tr>`).join('')}</tbody></table>
  </div>
  <p class="hint">Ayrıntılı kurallar ve yeniden üretme talimatı <code>README.md</code> içinde.</p>`,
  });
};
