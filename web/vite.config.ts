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
  resolve: {
    dedupe: ['react', 'react-dom'],
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  // The mobile drawer loads separately in production. Prebundle its subpath
  // during development so the first mobile navigation does not re-optimize
  // shared React modules while the tab still holds the previous module graph.
  optimizeDeps: { include: ['antd', 'antd/es/drawer'] },
  // Keep even tiny Unicode shards as same-origin files. The Go CSP only allows font-src 'self'.
  build: {
    assetsInlineLimit: path => /\.woff2?$/i.test(path) ? false : undefined,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: 'vendor-react', test: /node_modules[\\/](?:react|react-dom|scheduler|react-is)[\\/]/, priority: 40 },
            { name: 'vendor-tanstack', test: /node_modules[\\/]@tanstack[\\/]/, priority: 30 },
            { name: 'vendor-charts', test: /node_modules[\\/](?:recharts|d3-[^\\/]+|victory-vendor|@reduxjs|redux)[\\/]/, priority: 30 },
            { name: 'vendor-antd-icons', test: /node_modules[\\/]@ant-design[\\/]/, priority: 25 },
            { name: 'vendor-antd-rc', test: /node_modules[\\/](?:rc-[^\\/]+|@rc-component)[\\/]/, priority: 22 },
            { name: 'vendor-antd', test: /node_modules[\\/]antd[\\/]/, priority: 20 },
            { name: 'vendor-ui', test: /node_modules[\\/](?:@base-ui|lucide-react)[\\/]/, priority: 15 },
          ],
        },
      },
    },
  },
  server: { port: 5186, strictPort: true, ...(process.env.SBCTL_E2E === '1' ? { watch: null, hmr: false } : {}) },
  preview: { port: 4186, strictPort: true },
})
