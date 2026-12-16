import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  site: 'https://kodbrew.github.io',
  base: '/openoutbox',
  integrations: [
    starlight({
      title: 'OpenOutbox',
      description: 'A self-hosted mail sending service on Amazon SES.',
      social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/kodbrew/openoutbox' }],
      customCss: ['./src/styles/custom.css'],
      sidebar: [
        {
          label: 'Start',
          items: [
            { label: 'Introduction', slug: 'index' },
            { label: 'Quick start', slug: 'quick-start' },
            { label: 'AWS setup', slug: 'aws-setup' },
          ],
        },
        {
          label: 'Concepts',
          items: [
            { label: 'Applications', slug: 'concepts/applications' },
            { label: 'Tokens', slug: 'concepts/tokens' },
            { label: 'Priorities and fair queueing', slug: 'concepts/priorities' },
            { label: 'Retries and idempotency', slug: 'concepts/retries' },
            { label: 'SES limits and quota', slug: 'concepts/ses-limits' },
            { label: 'Feedback and suppression', slug: 'concepts/feedback' },
            { label: 'Reputation gate', slug: 'concepts/reputation' },
            { label: 'Retention', slug: 'concepts/retention' },
          ],
        },
        {
          label: 'Sending',
          items: [
            { label: 'HTTP and Connect API', slug: 'sending/api' },
            { label: 'Go SDK', slug: 'sending/go-sdk' },
            { label: 'TypeScript SDK', slug: 'sending/typescript-sdk' },
            { label: 'SMTP submission', slug: 'sending/smtp-submission' },
            { label: 'SMTP relay', slug: 'sending/smtp-relay' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { label: 'Configuration', slug: 'configuration' },
            { label: 'Admin commands', slug: 'admin-commands' },
          ],
        },
        {
          label: 'Operations',
          items: [
            { label: 'Running replicas', slug: 'operations/replicas' },
            { label: 'Migrations and upgrading', slug: 'operations/upgrading' },
            { label: 'Health checks', slug: 'operations/health' },
            { label: 'Observability', slug: 'operations/observability' },
            { label: 'Retention jobs', slug: 'operations/retention-jobs' },
          ],
        },
        { label: 'Security and privacy', slug: 'security' },
        {
          label: 'Development',
          items: [{ label: 'Repository settings', slug: 'development/repository' }],
        },
      ],
    }),
  ],
});
