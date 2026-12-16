// Small helpers shared by the guide sections of preview.html.
export const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
export const tr = (v) => String(v).replace('.', ','); // Turkish decimal comma

/** A guide section; `join` keeps it on the previous printed page instead of starting a new one. */
export const section = ({ id, title, note = '', body, join = false, cls = '' }) =>
  `<section class="kind${join ? ' join' : ''}${cls ? ` ${cls}` : ''}"${id ? ` id="${id}"` : ''}><div class="kind-head"><h2>${title}</h2>${note ? `<p>${note}</p>` : ''}</div>${body}</section>`;

// Turkish percentage with the possessive suffix of the spoken number: pctOf(70) → "%70’i", pctOf(36) → "%36’sı".
const ONES = { 1: 'i', 2: 'si', 3: 'ü', 4: 'ü', 5: 'i', 6: 'sı', 7: 'si', 8: 'i', 9: 'u' };
const TENS = { 1: 'u', 2: 'si', 3: 'u', 4: 'ı', 5: 'si', 6: 'ı', 7: 'i', 8: 'i', 9: 'ı', 0: 'ü' };
export function pctOf(value) {
  const v = Math.round(value);
  const suffix = v === 0 ? 'ı' : v % 10 ? ONES[v % 10] : TENS[Math.floor(v / 10) % 10];
  return `%${v}’${suffix}`;
}
