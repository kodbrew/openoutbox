// Derived names used across the kit (all from BRAND.slug). Kept in one place so files and tests agree.
import { BRAND } from '../brand.config.mjs';

const slug = BRAND.slug;
// Retina suffix of the e-mail images. Built from parts on purpose: tools that mask e-mail-like strings
// would otherwise hide e-mail image names (slug + "-logo-email" + RETINA + ".png") behind a placeholder.
export const RETINA = '@' + '2x';

export const KIT = {
  slug,
  zip: `${slug}-brand-kit.zip`,
  pdf: `${slug}-brand-kit.pdf`,
  file: (element, variant, suffix = '') => `${slug}-${element}-${variant}${suffix}`,
  emailLogo: `${slug}-logo-email${RETINA}.png`,
  emailMark: `${slug}-mark-email${RETINA}.png`,
};

/**
 * Lockup elements of this kit, in preview order. `logo-stacked` exists when BRAND.stacked is set (mark centred over
 * the wordmark); the endorsement only when BRAND.endorsement is set (company kits).
 */
export const ELEMENTS = ['mark', 'mark-small', 'logo', ...(BRAND.stacked ? ['logo-stacked'] : []), 'wordmark', ...(BRAND.endorsement ? ['endorsement'] : [])];
export const LOCKUPS = ELEMENTS.filter((e) => !e.startsWith('mark'));

/** Optional product additions: illustrated mascot poses and illustration-style samples (written only when configured). */
export const MASCOT = (BRAND.mascot?.poses ?? []).map(([id]) => id);
export const mascotFile = (pose, px) => `mascot/${BRAND.mascot.prefix}-${pose}-${px}.png`;
export const styleFile = (id) => `styles/${id}.png`;
