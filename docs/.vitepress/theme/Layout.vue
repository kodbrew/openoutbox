<script setup lang="ts">
// The default layout, with the compact message path in the home hero's
// image slot (it shows only on the home page).
import DefaultTheme from 'vitepress/theme'
import HeroDiagram from './diagrams/HeroDiagram.vue'

const { Layout } = DefaultTheme
</script>

<template>
  <Layout>
    <template #home-hero-image>
      <HeroDiagram />
    </template>
  </Layout>
</template>
