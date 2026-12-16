// E-mail signature assets: opaque PNGs (dark-mode safe) and a table-based HTML template.
import { BRAND } from '../brand.config.mjs';
import { COLORS } from './palette.mjs';
import { X, markSvg } from './mark.mjs';
import { logoSvg } from './lockups.mjs';
import { KIT } from './names.mjs';
import { svgToPng, pngSize } from './raster.mjs';

export const EMAIL_BASE = BRAND.email.base;
export const LOGO_DISPLAY_H = 40;
// The white ground only guards against dark-mode inversion; spacing comes from the table, so the pad is tight.
export const LOGO_PAD = 0.4 * X;
const MARK_PX = 96;

function signatureHtml(logoW) {
  const t = 'font-family:Arial, Helvetica, sans-serif;';
  const link = `color:${COLORS.ink};text-decoration:none;`;
  const { url, domain } = BRAND.site;
  return `<!--
  ${BRAND.name} e-posta imzası
  1. "Ad Soyad", "Unvan" ve telefon alanlarını düzenleyin. Telefonu iki yerde değiştirin:
     görünen metinde ve tel: bağlantısında (href="tel:+905xxxxxxxxx").
  2. Görseller ${EMAIL_BASE} adresinde yayında olmalı (e-posta istemcileri göreli yol ve SVG desteklemez).
  3. HTML'i e-posta istemcinizin imza ayarına yapıştırın.
-->
<table cellpadding="0" cellspacing="0" border="0" role="presentation" style="${t}color:${COLORS.ink};border-collapse:collapse;">
  <tr>
    <td style="padding:0 0 12px 0;">
      <a href="${url}" style="${link}"><img src="${EMAIL_BASE}${KIT.emailLogo}" width="${logoW}" height="${LOGO_DISPLAY_H}" alt="${BRAND.name}" style="display:block;border:0;outline:none;"></a>
    </td>
  </tr>
  <tr><td style="${t}font-size:14px;line-height:20px;font-weight:bold;color:${COLORS.ink};">Ad Soyad</td></tr>
  <tr><td style="${t}font-size:13px;line-height:18px;color:${COLORS.muted};">Unvan · ${BRAND.name}</td></tr>
  <tr>
    <td style="${t}padding:8px 0 0 0;font-size:13px;line-height:18px;color:${COLORS.ink};">
      <a href="tel:+905xxxxxxxxx" style="${link}">+90 5xx xxx xx xx</a>&nbsp;&nbsp;·&nbsp;&nbsp;<a href="${url}" style="${link}">${domain}</a>
    </td>
  </tr>
  <tr><td style="${t}padding:6px 0 0 0;font-size:12px;line-height:16px;color:${COLORS.muted};">${BRAND.slogan.tr.join('')}</td></tr>
</table>
`;
}

export function buildEmail(fonts) {
  const logo = svgToPng(logoSvg(fonts, 'color-on-white', { pad: LOGO_PAD }), { height: 2 * LOGO_DISPLAY_H });
  const mark = svgToPng(markSvg('color-on-white'), { width: MARK_PX });
  const { width, height } = pngSize(logo);
  const logoW = Math.round((width * LOGO_DISPLAY_H) / height);
  return [
    { path: `email/${KIT.emailLogo}`, data: logo },
    { path: `email/${KIT.emailMark}`, data: mark },
    { path: 'email/signature.html', data: signatureHtml(logoW) },
  ];
}
