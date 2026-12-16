<script setup lang="ts">
// A clearly marked placeholder for a screenshot of the admin panel.
// Replace each use with the real image once the panel ships.
defineProps<{ title: string }>()
</script>

<template>
  <div class="oo-shot" role="note">
    <strong>Screenshot coming: {{ title }}</strong>
    <span><slot /></span>
  </div>
</template>
