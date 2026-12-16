<script setup lang="ts">
// Priorities, "Order of sending": three classes, applications in each class
// with their weights, and the leader's rules for picking the next message.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'

// Example queues: [application, weight, queued messages].
const lanes = [
  { name: 'Critical', n: 1, note: 'sign-in codes, resets', apps: [['shop', 1, 2], ['crm', 1, 1]] },
  { name: 'Transactional', n: 2, note: 'receipts, alerts', apps: [['shop', 3, 6], ['crm', 1, 4]] },
  { name: 'Bulk', n: 3, note: 'at most 30% of the daily share', apps: [['news', 1, 8]] },
] as const
const rules = ['1. Highest class with mail', '2. Apps take turns by weight', '3. Oldest message of that app']
</script>

<template>
  <DgFigure label="Diagram: priority classes and the fair queue">
    <template #desc>
      <p>Priority classes and how the leader picks the next message:</p>
      <ul>
        <li>Three classes: critical (1), transactional (2) and bulk (3). Bulk may use at most 30% of the queue's daily share.</li>
        <li>Inside a class, each application has its own line of messages and a weight, for example shop with weight 3 and crm with weight 1.</li>
        <li>The leader takes the highest class that has mail. Inside it, applications take turns by weight (smooth weighted round-robin). Inside an application, the oldest message goes first.</li>
        <li>Starvation guard: when the oldest message of a lower class has waited more than 10 minutes, it is served ahead of the higher classes, at most once a second.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 312" style="max-width: 700px">
        <template v-for="(l, i) in lanes" :key="l.name">
          <DgText :x="0" :y="34 + i * 100" strong :lines="[`${l.n} ${l.name}`]" />
          <DgText :x="0" :y="52 + i * 100" :size="12" :lh="15" muted :lines="[l.note]" />
          <DgBox :x="0" :y="62 + i * 100" :w="400" :h="l.apps.length * 22 + 8" :r="6" kind="note" />
          <template v-for="(a, j) in l.apps" :key="a[0]">
            <DgText :x="12" :y="80 + i * 100 + j * 22" :size="12.5" code :lines="[a[0]]" />
            <DgText :x="62" :y="80 + i * 100 + j * 22" :size="12" muted :lines="[`weight ${a[1]}`]" />
            <rect
              v-for="k in a[2]"
              :key="k"
              :class="k === 1 ? 'b-accent' : 'b-node'"
              :x="372 - (k - 1) * 20"
              :y="69 + i * 100 + j * 22"
              width="14"
              height="14"
              rx="3"
            />
          </template>
          <DgArrow :points="[[400, 66 + i * 100 + l.apps.length * 11], [440, 66 + i * 100 + l.apps.length * 11], [440, 150], [470, 150]]" :head="i === 1" />
        </template>

        <DgBox :x="470" :y="74" :w="230" :h="152" kind="accent" :r="10" />
        <DgText :x="486" :y="100" strong :lines="['How the leader picks']" />
        <DgText :x="486" :y="126" :size="13" :lh="20" :lines="rules" />
        <line class="sep" x1="471" x2="699" y1="194" y2="194" />
        <DgText :x="486" :y="215" :size="12" muted :lines="['A stopped app sends critical only.']" />

        <DgBox :x="470" :y="240" :w="230" :h="62" kind="note" :r="10" />
        <DgText :x="486" :y="262" :size="12.5" :lh="17" :lines="['Starvation guard: a lower class', 'waiting over 10 min goes first,', 'at most once a second.']" />
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 520" style="max-width: 420px">
        <template v-for="(l, i) in lanes" :key="l.name">
          <DgText :x="0" :y="18 + i * 96" strong :lines="[`${l.n} ${l.name}`]" />
          <DgText :x="360" :y="18 + i * 96" anchor="end" :size="12" muted :lines="[l.note]" />
          <DgBox :x="0" :y="28 + i * 96" :w="360" :h="l.apps.length * 22 + 8" :r="6" kind="note" />
          <template v-for="(a, j) in l.apps" :key="a[0]">
            <DgText :x="10" :y="46 + i * 96 + j * 22" :size="12" code :lines="[a[0]]" />
            <DgText :x="56" :y="46 + i * 96 + j * 22" :size="12" muted :lines="[`weight ${a[1]}`]" />
            <rect
              v-for="k in a[2]"
              :key="k"
              :class="k === 1 ? 'b-accent' : 'b-node'"
              :x="334 - (k - 1) * 20"
              :y="35 + i * 96 + j * 22"
              width="14"
              height="14"
              rx="3"
            />
          </template>
        </template>
        <DgArrow :points="[[180, 254], [180, 296]]" />

        <DgBox :x="0" :y="296" :w="360" :h="132" kind="accent" :r="10" />
        <DgText :x="14" :y="320" strong :lines="['How the leader picks']" />
        <DgText :x="14" :y="346" :size="13" :lh="20" :lines="['1. Highest class with mail', '2. Applications take turns, by weight', '3. Oldest message of that app']" />
        <DgText :x="14" :y="412" :size="12" muted :lines="['A stopped app sends critical mail only.']" />

        <DgBox :x="0" :y="442" :w="360" :h="72" kind="note" :r="10" />
        <DgText :x="14" :y="466" :size="12.5" :lh="18" :lines="['Starvation guard: a lower class waiting', 'over 10 minutes goes first, at most', 'once a second.']" />
      </svg>
    </template>
  </DgFigure>
</template>
