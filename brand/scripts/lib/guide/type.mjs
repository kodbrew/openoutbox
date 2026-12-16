// Typography section: a specimen per family, the type scale, rules and the web embed snippet.
import { BRAND } from '../../brand.config.mjs';
import { FAMILIES, FONT_ROLES, FONT_USE, TURKISH_FAMILIES, familyOf, weightOf } from '../type.mjs';
import { esc, section, tr } from './html.mjs';

export const WEIGHT = { 100: 'Thin', 200: 'ExtraLight', 300: 'Light', 400: 'Regular', 500: 'Medium', 600: 'SemiBold', 700: 'Bold', 800: 'ExtraBold', 900: 'Black' };
const cssFamily = (key) => `'${FAMILIES[key].name}'`;
const famKey = (role) => FONT_ROLES[role][0];
const slogan = BRAND.slogan.tr.join('');

/**
 * The type scale (brand.config.mjs → typeScale), in order. Each step: name, role (a fonts.roles key), size (px),
 * line height as `line` (px) or `lh` (ratio), letter spacing as `tracking` (em) or `ls` (px), optional `upper`,
 * and a sample ('slogan' = the TR slogan). Resolved here with family, weight, line (px) and ratio.
 */
export const TYPE_SCALE = BRAND.typeScale.map((s) => {
  if (!FONT_ROLES[s.role]) throw new Error(`typeScale ${s.name}: unknown font role "${s.role}"`);
  if ((s.line == null) === (s.lh == null)) throw new Error(`typeScale ${s.name}: give the line height as line (px) or lh (ratio)`);
  if (s.tracking != null && s.ls != null) throw new Error(`typeScale ${s.name}: give letter spacing as tracking (em) or ls (px), not both`);
  const [family, weight] = FONT_ROLES[s.role];
  const line = s.line ?? Math.round(s.size * s.lh);
  return { ...s, family, weight, line, ratio: s.lh ?? s.line / s.size, em: s.tracking ?? (s.ls ?? 0) / s.size, sample: s.sample === 'slogan' ? slogan : s.sample };
});
const sign = (v) => (v < 0 ? '−' : v > 0 ? '+' : '');
/** Size and line height as written in the guide and the README: "64/68" (px) or "64 / 1,05" (ratio). */
export const scaleSpec = (s) => (s.lh != null ? `${s.size} / ${tr(s.lh)}` : `${s.size}/${s.line}`);
/** Letter spacing as written in the guide and the README: "−0,03 em", "−1,5 px" or "0". */
export const lsSpec = (s) => {
  const v = s.ls ?? s.tracking ?? 0, unit = s.ls != null ? 'px' : 'em';
  return v ? `${sign(v)}${tr(Math.abs(v))} ${unit}` : '0';
};

const CHARSET = 'ABCÇDEFGĞHIİJKLMNOÖPRSŞTUÜVYZ abcçdefgğhıijklmnoöprsştuüvyz 0123456789 .,:;!?&@#%₺()/';
const weightsOf = (fam) => [...new Set(Object.values(FONT_ROLES).filter(([f]) => f === fam).map(([, wt]) => wt))].sort((a, b) => a - b);
const turkish = new Set(TURKISH_FAMILIES);
const USE_LABEL = { wordmark: 'logo yazısı', heading: 'başlık', slogan: 'slogan', text: 'metin', tagline: 'alt satır', mono: 'kod ve etiket', domain: 'alan adı' };
const familyUse = (key) => FAMILIES[key].use ?? [...new Set(Object.entries(FONT_USE).filter(([, role]) => role && famKey(role) === key).map(([k]) => USE_LABEL[k]))].join(', ');
const familySample = (key) => FAMILIES[key].sample ?? (!turkish.has(key) ? BRAND.name : FONT_USE.mono && famKey(FONT_USE.mono) === key ? BRAND.site.domain : slogan);

const specimen = (key) => {
  const f = FAMILIES[key], family = cssFamily(key), weights = weightsOf(key), sample = familySample(key);
  return `<div class="box spec">
  <div class="spec-head"><div><div class="lbl">${esc(familyUse(key))}</div><h3 style="font-family:${family}">${esc(f.name)}</h3></div><div class="aa" style="font-family:${family};font-weight:${weights.at(-1)}">Aa</div></div>
  <div class="weights">${weights.map((wt) => `<div><span class="wt">${WEIGHT[wt]} ${wt}</span><span style="font-family:${family};font-weight:${wt}">${esc(sample)}</span></div>`).join('')}</div>
  ${turkish.has(key) ? `<p class="charset" style="font-family:${family}">${CHARSET}</p>
  <p class="tr-chars" style="font-family:${family}">Türkçe: ÇĞİÖŞÜ çğıöşü</p>`
    : `<p class="hint">${esc(f.name)} Türkçe harflerin hepsini içermez (ş Ş ğ Ğ İ). Yalnızca “${esc(BRAND.name)}” logo yazısı içindir; logo dosyalarında eğriye çevrilmiştir, başka metinde kullanmayın.</p>`}</div>`;
};

/** Google Fonts css2 query for the families used as web fonts (logo-only faces are outlined, so not needed). */
export const googleFontsQuery = () => Object.keys(FAMILIES).filter((key) => turkish.has(key))
  .map((key) => `family=${FAMILIES[key].name.replace(/ /g, '+')}:wght@${weightsOf(key).join(';')}`).join('&');

const bodyStep = TYPE_SCALE.find((s) => s.key === 'body') ?? TYPE_SCALE.find((s) => s.role === FONT_USE.text);
const SNIPPET = `<link rel="preconnect" href="https://fonts.googleapis.com">
<link rel="preconnect" href="https://fonts.gstatic.com" crossorigin>
<link rel="stylesheet" href="https://fonts.googleapis.com/css2?${googleFontsQuery()}&display=swap">

:root {
  --font-heading: ${cssFamily(famKey(FONT_USE.heading))}, ui-sans-serif, system-ui, sans-serif;
  --font-body: ${cssFamily(famKey(FONT_USE.text))}, ui-sans-serif, system-ui, sans-serif;${FONT_USE.mono ? `
  --font-mono: ${cssFamily(famKey(FONT_USE.mono))}, ui-monospace, monospace;` : ''}
}
body { font: ${weightOf(FONT_USE.text)} ${bodyStep?.size ?? 16}px/${+(bodyStep?.ratio ?? 1.5).toFixed(2)} var(--font-body); }
h1, h2, h3 { font-family: var(--font-heading); font-weight: ${weightOf(FONT_USE.heading)}; }${FONT_USE.mono ? `
code, .label { font-family: var(--font-mono); }` : ''}`;

/** brand.config.mjs → guide.typeRules (plain text), or rules derived from the font roles. */
const RULES = BRAND.guide.typeRules?.map(esc) ?? [
  `Başlıklar ${esc(familyOf(FONT_USE.heading))} <b>${WEIGHT[weightOf(FONT_USE.heading)]}</b>, sıkı harf aralığıyla.`,
  `Gövde metni ${esc(familyOf(FONT_USE.text))} <b>${WEIGHT[weightOf(FONT_USE.text)]}</b>${bodyStep ? `, ${bodyStep.size} px ve ${tr(+bodyStep.ratio.toFixed(2))} satır aralığı` : ''}.`,
  ...(FONT_USE.mono ? [`${esc(familyOf(FONT_USE.mono))} yalnızca kod, etiket, sürüm numarası ve teknik veriler için; paragraf yazmayın.`] : []),
  ...Object.keys(FAMILIES).filter((k) => !turkish.has(k)).map((k) => `${esc(FAMILIES[k].name)} yalnızca logo yazısında; Türkçe harfleri eksik olduğu için başlıkta ve metinde kullanmayın.`),
  `Vurgu için ağırlık veya ${esc(BRAND.palette.accentInk.name)} kullanın; italik ve altı çizili metin kullanmayın.`,
  'Başka yazı tipi eklemeyin; sistem fontu yalnızca e-posta gibi web fontu yüklenemeyen yerlerde (Arial) kullanılır.',
];

export const typeSection = () => section({
  id: 'tipografi',
  title: 'Tipografi',
  note: Object.keys(FAMILIES).map((k) => `${FAMILIES[k].name} (${familyUse(k)})`).join(' · '),
  body: `<div class="${Object.keys(FAMILIES).length > 2 ? 'g3' : 'g2'}">
    ${Object.keys(FAMILIES).map(specimen).join('\n')}
  </div>
  <div class="lbl sp">Yazı ölçeği <span>· boyut px / satır aralığı, harf aralığı</span></div>
  <div class="scale">${TYPE_SCALE.map((s) => `<div class="row"><div class="spec-t"><b>${esc(s.name)}</b>${esc(FAMILIES[s.family].name)} ${WEIGHT[s.weight]}<br>${scaleSpec(s)} · ${lsSpec(s)}${s.upper ? ' · büyük harf' : ''}</div>` +
    `<div class="sample" style="font-family:${cssFamily(s.family)};font-weight:${s.weight};--fs:${s.size}px;line-height:${+s.ratio.toFixed(4)};letter-spacing:${+s.em.toFixed(4)}em${s.upper ? ';text-transform:uppercase' : ''}">${esc(s.sample)}</div></div>`).join('')}</div>
  <div class="g2 sp">
    <div class="box"><div class="lbl">Kurallar</div><ul class="rules">${RULES.map((r) => `<li>${r}</li>`).join('')}</ul></div>
    <div class="box"><div class="lbl">Web’de kullanım</div><pre class="code">${esc(SNIPPET)}</pre><p class="hint">Türkçe için <code>latin-ext</code> alt kümesi gerekir (Google Fonts kendisi verir). Dosyalar kitte de var: <code>fonts/</code> (SIL Open Font License 1.1).</p></div>
  </div>`,
});
