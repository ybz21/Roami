import os from 'node:os'
import { defineConfig } from 'vitest/config'

// 纯逻辑测试默认跑 node；需要真实 DOM 交互的组件测试在文件头用
// @vitest-environment jsdom 单独切换环境。
const maxWorkers = Math.min(12, Math.max(4, Math.floor(os.cpus().length / 2)))

export default defineConfig({
  test: {
    environment: 'node',
    pool: 'threads',
    setupFiles: ['./vitest.setup.mjs'],
    include: ['src/**/*.test.{ts,tsx}'],
    // Cap parallel jsdom worker threads to half the host cores (max 12) to avoid timeout starvation.
    minWorkers: 1,
    maxWorkers,
  },
})
