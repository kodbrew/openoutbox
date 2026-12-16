import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BRAND } from '../brand.config.mjs';
import { COLORS, DARK } from '../lib/palette.mjs';
import { loadFonts } from '../lib/type.mjs';
import { SOCIAL, SLOGAN, LANGS, KINDS, STYLE, sloganLayout, sloganLines, logoLayout, urlLayout, taglineLayout, artLayout, buildSocial } from '../lib/social.mjs';
import { pngSize } from '../lib/raster.mjs';

const fonts = await loadFonts();
const files = Object.fromEntries(buildSocial(fonts).map((e) => [e.path, e.data]));

test('slogan copy comes from brand.config.mjs as [lead, accent, tail] in TR and EN', () => {
  assert.deepEqual(SLOGAN, BRAND.slogan);
  assert.deepEqual(LANGS, ['tr', 'en']);
  for (const lang of LANGS) assert.equal(SLOGAN[lang].length, 3, lang);
});

test('slogan lines keep every word; two lines break after the first comma with the accent on line 2', () => {
  for (const lang of LANGS) {
    const flat = (lines) => lines.map((l) => l.map(([t]) => t).join('')).join(' ').replace(/\s+/g, ' ').trim();
    assert.equal(flat(sloganLines(lang, 1)), SLOGAN[lang].join('').replace(/\s+/g, ' ').trim(), lang);
    if (STYLE.lines !== 2) continue;
    const lines = sloganLines(lang, 2);
    assert.equal(lines.length, 2);
    assert.equal(flat(lines), SLOGAN[lang].join('').replace(/\s+/g, ' ').trim(), lang);
    assert.ok(lines[0][0][0].endsWith(','), lang);
    assert.ok(lines[1].some(([t, accent]) => accent && t === SLOGAN[lang][1]), `${lang}: accent run on line 2`);
  }
});

test('canvas sizes', () => {
  assert.deepEqual([SOCIAL.og.w, SOCIAL.og.h, SOCIAL.x.w, SOCIAL.x.h, SOCIAL.linkedin.w, SOCIAL.linkedin.h], [1200, 630, 1500, 500, 1128, 191]);
});

for (const lang of LANGS)
  for (const kind of KINDS)
    test(`${kind}-${lang} slogan fits the safe area and stays legible`, () => {
      const L = sloganLayout(fonts, lang, kind), s = SOCIAL[kind].safe;
      assert.equal(L.lines.length, kind === 'linkedin' ? 1 : STYLE.lines);
      assert.ok(L.x >= s.x - 1e-6 && L.x + L.width <= s.x + s.w + 1e-6, `${kind}-${lang}: ${L.x}..${L.x + L.width} vs ${s.x}..${s.x + s.w}`);
      assert.ok(L.top >= s.y - 1e-6 && L.bottom <= s.y + s.h + 1e-6, `slogan ${L.top}..${L.bottom} vs ${s.y}..${s.y + s.h}`);
      assert.ok(L.size >= 24, `${kind}-${lang}: slogan shrank to ${L.size}px — shorten it`);
    });

test('safe areas avoid the profile-photo overlays', () => {
  assert.ok(SOCIAL.x.safe.x >= 400);        // X: avatar (~335 px wide at 1500 px) overlaps bottom-left
  assert.ok(SOCIAL.linkedin.safe.x >= 280); // LinkedIn: page logo overlaps left
});

test('social files exist with exact pixel sizes, no <text>, and SVGs link raster art instead of embedding it', () => {
  const expect = {
    'social/og-tr.png': [1200, 630], 'social/og-en.png': [1200, 630], 'social/og-default.png': [1200, 630],
    'social/x-header-tr.png': [1500, 500], 'social/x-header-en.png': [1500, 500],
    'social/linkedin-cover-tr.png': [1128, 191], 'social/linkedin-cover-en.png': [1128, 191],
  };
  for (const [p, [w, h]] of Object.entries(expect)) assert.deepEqual(pngSize(files[p]), { width: w, height: h }, p);
  for (const p of Object.keys(files).filter((p) => p.endsWith('.svg'))) {
    const svg = files[p].toString();
    assert.doesNotMatch(svg, /<text|data:image/, p);
    for (const [, href] of svg.matchAll(/<image[^>]*href="([^"]+)"/g)) assert.match(href, new RegExp(`^\\.\\./mascot/${BRAND.mascot.prefix}-${STYLE.mascotPose}-\\d+\\.png$`), p);
  }
  assert.equal(Object.keys(files).length, 13);
  assert.ok(files['social/og-default.png'].equals(files['social/og-tr.png']));
});

test('the accent run is drawn as configured (accent text, or ink on an accent highlight); the rest is paper', () => {
  for (const p of ['social/og-tr.svg', 'social/x-header-en.svg', 'social/linkedin-cover-tr.svg']) {
    const svg = files[p].toString();
    if (STYLE.accent === 'highlight') assert.match(svg, new RegExp(`<rect[^>]*rx="[^"]+" fill="${DARK.accent}"`, 'i'), p);
    else assert.match(svg, new RegExp(`<path d="[^"]+" fill="${DARK.accent}"`, 'i'), p);
    assert.match(svg, new RegExp(`fill="${DARK.body}"`, 'i'), p);
  }
});

test('OG domain (and tagline) sit inside the safe area, below the slogan', () => {
  const u = urlLayout(fonts), s = SOCIAL.og.safe, A = artLayout('og');
  assert.ok(u.right <= s.x + s.w && u.bottom <= s.y + s.h + 8, JSON.stringify({ right: u.right, bottom: u.bottom }));
  for (const lang of LANGS) {
    const L = sloganLayout(fonts, lang, 'og');
    assert.ok(u.top > L.bottom, `${lang}: domain overlaps the slogan`);
    if (!BRAND.tagline) continue;
    const t = taglineLayout(fonts, lang);
    assert.ok(t.top > L.bottom && t.bottom < u.top, `${lang}: tagline between slogan and domain`);
    if (A) assert.ok(t.right < A.fig.x1, `${lang}: tagline clear of the art`);
  }
});

for (const kind of KINDS)
  test(`${kind}: logo inside the safe area; slogan clear of the logo and the hero art`, () => {
    const s = SOCIAL[kind].safe, g = logoLayout(fonts, kind), A = artLayout(kind);
    assert.ok(g.x >= s.x - 1e-6 && g.x + g.w <= s.x + s.w + 1e-6 && g.y >= s.y - 1e-6 && g.y + g.h <= s.y + s.h + 1e-6, `logo ${JSON.stringify(g)}`);
    if (A) assert.ok(A.fig.x1 >= s.x && A.fig.x2 <= s.x + s.w && A.fig.y1 >= s.y - 1e-6 && A.fig.y2 <= s.y + s.h + 1e-6, `art ${JSON.stringify(A.fig)}`);
    for (const lang of LANGS) {
      const L = sloganLayout(fonts, lang, kind);
      assert.ok(L.top >= g.y + g.h || L.x >= g.x + g.w, `${lang}: slogan overlaps the logo`);
      if (A) assert.ok(L.right < A.fig.x1, `${lang}: slogan overlaps the art`);
    }
  });
