<script setup lang="ts">
// A straight or bent line through the given points, ending in an arrowhead.
// The head is drawn as a polygon (not an SVG marker), so it never depends
// on ids shared between diagrams.
const props = withDefaults(
  defineProps<{
    points: [number, number][]
    dashed?: boolean
    accent?: boolean
    head?: boolean
  }>(),
  { head: true },
)

const L = 9 // head length
const W = 4.5 // half the head width

function geometry() {
  const pts = props.points.map((p) => [...p] as [number, number])
  if (!props.head) return { line: pts, tip: '' }
  const [tx, ty] = pts[pts.length - 1]
  const [fx, fy] = pts[pts.length - 2]
  const len = Math.hypot(tx - fx, ty - fy) || 1
  const ux = (tx - fx) / len
  const uy = (ty - fy) / len
  const bx = tx - ux * L
  const by = ty - uy * L
  // Stop the line inside the head so its end does not show past the tip.
  pts[pts.length - 1] = [tx - ux * (L - 2), ty - uy * (L - 2)]
  const tip = `${tx},${ty} ${bx - uy * W},${by + ux * W} ${bx + uy * W},${by - ux * W}`
  return { line: pts, tip }
}
</script>

<template>
  <g :class="['a', { 'a-dashed': dashed, 'a-accent': accent }]">
    <polyline class="a-line" :points="geometry().line.map((p) => p.join(',')).join(' ')" />
    <polygon v-if="head" class="a-head" :points="geometry().tip" />
  </g>
</template>
