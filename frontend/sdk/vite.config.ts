import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: 'dist',
    emptyOutDir: false,
    cssCodeSplit: false,
    assetsInlineLimit: 16384,
    lib: {
      entry: {
        index: resolve(__dirname, 'src/index.ts'),
        'client/index': resolve(__dirname, 'src/client/index.ts'),
        'react/index': resolve(__dirname, 'src/react/index.ts'),
        'ui/index': resolve(__dirname, 'src/ui/index.ts'),
        'element/index': resolve(__dirname, 'src/element/index.ts'),
        'embed/index': resolve(__dirname, 'src/embed/index.ts'),
      },
      formats: ['es'],
    },
    rollupOptions: {
      external: ['react', 'react-dom', 'react/jsx-runtime', 'react-dom/client'],
      output: {
        assetFileNames: (assetInfo) => {
          if (assetInfo.name?.endsWith('.css')) return 'style.css'
          return 'assets/[name]-[hash][extname]'
        },
      },
    },
  },
})
