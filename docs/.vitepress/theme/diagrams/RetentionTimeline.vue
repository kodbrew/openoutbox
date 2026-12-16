<script setup lang="ts">
// Retention: what is removed from a message, and from the suppression list, and when.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'

const ticks = [
  { x: 170, label: '7 days', detail: ['HTML, text, extra headers', 'and attachments removed'] },
  { x: 345, label: '30 days', detail: ['addresses become keyed', 'hashes, subject cleared;', 'domain and count stay'] },
  { x: 600, label: '13 months', detail: ['row and its events', 'deleted'] },
]
const supp = [
  { label: 'Hard bounce or complaint', w: 440, text: 'deleted 3 years after the last one', inside: true },
  { label: '3 soft bounces in a row', w: 60, text: 'suppressed for 7 days' },
  { label: 'Soft-bounce count', w: 110, text: 'forgotten after 30 quiet days' },
]
// Narrow drawing: a vertical list of steps. head: a section title.
const steps = [
  { head: 'A message, from when it was queued' },
  { when: 'Queued', lines: ['Kept whole while it is queued', 'or being sent.'] },
  { when: '7 days', lines: ['HTML, text, extra headers and', 'attachments removed.'] },
  { when: '30 days', lines: ['Addresses become keyed hashes,', 'the subject is cleared. Domain', 'and recipient count stay.'] },
  { when: '13 months', lines: ['The row and its events are', 'deleted.'] },
  { head: 'The suppression list' },
  { when: '7 days', lines: ['A temporary suppression (3 soft', 'bounces in a row) ends.'] },
  { when: '30 days', lines: ['A soft-bounce count with no new', 'bounce is forgotten.'] },
  { when: '3 years', lines: ['A permanent suppression is deleted,', 'counted from the last bounce or', 'complaint.'] },
]
let y = 0
const placed = steps.map((s) => {
  const top = y
  y += s.head ? 34 : 24 + (s.lines?.length ?? 0) * 17
  return { ...s, top }
})
const narrowH = y + 44
</script>

<template>
  <DgFigure label="Diagram: what retention removes, and when">
    <template #desc>
      <p>What retention removes, and when:</p>
      <ul>
        <li>A message is kept whole while it is queued or being sent.</li>
        <li>After 7 days, its HTML, text, extra headers and attachments are removed.</li>
        <li>After 30 days, its recipient and Reply-To addresses become keyed hashes and its subject is cleared. The recipient domain and count stay.</li>
        <li>After 13 months, the message row and its events are deleted.</li>
        <li>On the suppression list, a permanent suppression (hard bounce or complaint) is deleted 3 years after the address's last bounce or complaint. A temporary one, from 3 soft bounces in a row, ends after 7 days. A soft-bounce count with no new bounce for 30 days is forgotten.</li>
        <li>The job runs every hour on the leader, and deletes only with OPENOUTBOX_RETENTION set to on.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 356" style="max-width: 700px">
        <DgText :x="0" :y="18" strong :lines="['A message']" />
        <DgText :x="700" :y="18" anchor="end" :size="12" muted :lines="['counted from when it was queued']" />
        <DgBox :x="0" :y="30" :w="170" :h="36" :r="4" kind="accent" :size="13" :lines="['kept whole']" />
        <DgBox :x="170" :y="30" :w="175" :h="36" :r="0" :size="13" :lines="['no content']" />
        <DgBox :x="345" :y="30" :w="255" :h="36" :r="0" :size="13" :lines="['no content, no addresses']" />
        <circle class="ring" cx="624" cy="48" r="9" />
        <circle class="dot" cx="624" cy="48" r="4.5" />
        <DgText :x="640" :y="53" :size="13" :lines="['deleted']" />

        <DgText :x="0" :y="90" :size="13" strong :lines="['queued']" />
        <template v-for="t in ticks" :key="t.label">
          <line class="sep" :x1="t.x" :x2="t.x" y1="66" y2="76" />
          <DgText :x="t.x" :y="90" anchor="middle" :size="13" strong :lines="[t.label]" />
          <DgText :x="t.x" :y="108" anchor="middle" :size="12" :lh="15" muted :lines="t.detail" />
        </template>

        <line class="sep" x1="0" x2="700" y1="172" y2="172" />

        <DgText :x="0" :y="200" strong :lines="['The suppression list']" />
        <DgText :x="700" :y="200" anchor="end" :size="12" muted :lines="['per address and sender domain']" />
        <template v-for="(s, i) in supp" :key="s.label">
          <DgText :x="0" :y="232 + i * 34" :size="13" :lines="[s.label]" />
          <rect :class="i === 0 ? 'b-accent' : 'b-node'" x="190" :y="216 + i * 34" :width="s.w" height="24" rx="4" />
          <DgText v-if="s.inside" :x="202" :y="232 + i * 34" :size="12.5" :lines="[s.text]" />
          <DgText v-else :x="200 + s.w" :y="232 + i * 34" :size="12.5" muted :lines="[s.text]" />
        </template>

        <DgText :x="0" :y="334" :size="12" muted :lines="[['Runs every hour on the leader. Deletes only with ', { c: 'OPENOUTBOX_RETENTION=on' }, '.']]" />
      </svg>
    </template>

    <template #narrow>
      <svg :viewBox="`0 0 360 ${narrowH}`" style="max-width: 420px">
        <template v-for="(s, i) in placed" :key="i">
          <DgText v-if="s.head" :x="0" :y="s.top + 22" strong :size="13.5" :lines="[s.head]" />
          <template v-else>
            <line class="sep" x1="8" x2="8" :y1="s.top" :y2="s.top + 24 + (s.lines?.length ?? 0) * 17" />
            <circle class="dot" cx="8" :cy="s.top + 10" r="4.5" />
            <DgText :x="24" :y="s.top + 15" :size="13" strong :lines="[s.when ?? '']" />
            <DgText :x="104" :y="s.top + 15" :size="12.5" :lh="17" :lines="s.lines ?? []" />
          </template>
        </template>
        <DgText :x="0" :y="narrowH - 22" :size="12" :lh="16" muted :lines="['Runs every hour on the leader. Deletes', ['only with ', { c: 'OPENOUTBOX_RETENTION=on' }, '.']]" />
      </svg>
    </template>
  </DgFigure>
</template>
