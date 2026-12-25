<script setup lang="ts">
// SES limits, "States": the shared sender state and what moves it on.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'

// Narrow drawing: one row per transition, [from, label, to].
const rows: [string, string, string][] = [
  ['normal', 'SES throttles', 'paused'],
  ['warmup', 'throttled again', 'paused'],
  ['paused', 'cooldown ends', 'warmup'],
  ['warmup', 'reaches max rate', 'normal'],
  ['normal', 'daily quota used up', 'paused_quota'],
  ['paused_quota', 'room in 24 h window', 'normal'],
  ['any state', 'admin pause', 'manual'],
  ['manual', 'admin resume', 'warmup'],
]
</script>

<template>
  <DgFigure label="Diagram: the sender states and their transitions">
    <template #desc>
      <p>The sender states and what moves between them:</p>
      <ul>
        <li>normal sends at the maximum rate. When SES throttles (or reports the account paused), it goes to paused.</li>
        <li>paused sends nothing until the cooldown ends: 60 seconds the first time, doubled by each throttle during a pause or warm-up, up to 15 minutes. Then it goes to warmup.</li>
        <li>warmup starts at 1 recipient per second and doubles every 30 seconds. When it reaches the maximum rate (after 30 seconds at the earliest) it goes to normal; a throttle sends it back to paused.</li>
        <li>When the daily quota is used up, normal goes to paused_quota. When the rolling 24-hour window frees room, it goes straight back to normal, without a warm-up.</li>
        <li>An operator's admin pause moves any state to manual. Only admin resume ends it, and sending restarts with a warm-up.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 300" style="max-width: 700px">
        <DgBox :x="110" :y="24" :w="120" :h="36" :r="18" code :size="13" :lines="['paused']" />
        <DgBox :x="110" :y="220" :w="120" :h="36" :r="18" code :size="13" :lines="['warmup']" />
        <DgBox :x="320" :y="122" :w="120" :h="36" :r="18" kind="accent" code strong :size="13" :lines="['normal']" />
        <DgBox :x="540" :y="24" :w="150" :h="36" :r="18" code :size="13" :lines="['paused_quota']" />
        <DgBox :x="540" :y="220" :w="150" :h="36" :r="18" code :size="13" :lines="['manual']" />

        <!-- throttle cycle -->
        <DgArrow :points="[[340, 122], [340, 42], [230, 42]]" />
        <DgText :x="285" :y="34" anchor="middle" :size="12.5" :lines="['SES throttles']" />

        <DgArrow :points="[[150, 60], [150, 220]]" />
        <DgText :x="142" :y="126" anchor="end" :size="12.5" :lines="['cooldown ends']" />
        <DgText :x="142" :y="143" anchor="end" :size="12" :lh="15" muted :lines="['60 s, doubling,', 'up to 15 min']" />

        <DgArrow :points="[[190, 220], [190, 60]]" />
        <DgText :x="198" :y="126" :size="12.5" :lh="16" :lines="['throttled', 'again']" />

        <DgArrow :points="[[230, 238], [340, 238], [340, 158]]" />
        <DgText :x="285" :y="230" anchor="middle" :size="12.5" :lines="['reaches max rate']" />
        <DgText :x="102" :y="234" anchor="end" :size="12" :lh="15" muted :lines="['1/s, doubling', 'every 30 s']" />

        <!-- quota -->
        <DgArrow :points="[[420, 122], [420, 42], [540, 42]]" />
        <DgText :x="480" :y="34" anchor="middle" :size="12.5" :lines="['daily quota used up']" />
        <DgArrow :points="[[615, 60], [615, 140], [440, 140]]" />
        <DgText :x="527" :y="117" anchor="middle" :size="12.5" :lh="16" :lines="['room in the', 'rolling 24 h']" />
        <DgText :x="527" :y="156" anchor="middle" :size="12" muted :lines="['no warm-up']" />

        <!-- manual -->
        <DgArrow :points="[[420, 158], [420, 238], [540, 238]]" dashed />
        <DgText :x="480" :y="230" anchor="middle" :size="12.5" :lines="['admin pause']" />
        <DgText :x="480" :y="254" anchor="middle" :size="12" muted :lines="['from any state']" />
        <DgArrow :points="[[615, 256], [615, 290], [130, 290], [130, 256]]" dashed />
        <DgText :x="372" :y="284" anchor="middle" :size="12.5" :lines="['admin resume']" />
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 470" style="max-width: 420px">
        <template v-for="(r, i) in rows" :key="i">
          <DgBox :x="0" :y="8 + i * 52" :w="112" :h="32" :r="16" :code="r[0] !== 'any state'" :muted="r[0] === 'any state'" :kind="r[0] === 'normal' ? 'accent' : 'node'" :size="12.5" :lines="[r[0]]" />
          <DgArrow :points="[[112, 24 + i * 52], [248, 24 + i * 52]]" :dashed="i >= 6" />
          <DgText :x="180" :y="18 + i * 52" anchor="middle" :size="12" :lines="[r[1]]" />
          <DgBox :x="248" :y="8 + i * 52" :w="112" :h="32" :r="16" code :kind="r[2] === 'normal' ? 'accent' : 'node'" :size="12.5" :lines="[r[2]]" />
        </template>
        <DgText :x="0" :y="438" :size="12" :lh="16" muted :lines="['Cooldown 60 s, doubling up to 15 min.', 'Warm-up from 1/s, doubling every 30 s.']" />
      </svg>
    </template>
  </DgFigure>
</template>
