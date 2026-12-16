<script setup lang="ts">
// Reputation gate: the stop and clean lines on each rate, and how a stopped
// application starts sending again.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'

// Each scale runs from 0 to `max` (in %). clean: below; stop: above; ses: SES review level.
const scales = [
  { name: 'Bounce rate', max: 6, clean: 2, stop: 4, ses: 5, fmt: (v: number) => `${v}%` },
  { name: 'Complaint rate', max: 0.12, clean: 0.05, stop: 0.08, ses: 0.1, fmt: (v: number) => `${v}%` },
]
const conditions = [
  'stopped for 2 hours or more',
  '24 h rates back under the stop lines',
  '2 clean hours before the last hour',
  'no auto resume in the last 7 days',
]
const px = (v: number, max: number, w: number) => Math.round((v / max) * w)
</script>

<template>
  <DgFigure label="Diagram: the reputation gate's thresholds and how an application resumes">
    <template #desc>
      <p>The reputation gate, per application, over its live mail of the last 24 hours, once it has sent at least 100 messages:</p>
      <ul>
        <li>Bounce rate: over 4% stops the application. Under 2% counts as clean. SES reviews an account at about 5%.</li>
        <li>Complaint rate: over 0.08% stops the application. Under 0.05% counts as clean. SES reviews an account at about 0.1%.</li>
        <li>A stopped application sends critical mail only. The other applications are not affected.</li>
        <li>It resumes by itself when it has been stopped for 2 hours or more, its 24-hour rates are back under the stop lines, the two hourly windows before the last hour are clean, and it was not resumed automatically in the last 7 days.</li>
        <li>Otherwise an operator lifts the stop with admin reputation-reset.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 312" style="max-width: 700px">
        <template v-for="(s, i) in scales" :key="s.name">
          <DgText :x="0" :y="20 + i * 82" strong :lines="[s.name]" />
          <DgText v-if="i === 0" :x="700" :y="20" anchor="end" :size="12" muted :lines="['live mail of the last 24 h, 100 sent or more']" />
          <rect class="b-note" :x="0" :y="30 + i * 82" :width="px(s.clean, s.max, 700)" height="28" rx="4" />
          <rect class="b-node" :x="px(s.clean, s.max, 700)" :y="30 + i * 82" :width="px(s.stop - s.clean, s.max, 700)" height="28" />
          <rect class="b-accent" :x="px(s.stop, s.max, 700)" :y="30 + i * 82" :width="700 - px(s.stop, s.max, 700)" height="28" rx="4" />
          <DgText :x="12" :y="49 + i * 82" :size="12.5" :lines="[`clean, under ${s.fmt(s.clean)}`]" />
          <DgText :x="px(s.stop, s.max, 700) + 12" :y="49 + i * 82" :size="12.5" strong :lines="[`stop, over ${s.fmt(s.stop)}`]" />
          <line class="link" :x1="px(s.ses, s.max, 700)" :x2="px(s.ses, s.max, 700)" :y1="58 + i * 82" :y2="66 + i * 82" />
          <DgText :x="px(s.ses, s.max, 700)" :y="78 + i * 82" anchor="middle" :size="12" muted :lines="[`SES reviews at ${s.fmt(s.ses)}`]" />
        </template>

        <!-- What happens -->
        <DgBox :x="0" :y="190" :w="120" :h="40" :r="20" :lines="['Sending']" />
        <DgArrow :points="[[120, 202], [230, 202]]" />
        <DgText :x="175" :y="194" anchor="middle" :size="12" :lines="['over a stop line']" />
        <DgBox :x="230" :y="184" :w="170" :h="52" kind="accent" />
        <DgText :x="315" :y="206" anchor="middle" strong :lines="['Stopped']" />
        <DgText :x="315" :y="224" anchor="middle" :size="12" muted :lines="['critical mail only']" />
        <DgArrow :points="[[230, 220], [120, 220]]" dashed />
        <DgText :x="175" :y="236" anchor="middle" :size="12" :lines="['auto resume']" />
        <DgText :x="0" :y="270" :size="12.5" :lines="['Otherwise an operator runs']" />
        <DgText :x="0" :y="290" :size="12.5" code :lines="['admin reputation-reset']" />

        <DgBox :x="430" :y="178" :w="270" :h="128" kind="note" :r="10" />
        <DgText :x="446" :y="202" strong :size="13.5" :lines="['Auto resume needs all of:']" />
        <DgText :x="446" :y="226" :size="12.5" :lh="19" :lines="conditions.map((c) => `· ${c}`)" />
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 452" style="max-width: 420px">
        <template v-for="(s, i) in scales" :key="s.name">
          <DgText :x="0" :y="18 + i * 88" strong :size="13.5" :lines="[s.name]" />
          <DgText v-if="i === 0" :x="360" :y="18" anchor="end" :size="11.5" muted :lines="['last 24 h']" />
          <rect class="b-note" :x="0" :y="28 + i * 88" :width="px(s.clean, s.max, 360)" height="28" rx="4" />
          <rect class="b-node" :x="px(s.clean, s.max, 360)" :y="28 + i * 88" :width="px(s.stop - s.clean, s.max, 360)" height="28" />
          <rect class="b-accent" :x="px(s.stop, s.max, 360)" :y="28 + i * 88" :width="360 - px(s.stop, s.max, 360)" height="28" rx="4" />
          <DgText :x="8" :y="47 + i * 88" :size="12" :lines="[`< ${s.fmt(s.clean)} clean`]" />
          <DgText :x="px(s.stop, s.max, 360) + 8" :y="47 + i * 88" :size="12" strong :lines="[`> ${s.fmt(s.stop)} stop`]" />
          <line class="link" :x1="px(s.ses, s.max, 360)" :x2="px(s.ses, s.max, 360)" :y1="56 + i * 88" :y2="64 + i * 88" />
          <DgText :x="360" :y="76 + i * 88" anchor="end" :size="11.5" muted :lines="[`SES reviews at ${s.fmt(s.ses)}`]" />
        </template>

        <DgBox :x="0" :y="188" :w="110" :h="36" :r="18" :size="13" :lines="['Sending']" />
        <DgArrow :points="[[110, 198], [220, 198]]" />
        <DgText :x="165" :y="191" anchor="middle" :size="11.5" :lines="['over a stop line']" />
        <DgBox :x="220" :y="182" :w="140" :h="48" kind="accent" :size="13" :lh="16" :lines="['Stopped', 'critical only']" strong />
        <DgArrow :points="[[220, 216], [110, 216]]" dashed />
        <DgText :x="165" :y="232" anchor="middle" :size="11.5" :lines="['auto resume']" />

        <DgBox :x="0" :y="254" :w="360" :h="124" kind="note" :r="10" />
        <DgText :x="14" :y="278" strong :size="13" :lines="['Auto resume needs all of:']" />
        <DgText :x="14" :y="300" :size="12.5" :lh="19" :lines="conditions.map((c) => `· ${c}`)" />
        <DgText :x="0" :y="404" :size="12.5" :lines="['Otherwise an operator runs']" />
        <DgText :x="0" :y="424" :size="12.5" code :lines="['admin reputation-reset']" />
      </svg>
    </template>
  </DgFigure>
</template>
