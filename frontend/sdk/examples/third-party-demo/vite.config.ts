import { resolve } from 'node:path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const demoDir = __dirname
const sdkRoot = resolve(__dirname, '../..')

export default defineConfig({
  root: demoDir,
  plugins: [react()],
  resolve: {
    alias: {
      '@roami/agent-sdk/style.css': resolve(sdkRoot, 'src/ui/studio.css'),
      '@roami/agent-sdk/client': resolve(sdkRoot, 'src/client/index.ts'),
      '@roami/agent-sdk/react': resolve(sdkRoot, 'src/react/index.ts'),
      '@roami/agent-sdk/ui': resolve(sdkRoot, 'src/ui/index.ts'),
      '@roami/agent-sdk/element': resolve(sdkRoot, 'src/element/index.ts'),
      '@roami/agent-sdk/embed': resolve(sdkRoot, 'src/embed/index.ts'),
      '@roami/agent-sdk': resolve(sdkRoot, 'src/index.ts'),
    },
  },
  server: {
    host: '127.0.0.1',
    port: 5188,
    strictPort: false,
  },
  build: {
    outDir: resolve(demoDir, 'dist'),
    emptyOutDir: true,
  },
})
