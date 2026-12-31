import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

const apiTarget = process.env.SBCTL_API_TARGET || 'http://127.0.0.1:8080'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    dedupe: ['react', 'react-dom'],
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  optimizeDeps: { include: ['antd'] },
  // Keep even tiny Unicode shards as same-origin files. The Go CSP only allows font-src 'self'.
  build: {
    assetsInlineLimit: path => /\.woff2?$/i.test(path) ? false : undefined,
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: 'vendor-react', test: /node_modules[\\/](?:react|react-dom|scheduler|react-is)[\\/]/, priority: 40 },
            { name: 'vendor-utils', test: /node_modules[\\/](?:clsx|tailwind-merge|class-variance-authority)[\\/]/, priority: 35 },
            { name: 'vendor-tanstack', test: /node_modules[\\/]@tanstack[\\/]/, priority: 30 },
            { name: 'vendor-antd-icons', test: /node_modules[\\/]@ant-design[\\/]/, priority: 25 },
            { name: 'vendor-antd-rc', test: /node_modules[\\/](?:rc-[^\\/]+|@rc-component)[\\/]/, priority: 22 },
            { name: 'vendor-antd', test: /node_modules[\\/]antd[\\/]/, priority: 20 },
            { name: 'vendor-charts', test: /node_modules[\\/](?:recharts|d3-[^\\/]+|victory-vendor|@reduxjs|redux|immer)[\\/]/, priority: 18 },
            { name: 'vendor-ui', test: /node_modules[\\/]lucide-react[\\/]/, priority: 15 },
          ],
        },
      },
    },
  },
  server: {
    port: 5186,
    strictPort: true,
    proxy: {
      '/api': { target: apiTarget, changeOrigin: true },
    },
  },
  preview: { port: 4186, strictPort: true },
})
