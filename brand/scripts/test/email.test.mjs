import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { loadFonts } from '../lib/type.mjs';
import { buildEmail, EMAIL_BASE, LOGO_DISPLAY_H } from '../lib/email.mjs';
import { KIT, RETINA } from '../lib/names.mjs';
import { pngSize, pngToRgba } from '../lib/raster.mjs';

const fonts = await loadFonts();
const out = Object.fromEntries(buildEmail(fonts).map((e) => [e.path, e.data]));
const LOGO = `email/${KIT.emailLogo}`, MARK = `email/${KIT.emailMark}`;
const reEscape = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

test('email assets are complete and sized for 2x', () => {
  assert.deepEqual(Object.keys(out).sort(), [LOGO, MARK, 'email/signature.html'].sort());
  assert.ok(KIT.emailLogo.endsWith(`-logo-email${RETINA}.png`) && RETINA === '@' + '2x');
  assert.equal(pngSize(out[LOGO]).height, 2 * LOGO_DISPLAY_H);
  assert.deepEqual(pngSize(out[MARK]), { width: 96, height: 96 });
});

test('email pngs are opaque (dark-mode safe)', () => {
  for (const p of [LOGO, MARK]) {
    const { width, height, data } = pngToRgba(out[p]);
    for (const [x, y] of [[0, 0], [width - 1, 0], [0, height - 1], [width - 1, height - 1]])
      assert.equal(data[(y * width + x) * 4 + 3], 255, `${p} corner ${x},${y}`);
  }
});

test('email logo is legible at its 40px display height', () => {
  // The mark must fill at least half of the image height (the white ground is only a dark-mode guard).
  const { width, height, data } = pngToRgba(out[LOGO]);
  let top = height, bottom = 0;
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
    const i = (y * width + x) * 4;
    // any ink that clearly differs from the white ground (light mark colours count too)
    if (Math.max(255 - data[i], 255 - data[i + 1], 255 - data[i + 2]) > 64) { top = Math.min(top, y); bottom = Math.max(bottom, y); }
  }
  assert.ok((bottom - top) / height >= 0.5, `ink spans ${bottom - top}/${height}`);
});

test('signature uses absolute https image urls at 1x display size', () => {
  const html = out['email/signature.html'].toString();
  assert.match(EMAIL_BASE, /^https:\/\/.+\/$/);
  assert.match(html, new RegExp(`src="${reEscape(EMAIL_BASE + KIT.emailLogo)}"`));
  assert.match(html, new RegExp(`height="${LOGO_DISPLAY_H}"`));
  assert.doesNotMatch(html, /<svg|<style|class=/);
  for (const field of ['Ad Soyad', 'Unvan', '+90 5xx xxx xx xx', BRAND.site.domain, BRAND.slogan.tr.join('')]) assert.ok(html.includes(field), field);
});

test('signature phone link is an obvious placeholder and the comment says to edit it', () => {
  const html = out['email/signature.html'].toString();
  assert.match(html, /href="tel:\+905x+"/);
  assert.match(html.split('-->')[0], /tel:/);
});
