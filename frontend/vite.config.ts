import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

declare const process: { env: { VITE_API_TARGET?: string } }

const target = process.env.VITE_API_TARGET || 'http://172.31.50.2:8800'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  cacheDir: '.vite',
  server: {
    proxy: {
      '/api': { target },
      '/healthz': { target },
      '/readyz': { target },
      '/ws': { target, ws: true },
    },
  },
})
