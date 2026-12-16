<script setup lang="ts">
// Home page, next to the hero text: a compact "path of a message". The full
// drawing, with the SMTP relay, is SystemContext on the How it works page.
// One upright drawing serves every width, so there is no narrow variant.
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'

// A box with a title line and a smaller, muted second line.
const boxes = [
  { x: 0, y: 0, w: 170, title: 'Your apps', sub: 'API and SDKs' },
  { x: 190, y: 0, w: 170, title: 'Other software', sub: 'SMTP submission' },
  { x: 16, y: 204, w: 156, title: 'Sender', sub: 'rate and quota limits', accent: true },
  { x: 188, y: 204, w: 156, title: 'Feedback', sub: 'statuses, suppressions' },
]
</script>

<template>
  <figure class="oo-dg oo-hero-dg" role="group" aria-label="Diagram: the path of a message through OpenOutbox">
    <div class="oo-dg-sr">
      <p>The path of a message through OpenOutbox:</p>
      <ul>
        <li>Your applications send through the API or an SDK; other software uses SMTP submission.</li>
        <li>OpenOutbox stores every message in its queue in PostgreSQL, by priority and fairly per application.</li>
        <li>The sender passes queued mail to Amazon SES, inside the SES rate and quota limits.</li>
        <li>SES events come back through SNS and SQS. The feedback reader turns them into message statuses and suppressions.</li>
      </ul>
    </div>
    <svg viewBox="0 0 360 374" aria-hidden="true">
      <!-- Callers -->
      <g v-for="b in boxes.slice(0, 2)" :key="b.title">
        <DgBox :x="b.x" :y="b.y" :w="b.w" :h="54" />
        <DgText :x="b.x + b.w / 2" :y="b.y + 23" anchor="middle" :size="15" strong :lines="[b.title]" />
        <DgText :x="b.x + b.w / 2" :y="b.y + 42" anchor="middle" :size="13" muted :lines="[b.sub]" />
      </g>

      <!-- OpenOutbox -->
      <DgBox :x="0" :y="84" :w="360" :h="192" kind="group" :r="10" />
      <DgText :x="180" :y="104" anchor="middle" :size="13" strong :lines="['OpenOutbox']" />
      <DgArrow :points="[[85, 54], [85, 116]]" />
      <DgArrow :points="[[275, 54], [275, 116]]" />

      <path class="shape" d="M16 122 V170 A164 7 0 0 0 344 170 V122" />
      <ellipse class="shape" cx="180" cy="122" rx="164" ry="7" />
      <DgText :x="180" :y="148" anchor="middle" :size="15" strong :lines="['Queue in PostgreSQL']" />
      <DgText :x="180" :y="166" anchor="middle" :size="13" muted :lines="['by priority, fair per application']" />

      <DgArrow :points="[[94, 177], [94, 204]]" />
      <DgArrow :points="[[266, 204], [266, 177]]" />
      <g v-for="b in boxes.slice(2)" :key="b.title">
        <DgBox :x="b.x" :y="b.y" :w="b.w" :h="54" :kind="b.accent ? 'accent' : 'node'" />
        <DgText :x="b.x + b.w / 2" :y="b.y + 23" anchor="middle" :size="15" strong :lines="[b.title]" />
        <DgText :x="b.x + b.w / 2" :y="b.y + 42" anchor="middle" :size="13" muted :lines="[b.sub]" />
      </g>

      <!-- Amazon SES -->
      <DgArrow :points="[[94, 258], [94, 320]]" />
      <DgArrow :points="[[266, 320], [266, 258]]" dashed />
      <DgText :x="256" :y="303" anchor="end" :size="12.5" muted :lines="['events via SNS + SQS']" />
      <DgBox :x="0" :y="320" :w="360" :h="54" :size="15" strong :lines="['Amazon SES']" />
    </svg>
  </figure>
</template>
