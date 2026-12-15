import os from 'node:os'
import { defineConfig } from 'vitest/config'

// 纯逻辑测试默认跑 node；需要真实 DOM 交互的组件测试在文件头用
// @vitest-environment jsdom 单独切换环境。
const maxWorkers = Math.min(8, Math.max(4, Math.floor(os.cpus().length / 2)))

export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.{ts,tsx}'],
    // Cap parallel jsdom workers to half the host cores (max 8) to avoid per-test timeout starvation.
    minWorkers: 1,
    maxWorkers,
  },
})
