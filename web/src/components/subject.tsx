import type { ReactNode } from 'react'
import { useIsAdmin } from '@/lib/session'
import type { Message } from '@/lib/types'
import { Th, Td } from './table'

// The subject preview in the message list. The server sends the first 40 characters to admins only, with one audit row
// per list; viewers get no field. The role check here only keeps the column out of a viewer's table.

/** The server sends at most this many characters; a preview this long was probably cut. */
const PREVIEW_LENGTH = 40

export const messagesIntro = (admin: boolean) =>
  admin
    ? 'Every message with its status and events, newest first. Addresses and bodies are not listed; the subject shows its first 40 characters, and each list you load is written to the audit log.'
    : 'Every message with its status and events, newest first. Subjects, addresses and bodies are not listed.'

export function SubjectHeader() {
  return useIsAdmin() ? <Th>Subject</Th> : null
}

/** The row's title for admins. `link` makes the text the link to the message; a message without a subject has words too. */
export function SubjectCell({ m, link }: { m: Pick<Message, 'subject_preview' | 'addresses_reduced'>; link: (text: ReactNode) => ReactNode }) {
  if (!useIsAdmin()) return null
  const s = m.subject_preview
  return (
    <Td cell="title" className="min-w-40 text-[13px]">
      {s ? (
        <span className="text-ink @max-2xl/table:font-medium" data-subject>
          {link(s.length >= PREVIEW_LENGTH ? s + '…' : s)}
        </span>
      ) : (
        <span className="text-muted" title={m.addresses_reduced ? 'Cleared with the addresses' : undefined}>
          {link(m.addresses_reduced ? 'Subject cleared' : 'No subject')}
        </span>
      )}
    </Td>
  )
}
