<script setup lang="ts">
// How it works, "The path of a message": the routes in, the queue, the
// leader's sender, Amazon SES, and the events coming back.
import DgFigure from './DgFigure.vue'
import DgBox from './DgBox.vue'
import DgText from './DgText.vue'
import DgArrow from './DgArrow.vue'
</script>

<template>
  <DgFigure label="Diagram: the path of a message through OpenOutbox">
    <template #desc>
      <p>The path of a message through OpenOutbox:</p>
      <ul>
        <li>Your applications call the API (gRPC, Connect or JSON over HTTP), directly or through an SDK.</li>
        <li>Software that only speaks SMTP uses SMTP submission, with STARTTLS and AUTH.</li>
        <li>Both routes store the message in the queue in PostgreSQL.</li>
        <li>The sender, which runs only on the leader replica, takes messages from the queue and sends them to Amazon SES.</li>
        <li>SES events come back through SNS and SQS. The feedback reader, also on the leader, turns them into message statuses and suppressions in PostgreSQL.</li>
        <li>A mail server uses the SMTP relay with a relay token. Its mail goes to SES byte for byte during the SMTP session, without the queue.</li>
      </ul>
    </template>

    <template #wide>
      <svg viewBox="0 0 700 304" style="max-width: 700px">
        <!-- OpenOutbox -->
        <DgBox :x="140" :y="8" :w="434" :h="290" kind="group" :r="10" />
        <DgText :x="152" :y="30" strong :lines="['OpenOutbox']" />
        <DgText :x="562" :y="30" anchor="end" :size="12.5" muted :lines="['one binary, PostgreSQL']" />

        <!-- Callers and routes in -->
        <DgBox :x="0" :y="52" :w="112" :h="44" :size="13" :lh="17" :lines="['Your apps', 'SDK or API']" />
        <DgArrow :points="[[112, 74], [156, 74]]" />
        <DgBox :x="156" :y="52" :w="140" :h="44" :size="13" :lh="17" :lines="['API', 'gRPC, Connect, JSON']" />

        <DgBox :x="0" :y="108" :w="112" :h="44" :size="13" :lh="17" :lines="['Other software', 'SMTP only']" />
        <DgArrow :points="[[112, 130], [156, 130]]" />
        <DgBox :x="156" :y="108" :w="140" :h="44" :size="13" :lh="17" :lines="['SMTP submission', 'STARTTLS + AUTH']" />

        <DgBox :x="0" :y="236" :w="112" :h="44" :size="13" :lh="17" :lines="['Mail server', 'e.g. Stalwart']" />
        <DgArrow :points="[[112, 258], [156, 258]]" />
        <DgBox :x="156" :y="236" :w="140" :h="44" :size="13" :lh="17" :lines="['SMTP relay', 'relay token']" />

        <!-- Queue -->
        <DgArrow :points="[[296, 74], [326, 74]]" />
        <DgArrow :points="[[296, 130], [326, 130]]" />
        <path class="shape" d="M326 58 V144 A47 8 0 0 0 420 144 V58" />
        <ellipse class="shape" cx="373" cy="58" rx="47" ry="8" />
        <DgText :x="373" :y="98" anchor="middle" strong :lines="['Queue']" />
        <DgText :x="373" :y="116" anchor="middle" :size="12.5" muted :lines="['PostgreSQL']" />

        <!-- Sender -->
        <DgArrow :points="[[420, 74], [448, 74]]" />
        <DgBox :x="448" :y="52" :w="110" :h="44" kind="accent" :size="13" :lh="17" :lines="['Sender', 'leader only']" />

        <!-- SES -->
        <DgArrow :points="[[558, 74], [604, 74]]" />
        <DgBox :x="604" :y="40" :w="96" :h="100" :lines="['Amazon', 'SES']" strong />

        <!-- Feedback -->
        <DgArrow :points="[[630, 140], [630, 194], [558, 194]]" dashed />
        <DgText :x="622" :y="158" anchor="end" :size="12" :lh="15" muted :lines="['events via', 'SNS + SQS']" />
        <DgBox :x="448" :y="172" :w="110" :h="44" :size="13" :lh="17" :lines="['Feedback', 'leader only']" />
        <DgArrow :points="[[448, 194], [373, 194], [373, 152]]" />
        <DgText :x="365" :y="176" anchor="end" :size="12" :lh="15" muted :lines="['statuses,', 'suppressions']" />

        <!-- Relay: straight to SES -->
        <DgArrow :points="[[296, 258], [676, 258], [676, 140]]" />
        <DgText :x="456" :y="252" anchor="middle" :size="12" muted :lines="['byte for byte, during the session']" />
      </svg>
    </template>

    <template #narrow>
      <svg viewBox="0 0 360 412" style="max-width: 420px">
        <!-- Callers -->
        <DgBox :x="6" :y="4" :w="108" :h="36" :size="12.5" :lines="['Your apps']" />
        <DgBox :x="126" :y="4" :w="108" :h="36" :size="12.5" :lines="['SMTP software']" />
        <DgBox :x="246" :y="4" :w="108" :h="36" :size="12.5" :lines="['Mail server']" />
        <DgArrow :points="[[60, 40], [60, 96]]" />
        <DgArrow :points="[[180, 40], [180, 96]]" />
        <DgArrow :points="[[300, 40], [300, 96]]" />

        <!-- OpenOutbox -->
        <DgBox :x="0" :y="60" :w="360" :h="258" kind="group" :r="10" />
        <rect class="knock" x="76" y="70" width="88" height="20" />
        <DgText :x="120" :y="85" anchor="middle" strong :lines="['OpenOutbox']" />

        <DgBox :x="8" :y="96" :w="104" :h="44" :size="12.5" :lh="16" :lines="['API', 'gRPC, Connect']" />
        <DgBox :x="128" :y="96" :w="104" :h="44" :size="12.5" :lh="16" :lines="['SMTP', 'submission']" />
        <DgBox :x="248" :y="96" :w="104" :h="44" :size="12.5" :lh="16" :lines="['SMTP relay', 'no queue']" />

        <DgArrow :points="[[60, 140], [60, 176]]" />
        <DgArrow :points="[[180, 140], [180, 176]]" />
        <path class="shape" d="M40 182 V226 A80 8 0 0 0 200 226 V182" />
        <ellipse class="shape" cx="120" cy="182" rx="80" ry="8" />
        <DgText :x="120" :y="212" anchor="middle" :size="13" :lines="['Queue · PostgreSQL']" />

        <DgArrow :points="[[108, 234], [108, 262]]" />
        <DgBox :x="40" :y="262" :w="136" :h="40" kind="accent" :size="12.5" :lines="['Sender (leader)']" />
        <DgBox :x="192" :y="262" :w="136" :h="40" :size="12.5" :lines="['Feedback (leader)']" />
        <DgArrow :points="[[260, 262], [260, 205], [200, 205]]" />

        <!-- SES -->
        <DgArrow :points="[[108, 302], [108, 368]]" />
        <DgArrow :points="[[260, 368], [260, 302]]" dashed />
        <DgText :x="252" :y="336" anchor="end" :size="12" :lh="15" muted :lines="['events via', 'SNS + SQS']" />
        <DgArrow :points="[[340, 140], [340, 368]]" />
        <DgBox :x="20" :y="368" :w="332" :h="40" strong :lines="['Amazon SES']" />
      </svg>
    </template>
  </DgFigure>
</template>
