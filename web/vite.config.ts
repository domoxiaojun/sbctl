import { fileURLToPath, URL } from 'node:url'
import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

function blockDemoInProduction(): Plugin {
  return {
    name: 'sbctl-block-demo-in-production',
    apply: 'build',
    resolveId(source) {
      if (process.env.VITE_DEMO_MODE === 'true') return null
      const normalized = source.replace(/\\/g, '/')
      if (normalized.includes('/src/demo/') || normalized.startsWith('@/demo/') || /(?:^|\/)demo\//.test(normalized)) {
        throw new Error(`Demo module import forbidden in production build: ${source}`)
      }
      return null
    },
  }
}

export default defineConfig({
  plugins: [blockDemoInProduction(), react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { port: 5186, strictPort: true, ...(process.env.SBCTL_E2E === '1' ? { watch: null, hmr: false } : {}) },
  preview: { port: 4186, strictPort: true },
})
