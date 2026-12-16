// The MAIL FROM setting of a sender domain: the custom MAIL FROM domain is <label>.<domain>, or none.
// The server checks the same rules (internal/domains ValidMailFromLabel).

export const DEFAULT_MAIL_FROM_LABEL = 'send'

/** `<label>.<domain>`, or '' when the label is '' (no custom MAIL FROM). */
export const mailFromFor = (domain: string, label: string) => (label ? `${label}.${domain}` : '')

/** Why label cannot be a MAIL FROM label of domain, or '' when it can. */
export function mailFromLabelError(domain: string, label: string): string {
  if (!label) return 'Enter a label, or turn the custom MAIL FROM off.'
  if (label.includes('.')) return 'One label only, without dots: the MAIL FROM domain is always directly under this domain.'
  if (label.length > 63) return 'At most 63 characters.'
  if (!/^[a-z0-9-]+$/.test(label)) return 'Lowercase letters, digits and hyphens only.'
  if (label.startsWith('-') || label.endsWith('-')) return 'It cannot start or end with a hyphen.'
  if (label.length + 1 + domain.length > 253) return 'The whole name would be longer than 253 characters.'
  return ''
}

/** True when the identity's MAIL FROM is not what the setting asks for (a manual domain's existing identity). */
export const mailFromDiffers = (d: { domain: string; mail_from: string; mail_from_label: string; ses_identity: boolean }) =>
  d.ses_identity && d.mail_from !== mailFromFor(d.domain, d.mail_from_label)
