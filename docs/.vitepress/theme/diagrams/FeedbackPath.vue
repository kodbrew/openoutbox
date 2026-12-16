<script setup lang="ts">
// Feedback, "How events arrive": SES configuration set, SNS, SQS, the leader,
// and what each event does to the message and the suppression list.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'

const hops = [
  { lines: ['SES', 'configuration set'] },
  { lines: ['SNS topic'] },
  { lines: ['SQS queue'] },
  { lines: ['OpenOutbox', 'leader polls'], accent: true },
]
const status: [string, string][] = [
  ['Delivery', 'delivered'],
  ['Permanent bounce', 'bounced'],
  ['Complaint', 'complained'],
  ['Soft bounce, reject, delay', 'event only'],
]
const suppression: [string, string][] = [
  ['Permanent bounce', 'until removed'],
  ['Complaint', 'until removed'],
  ['3 soft bounces in a row', 'for 7 days'],
  ['Delivery', 'resets the count'],
]
</script>

<template>
  <DgFigure label="Diagram: how SES events reach OpenOutbox and what they change">
    <template #desc>
      <p>How SES events reach OpenOutbox:</p>
      <ul>
        <li>SES publishes the events of the configuration set to an SNS topic.</li>
        <li>SNS delivers them to an SQS queue.</li>
        <li>The OpenOutbox leader long-polls the queue, applies each event once, and deletes it. There is no webhook.</li>
        <li>Message status: a delivery makes the message delivered, a permanent bounce bounced, a complaint complained. Soft bounces, rejects and delivery delays are recorded as events only. A status never moves back.</li>
        <li>Suppression list, per sender domain: a permanent bounce or a complaint suppresses the address until it is removed; three soft bounces in a row suppress it for 7 days; a delivery resets the soft-bounce count.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 290" style="max-width: 700px">
        <template v-for="(h, i) in hops" :key="i">
          <DgBox :x="i * 186" :y="20" :w="142" :h="48" :kind="h.accent ? 'accent' : 'node'" :size="13.5" :lh="18" :lines="h.lines" :strong="h.accent" />
          <DgArrow v-if="i < 3" :points="[[i * 186 + 142, 44], [i * 186 + 186, 44]]" />
        </template>
        <DgText :x="619" :y="96" anchor="end" :size="12" muted :lines="['each event once']" />

        <!-- Split to the two results -->
        <DgArrow :points="[[629, 68], [629, 116], [170, 116], [170, 138]]" />
        <DgArrow :points="[[629, 116], [530, 116], [530, 138]]" />

        <!-- Message status -->
        <DgBox :x="20" :y="138" :w="300" :h="140" :r="10" />
        <DgText :x="36" :y="162" strong :lines="['Message status']" />
        <template v-for="(r, i) in status" :key="r[0]">
          <line class="sep" x1="21" x2="319" :y1="174 + i * 26" :y2="174 + i * 26" />
          <DgText :x="36" :y="192 + i * 26" :size="13" :lines="[r[0]]" />
          <DgText :x="304" :y="192 + i * 26" anchor="end" :size="13" :code="i < 3" :muted="i === 3" :lines="[r[1]]" />
        </template>

        <!-- Suppression list -->
        <DgBox :x="380" :y="138" :w="300" :h="140" :r="10" />
        <DgText :x="396" :y="162" strong :lines="['Suppression list']" />
        <DgText :x="664" :y="162" anchor="end" :size="12" muted :lines="['per sender domain']" />
        <template v-for="(r, i) in suppression" :key="r[0]">
          <line class="sep" x1="381" x2="679" :y1="174 + i * 26" :y2="174 + i * 26" />
          <DgText :x="396" :y="192 + i * 26" :size="13" :lines="[r[0]]" />
          <DgText :x="664" :y="192 + i * 26" anchor="end" :size="13" :muted="i === 3" :lines="[r[1]]" />
        </template>
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 640" style="max-width: 420px">
        <template v-for="(h, i) in hops" :key="i">
          <DgBox :x="80" :y="4 + i * 76" :w="200" :h="44" :kind="h.accent ? 'accent' : 'node'" :size="13" :lh="17" :lines="h.lines" :strong="h.accent" />
          <DgArrow v-if="i < 3" :points="[[180, 48 + i * 76], [180, 80 + i * 76]]" />
        </template>
        <DgArrow :points="[[180, 276], [180, 304]]" />
        <DgText :x="190" :y="294" :size="12" muted :lines="['each event once']" />

        <DgBox :x="0" :y="304" :w="360" :h="156" :r="10" />
        <DgText :x="14" :y="328" strong :lines="['Message status']" />
        <template v-for="(r, i) in status" :key="r[0]">
          <line class="sep" x1="1" x2="359" :y1="340 + i * 28" :y2="340 + i * 28" />
          <DgText :x="14" :y="359 + i * 28" :size="12.5" :lines="[r[0]]" />
          <DgText :x="346" :y="359 + i * 28" anchor="end" :size="12.5" :code="i < 3" :muted="i === 3" :lines="[r[1]]" />
        </template>

        <DgBox :x="0" :y="476" :w="360" :h="156" :r="10" />
        <DgText :x="14" :y="500" strong :lines="['Suppression list']" />
        <DgText :x="346" :y="500" anchor="end" :size="12" muted :lines="['per sender domain']" />
        <template v-for="(r, i) in suppression" :key="r[0]">
          <line class="sep" x1="1" x2="359" :y1="512 + i * 28" :y2="512 + i * 28" />
          <DgText :x="14" :y="531 + i * 28" :size="12.5" :lines="[r[0]]" />
          <DgText :x="346" :y="531 + i * 28" anchor="end" :size="12.5" :muted="i === 3" :lines="[r[1]]" />
        </template>
      </svg>
    </template>
  </DgFigure>
</template>
