import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { port: 5186, strictPort: true, ...(process.env.SBCTL_E2E === '1' ? { watch: null, hmr: false } : {}) },
  preview: { port: 4186, strictPort: true },
})
