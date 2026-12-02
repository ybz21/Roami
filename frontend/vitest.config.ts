import { defineConfig } from 'vitest/config'

// 纯逻辑测试默认跑 node；需要真实 DOM 交互的组件测试在文件头用
// @vitest-environment jsdom 单独切换环境。
export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.{ts,tsx}'],
    // Too many parallel jsdom workers can exhaust the per-test timeout on busy hosts.
    minWorkers: 1,
    maxWorkers: 4,
  },
})
