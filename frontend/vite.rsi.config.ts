import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// Standalone offline RSI Case Runner UI build; never bundled into main frontend/dist.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: 'dist-rsi',
    emptyOutDir: true,
    chunkSizeWarningLimit: 900,
    rollupOptions: {
      input: resolve(__dirname, 'rsi.html'),
    },
  },
  server: {
    port: 5174,
    proxy: {
      '/api': {
        target: process.env.ROAMI_RSI_API || 'http://127.0.0.1:13580',
        changeOrigin: true,
      },
    },
  },
})
