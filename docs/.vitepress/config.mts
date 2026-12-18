import { defineConfig } from 'vitepress'

const site = 'https://kodbrew.github.io/openoutbox/'
const description = 'A self-hosted mail sending service on Amazon SES: one queue, one owner of the SES limits, and bounce and complaint handling for all your applications.'

export default defineConfig({
  title: 'OpenOutbox',
  description,
  base: '/openoutbox/',
  cleanUrls: true,
  // Every page is served as <slug>/index.html, so the addresses keep the trailing slash
  // they had on the earlier site (/openoutbox/quick-start/, /openoutbox/concepts/feedback/).
  rewrites: (id) => (id.endsWith('index.md') ? id : id.replace(/\.md$/, '/index.md')),
  ignoreDeadLinks: [/^https?:\/\/(localhost|127\.0\.0\.1)/],
  // Maintainer notes, not part of the site.
  srcExclude: ['BACKLOG.md'],
  lastUpdated: false,
  sitemap: { hostname: site },
  head: [
    ['link', { rel: 'icon', href: '/openoutbox/favicon.ico', sizes: '48x48' }],
    ['link', { rel: 'icon', type: 'image/svg+xml', href: '/openoutbox/favicon.svg' }],
    ['link', { rel: 'apple-touch-icon', href: '/openoutbox/apple-touch-icon.png' }],
    ['link', { rel: 'manifest', href: '/openoutbox/site.webmanifest' }],
    ['meta', { name: 'theme-color', content: '#18203A' }],
    ['meta', { property: 'og:type', content: 'website' }],
    ['meta', { property: 'og:site_name', content: 'OpenOutbox' }],
    ['meta', { property: 'og:image', content: `${site}og.png` }],
    ['meta', { property: 'og:image:width', content: '1200' }],
    ['meta', { property: 'og:image:height', content: '630' }],
    ['meta', { name: 'twitter:card', content: 'summary_large_image' }],
  ],
  // Each page names its own address, so search engines index one URL per page.
  transformPageData(pageData) {
    const url = `${site}${pageData.relativePath}`.replace(/(^|\/)index\.md$/, '$1').replace(/\.md$/, '')
    pageData.frontmatter.head ??= []
    pageData.frontmatter.head.push(
      ['link', { rel: 'canonical', href: url }],
      ['meta', { property: 'og:url', content: url }],
      ['meta', { property: 'og:title', content: pageData.title ? `${pageData.title} | OpenOutbox` : 'OpenOutbox' }],
      ['meta', { property: 'og:description', content: pageData.description || description }],
    )
  },
  themeConfig: {
    logo: { light: '/mark.svg', dark: '/mark-dark.svg', alt: '' },
    nav: [
      { text: 'Guide', link: '/how-it-works/' },
      { text: 'Concepts', link: '/concepts/applications/' },
      { text: 'Sending', link: '/sending/api/' },
      { text: 'Reference', link: '/configuration/' },
      { text: 'Operations', link: '/operations/production/' },
    ],
    sidebar: [
      {
        text: 'Guide',
        items: [
          { text: 'How it works', link: '/how-it-works/' },
          { text: 'Quick start', link: '/quick-start/' },
          { text: 'AWS setup', link: '/aws-setup/' },
        ],
      },
      {
        text: 'Concepts',
        items: [
          { text: 'Applications', link: '/concepts/applications/' },
          { text: 'Tokens', link: '/concepts/tokens/' },
          { text: 'Priorities and fair queueing', link: '/concepts/priorities/' },
          { text: 'Retries and idempotency', link: '/concepts/retries/' },
          { text: 'SES limits and quota', link: '/concepts/ses-limits/' },
          { text: 'Feedback and suppression', link: '/concepts/feedback/' },
          { text: 'Reputation gate', link: '/concepts/reputation/' },
          { text: 'Retention', link: '/concepts/retention/' },
        ],
      },
      {
        text: 'Sending',
        items: [
          { text: 'HTTP and Connect API', link: '/sending/api/' },
          { text: 'Go SDK', link: '/sending/go-sdk/' },
          { text: 'TypeScript SDK', link: '/sending/typescript-sdk/' },
          { text: 'Kotlin SDK', link: '/sending/kotlin-sdk/' },
          { text: 'SMTP submission', link: '/sending/smtp-submission/' },
          { text: 'SMTP relay', link: '/sending/smtp-relay/' },
        ],
      },
      {
        text: 'Reference',
        items: [
          { text: 'Configuration', link: '/configuration/' },
          { text: 'Admin commands', link: '/admin-commands/' },
          { text: 'Security and privacy', link: '/security/' },
        ],
      },
      {
        text: 'Operations',
        items: [
          { text: 'Running in production', link: '/operations/production/' },
          { text: 'Running replicas', link: '/operations/replicas/' },
          { text: 'Migrations and upgrading', link: '/operations/upgrading/' },
          { text: 'Health checks', link: '/operations/health/' },
          { text: 'Observability', link: '/operations/observability/' },
          { text: 'Retention jobs', link: '/operations/retention-jobs/' },
          { text: 'Troubleshooting', link: '/operations/troubleshooting/' },
        ],
      },
      {
        text: 'Development',
        items: [
          { text: 'Repository settings', link: '/development/repository/' },
          { text: 'Releasing', link: '/development/releasing/' },
        ],
      },
    ],
    socialLinks: [{ icon: 'github', link: 'https://github.com/kodbrew/openoutbox' }],
    search: { provider: 'local' },
    editLink: { pattern: 'https://github.com/kodbrew/openoutbox/edit/master/docs/:path' },
    footer: { message: 'Server under AGPL-3.0, SDKs under Apache-2.0.' },
  },
})
