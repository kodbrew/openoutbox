<script setup lang="ts">
// A rounded box with optional text, centred vertically. Kinds:
// node (a part of the system), accent (the part the diagram is about),
// note (an explanation), group (a dashed frame around other boxes).
import DgText, { type Line } from './DgText.vue'

const props = withDefaults(
  defineProps<{
    x: number
    y: number
    w: number
    h: number
    kind?: 'node' | 'accent' | 'note' | 'group'
    r?: number
    lines?: Line[]
    align?: 'start' | 'middle'
    size?: number
    lh?: number
    muted?: boolean
    strong?: boolean
    code?: boolean
  }>(),
  { kind: 'node', r: 8, lines: () => [], align: 'middle', size: 14 },
)

const lh = () => props.lh ?? Math.round(props.size * 1.4)
const textX = () => (props.align === 'middle' ? props.x + props.w / 2 : props.x + 12)
// Baseline of the first line so the block of lines sits in the middle.
const textY = () =>
  props.y + props.h / 2 - ((props.lines.length - 1) * lh()) / 2 + props.size * 0.35
</script>

<template>
  <g>
    <rect :x="x" :y="y" :width="w" :height="h" :rx="r" :class="`b-${kind}`" />
    <DgText
      v-if="lines.length"
      :x="textX()"
      :y="textY()"
      :lines="lines"
      :anchor="align"
      :size="size"
      :lh="lh()"
      :muted="muted"
      :strong="strong"
      :code="code"
    />
  </g>
</template>
