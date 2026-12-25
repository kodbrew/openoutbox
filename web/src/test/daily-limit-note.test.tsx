import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { DailyLimitNote } from '@/routes/messages'
import type { Message } from '@/lib/types'

const html = (m: Partial<Message>) => renderToStaticMarkup(<DailyLimitNote m={{ recipient_count: 25, ...m } as Message} />)

describe('a message larger than the daily share', () => {
  it('says why it waits', () => {
    expect(html({ daily_share: 20 })).toContain('goes to 25 recipients, and the queue may send to 20 in 24 hours')
  })
  it('says nothing about any other message', () => {
    expect(html({})).toBe('')
  })
})
