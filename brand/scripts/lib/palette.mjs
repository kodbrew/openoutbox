// Brand colours (by role) and the eight colour variants. Values come from brand.config.mjs.
import { BRAND } from '../brand.config.mjs';

/** The six roles the generator relies on. A brand may add more palette keys (usable as fixed fills in the mark). */
export const ROLES = ['ink', 'paper', 'accent', 'muted', 'accentInk', 'white'];
for (const r of ROLES) if (!BRAND.palette[r]) throw new Error(`palette.${r} is missing`);
for (const [k, c] of Object.entries(BRAND.palette)) if (!/^#[0-9A-F]{6}$/i.test(c?.hex ?? '')) throw new Error(`palette.${k}.hex missing or not #RRGGBB`);

/** palette key → HEX: the six roles plus every extra brand colour. */
export const COLORS = Object.fromEntries(Object.entries(BRAND.palette).map(([k, c]) => [k, c.hex]));
/** Extra brand colours (palette keys beyond the six roles), in config order. */
export const EXTRA_KEYS = Object.keys(BRAND.palette).filter((k) => !ROLES.includes(k));

/** Tones on dark grounds (brand.config.mjs → onDark: palette keys); default paper body, the accent itself. */
export const DARK = { body: COLORS[BRAND.onDark?.body] ?? COLORS.paper, accent: COLORS[BRAND.onDark?.accent] ?? COLORS.accent };

// body: artwork colour · accent: fill of the mark's accent (null = one-colour variant: the mark's mono artwork)
// bg: ground (null = transparent). The variant NAMES are fixed across every kit; "ink" means the dark role.
export const VARIANTS = {
  'color': { body: COLORS.ink, accent: COLORS.accent, bg: null },
  'color-on-dark': { body: DARK.body, accent: DARK.accent, bg: null },
  'black': { body: COLORS.ink, accent: null, bg: null },
  'white': { body: COLORS.white, accent: null, bg: null },
  'black-on-white': { body: COLORS.ink, accent: null, bg: COLORS.white },
  'white-on-black': { body: COLORS.white, accent: null, bg: COLORS.ink },
  'color-on-white': { body: COLORS.ink, accent: COLORS.accent, bg: COLORS.white },
  'color-on-ink': { body: DARK.body, accent: DARK.accent, bg: COLORS.ink },
};

export const VARIANT_NAMES = Object.keys(VARIANTS);
/** Single-colour variants draw the mark's mono artwork in the body colour. */
export const isMono = (variant) => !VARIANTS[variant].accent;

function luminance(hex) {
  const [r, g, b] = hex.match(/[0-9a-f]{2}/gi).map((h) => {
    const c = parseInt(h, 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/** WCAG 2 contrast ratio. */
export function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

/** Text roles must stay readable on paper (WCAG AA, 4.5:1). Called by every build. */
export function assertContrast(colors = COLORS) {
  for (const role of ['accentInk', 'ink']) {
    const ratio = contrast(colors[role], colors.paper);
    if (ratio < 4.5) throw new Error(`${role} on paper contrast ${ratio.toFixed(2)}:1 is below 4.5:1`);
  }
  return contrast(colors.accentInk, colors.paper);
}
