<script setup lang="ts">
// Wrapper for every diagram. It holds a wide drawing, a narrow drawing for
// small screens (picked by a container query on the figure's own width),
// and a text description that screen readers read instead of the drawings.
defineProps<{ label: string }>()
</script>

<template>
  <figure class="oo-dg" role="group" :aria-label="label">
    <div class="oo-dg-sr"><slot name="desc" /></div>
    <div class="oo-dg-wide" aria-hidden="true"><slot name="wide" /></div>
    <div class="oo-dg-narrow" aria-hidden="true"><slot name="narrow" /></div>
  </figure>
</template>
