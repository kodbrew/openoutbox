<script setup lang="ts">
// One or more lines of SVG text. A line is a plain string, or a list of
// parts where { c: '...' } is shown in the code font.
export type Part = string | { c: string }
export type Line = string | Part[]

const props = withDefaults(
  defineProps<{
    x: number
    y: number
    lines: Line[]
    anchor?: 'start' | 'middle' | 'end'
    size?: number
    lh?: number
    muted?: boolean
    strong?: boolean
    code?: boolean
  }>(),
  { anchor: 'start', size: 14 },
)

const lineHeight = () => props.lh ?? Math.round(props.size * 1.4)
const parts = (line: Line): Part[] => (typeof line === 'string' ? [line] : line)
</script>

<template>
  <text
    :x="x"
    :y="y"
    :text-anchor="anchor"
    :font-size="size"
    :class="{ 't-muted': muted, 't-strong': strong, 't-code': code }"
  >
    <tspan v-for="(line, i) in lines" :key="i" :x="x" :dy="i === 0 ? 0 : lineHeight()">
      <tspan
        v-for="(p, j) in parts(line)"
        :key="j"
        :class="{ 't-code': typeof p !== 'string' }"
      >{{ typeof p === 'string' ? p : p.c }}</tspan>
    </tspan>
  </text>
</template>
