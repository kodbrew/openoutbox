import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { fileURLToPath, URL } from 'node:url'

// The admin UI is served by the Go binary under /admin/ (internal/admin/ui embeds the build with -tags ui).
// `npm run dev` proxies the API and the OpenID Connect endpoints to a running `openoutbox serve`.
const backend = process.env.OO_DEV_BACKEND ?? 'http://127.0.0.1:8081'

export default defineConfig({
  base: '/admin/',
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  build: {
    outDir: '../internal/admin/ui/dist',
    emptyOutDir: true,
    sourcemap: false,
    chunkSizeWarningLimit: 900,
  },
  server: {
    port: 5174,
    proxy: {
      '/admin/api': { target: backend, changeOrigin: false },
      '/admin/auth': { target: backend, changeOrigin: false },
    },
  },
})
