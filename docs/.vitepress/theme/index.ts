import DefaultTheme from 'vitepress/theme'
import type { Theme } from 'vitepress'
import './brand.css'
import './diagrams/diagrams.css'
import SystemContext from './diagrams/SystemContext.vue'
import FeedbackPath from './diagrams/FeedbackPath.vue'
import FairQueue from './diagrams/FairQueue.vue'
import SenderStates from './diagrams/SenderStates.vue'
import ReputationGate from './diagrams/ReputationGate.vue'
import RetentionTimeline from './diagrams/RetentionTimeline.vue'
import DomainSetup from './diagrams/DomainSetup.vue'
import Screenshot from './Screenshot.vue'
import Layout from './Layout.vue'

export default {
  extends: DefaultTheme,
  Layout,
  enhanceApp({ app }) {
    app.component('SystemContext', SystemContext)
    app.component('FeedbackPath', FeedbackPath)
    app.component('FairQueue', FairQueue)
    app.component('SenderStates', SenderStates)
    app.component('ReputationGate', ReputationGate)
    app.component('RetentionTimeline', RetentionTimeline)
    app.component('DomainSetup', DomainSetup)
    app.component('Screenshot', Screenshot)
  },
} satisfies Theme
