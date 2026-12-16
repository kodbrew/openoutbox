import { defineConfig } from 'vitest/config'
import { fileURLToPath, URL } from 'node:url'

// Tests run in node: components are checked with react-dom/server, the API client with a stubbed fetch.
export default defineConfig({
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  test: {
    environment: 'node',
    include: ['src/**/*.test.{ts,tsx}'],
  },
})
