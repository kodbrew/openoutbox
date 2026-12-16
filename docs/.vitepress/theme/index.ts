import DefaultTheme from 'vitepress/theme'
import type { Theme } from 'vitepress'
import './brand.css'
import './diagrams/diagrams.css'
import Screenshot from './Screenshot.vue'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    app.component('Screenshot', Screenshot)
  },
} satisfies Theme
