<script setup lang="ts">
// AWS setup, "Sender domain": the automatic path through Cloudflare next to
// the manual one. Both end with the domain ready.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'
import type { Line } from './DgText.vue'

type Step = { title: string; detail?: Line }
const auto: Step[] = [
  { title: 'Register the domain', detail: [{ c: 'domain-set -status pending' }, ' or ', { c: 'RegisterSender' }] },
  { title: 'The leader finds its Cloudflare zone', detail: ['no zone: ', { c: 'external' }] },
  { title: 'It creates the SES identity', detail: ['Easy DKIM, MAIL FROM ', { c: 'send.<domain>' }] },
  { title: 'It writes the missing DNS records', detail: ['never overwrites; a conflict: ', { c: 'broken' }] },
  { title: 'SES reports it verified', detail: [{ c: 'verifying' }, ' until DKIM and MAIL FROM pass'] },
]
const manual: Step[] = [
  { title: 'Create the SES identity', detail: ['Easy DKIM, MAIL FROM ', { c: 'send.<domain>' }] },
  { title: 'Publish the records SES shows', detail: ['3 DKIM CNAMEs, MX and SPF, DMARC'] },
  { title: 'Wait until SES shows it verified' },
  { title: 'Mark it ready', detail: [{ c: 'admin domain-set -status ready' }] },
]
const gap = 62
</script>

<template>
  <DgFigure label="Diagram: setting up a sender domain automatically or by hand">
    <template #desc>
      <p>Two ways to make a sender domain ready:</p>
      <p>Automatically, with a Cloudflare token and the SES sender:</p>
      <ol>
        <li>Register the domain, with admin domain-set -status pending or through RegisterSender. It starts as pending.</li>
        <li>The leader finds the Cloudflare zone that holds it. Without one the domain becomes external.</li>
        <li>It creates the SES identity with Easy DKIM and sets the MAIL FROM domain to send.&lt;domain&gt;.</li>
        <li>It writes the missing DNS records. It never overwrites a different record; a conflict makes the domain broken.</li>
        <li>The domain is verifying until SES reports it verified, with DKIM and MAIL FROM passing. Then it is ready.</li>
      </ol>
      <p>By hand, with any DNS provider:</p>
      <ol>
        <li>Create the SES identity with Easy DKIM and a MAIL FROM domain.</li>
        <li>Publish the records SES shows: three DKIM CNAMEs, an MX and an SPF record for the MAIL FROM domain, and DMARC.</li>
        <li>Wait until SES shows the identity as verified.</li>
        <li>Mark it ready with admin domain-set -status ready.</li>
      </ol>
      <p>OpenOutbox sends only from ready domains.</p>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 440" style="max-width: 700px">
        <DgText :x="0" :y="18" strong :lines="['A: by hand, with any DNS']" />
        <DgText :x="360" :y="18" strong :lines="['B: automatic, with Cloudflare']" />
        <template v-for="(s, i) in auto" :key="s.title">
          <DgBox :x="360" :y="32 + i * gap" :w="340" :h="44" />
          <DgText :x="374" :y="51 + i * gap" :size="13.5" :lines="[`${i + 1}. ${s.title}`]" />
          <DgText v-if="s.detail" :x="390" :y="68 + i * gap" :size="12" muted :lines="[s.detail]" />
          <DgArrow v-if="i < auto.length - 1" :points="[[530, 76 + i * gap], [530, 94 + i * gap]]" />
        </template>
        <template v-for="(s, i) in manual" :key="s.title">
          <DgBox :x="0" :y="32 + i * gap" :w="340" :h="44" />
          <DgText :x="14" :y="(s.detail ? 51 : 59) + i * gap" :size="13.5" :lines="[`${i + 1}. ${s.title}`]" />
          <DgText v-if="s.detail" :x="30" :y="68 + i * gap" :size="12" muted :lines="[s.detail]" />
          <DgArrow v-if="i < manual.length - 1" :points="[[170, 76 + i * gap], [170, 94 + i * gap]]" />
        </template>

        <DgArrow :points="[[530, 324], [530, 368], [420, 368]]" accent />
        <DgArrow :points="[[170, 262], [170, 368], [280, 368]]" accent />
        <DgBox :x="280" :y="348" :w="140" :h="40" :r="20" kind="accent" code strong :lines="['ready']" />
        <DgText :x="350" :y="404" anchor="middle" :size="12.5" muted :lines="['OpenOutbox sends only from ready domains']" />
        <DgText :x="0" :y="430" :size="12" muted :lines="['The automatic path checks again every minute while it sets up, every 6 hours once ready.']" />
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 700" style="max-width: 420px">
        <DgText :x="0" :y="16" strong :lines="['A: by hand, with any DNS']" />
        <template v-for="(s, i) in manual" :key="s.title">
          <DgBox :x="0" :y="28 + i * 60" :w="360" :h="46" />
          <DgText :x="12" :y="(s.detail ? 47 : 55) + i * 60" :size="13" :lines="[`${i + 1}. ${s.title}`]" />
          <DgText v-if="s.detail" :x="27" :y="64 + i * 60" :size="11.5" muted :lines="[s.detail]" />
          <DgArrow v-if="i < manual.length - 1" :points="[[180, 74 + i * 60], [180, 88 + i * 60]]" />
        </template>
        <DgArrow :points="[[180, 254], [180, 272]]" accent />
        <DgBox :x="120" :y="272" :w="120" :h="34" :r="17" kind="accent" code strong :size="13" :lines="['ready']" />
        <DgText :x="0" :y="344" strong :lines="['B: automatic, with Cloudflare']" />
        <template v-for="(s, i) in auto" :key="s.title">
          <DgBox :x="0" :y="356 + i * 60" :w="360" :h="46" />
          <DgText :x="12" :y="375 + i * 60" :size="13" :lines="[`${i + 1}. ${s.title}`]" />
          <DgText v-if="s.detail" :x="27" :y="392 + i * 60" :size="11.5" muted :lines="[s.detail]" />
          <DgArrow v-if="i < auto.length - 1" :points="[[180, 402 + i * 60], [180, 416 + i * 60]]" />
        </template>
        <DgArrow :points="[[180, 642], [180, 660]]" accent />
        <DgBox :x="120" :y="660" :w="120" :h="34" :r="17" kind="accent" code strong :size="13" :lines="['ready']" />
      </svg>
    </template>
  </DgFigure>
</template>
