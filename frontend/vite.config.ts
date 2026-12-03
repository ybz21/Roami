import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import { readFileSync, readdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const pdfResources = ['cmaps', 'standard_fonts'].flatMap(directory => {
  const root = new URL(`./node_modules/pdfjs-dist/${directory}/`, import.meta.url)
  return readdirSync(root).map(name => ({ path: `pdfjs/${directory}/${name}`, source: fileURLToPath(new URL(name, root)) }))
})

// 开发期把 /api（含 WebSocket）代理到后端 Gin（:13579）
export default defineConfig({
  plugins: [react(), {
    name: 'pdf-document-resources',
    generateBundle() {
      for (const resource of pdfResources) this.emitFile({ type: 'asset', fileName: resource.path, source: readFileSync(resource.source) })
    },
    configureServer(server) {
      server.middlewares.use((request, response, next) => {
        const resource = pdfResources.find(item => '/' + item.path === request.url?.split('?')[0])
        if (!resource) return next()
        response.setHeader('Content-Type', 'application/octet-stream')
        response.end(readFileSync(resource.source))
      })
    },
  }],
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    reportCompressedSize: false, // compress-dist.mjs writes the actual gzip and Brotli assets.
    chunkSizeWarningLimit: 900,
    rollupOptions: {
      output: {
        onlyExplicitManualChunks: true,
        manualChunks(id) {
          // Keep the preload and CommonJS helpers out of feature chunks used by dynamic imports.
          if (id.includes('vite/preload-helper') || id === '\0commonjsHelpers.js') return 'module-runtime'
          const dependency = id.split(/[\\/]node_modules[\\/]/).at(-1)
          if (!dependency || dependency === id) return
          const segments = dependency.split(/[\\/]/)
          const pkg = segments.slice(0, dependency.startsWith('@') ? 2 : 1).join('/')

          if (pkg === 'echarts' && id.endsWith('echarts.min.js?raw')) return 'okr-chart-runtime'
          if (pkg === 'echarts' || pkg === 'zrender') return 'usage-charts'
          if (pkg === 'monaco-editor' || pkg.startsWith('@monaco-editor/') || pkg === 'state-local') return 'monaco'
          if (pkg === 'three') return 'swarm-three'
          if (pkg === 'pdfjs-dist' && !id.includes('?url')) return 'pdf'
          if (pkg === 'docx-preview') return 'office-docx'
          if (pkg === 'xlsx-js-style') return 'office-xlsx'
          if (pkg === '@jvmr/pptx-to-html') return 'office-pptx'
          if (pkg.startsWith('@xterm/')) return 'xterm'
          if (pkg === '@babel/runtime') return 'module-runtime'
          if (pkg === 'antd' || pkg.startsWith('@ant-design/') || pkg.startsWith('@rc-component/') || pkg.startsWith('rc-')) return 'antd'
          if (pkg === 'react' || pkg === 'react-dom' || pkg === 'scheduler') return 'react'
          // Rollup keeps shared dependencies and Mermaid's per-diagram imports on their own boundaries.
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      // 后端默认开自签 HTTPS（start.sh 里 TLS 默认 on，手机用麦克风/剪贴板需要安全上下文），
      // 所以这里也得走 https + secure:false 收自签证书；写死 http 会让 dev 模式下
      // /api 一律 400/502。要指到别的实例就设 ROAM_DEV_API。
      '/api': {
        target: process.env.ROAM_DEV_API || 'https://127.0.0.1:13579',
        changeOrigin: true, ws: true, secure: false,
      },
    },
  },
})
