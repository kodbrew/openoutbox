import type { Overlap } from '@/lib/senders'
import { Mono } from './ui/misc'

/**
 * Rules that match an address reserved for another application. side "rules": this application's rules (it cannot
 * send from those addresses); "reserved": other applications' rules over this application's reserved addresses.
 */
export function OverlapNote({ overlaps, side }: { overlaps: Overlap[]; side: 'rules' | 'reserved' }) {
  if (overlaps.length === 0) return null
  return (
    <div className="border-t border-rule px-4 py-3" data-overlaps={side}>
      <p className="text-[12.5px] font-medium text-ink">
        {side === 'rules' ? 'Reserved for other applications' : 'Also matched by other applications'}
      </p>
      <ul className="mt-1 space-y-1 text-[12.5px] text-ink-2">
        {overlaps.map((o) => (
          <li key={`${o.app} ${o.rule} ${o.address}`}>
            {side === 'rules' ? (
              <>
                <Mono>{o.rule}</Mono> matches <Mono>{o.address}</Mono>, reserved for <Mono>{o.owner}</Mono>: this application
                cannot send from it.
              </>
            ) : (
              <>
                <Mono>{o.address}</Mono> matches the rule <Mono>{o.rule}</Mono> of <Mono>{o.app}</Mono>; it still sends only
                from here.
              </>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}
