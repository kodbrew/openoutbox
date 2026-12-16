// Message detail wording that depends on what a role may see.

/** Shown under a message's tags: anyone with panel access reads them. */
export const TAGS_HINT = 'Every panel user sees tags. Keep personal data out of them.'

/** Why a failed or rejected event shows no detail: it can echo an address, so it is read with the audited content. */
export function hiddenDetailNote(admin: boolean) {
  return admin
    ? 'The error detail can contain an address: it is under Error details when you show the content (logged).'
    : 'The error detail can contain an address: admins see it with the content.'
}
