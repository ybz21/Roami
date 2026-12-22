// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { afterEach, describe, expect, it, vi } from 'vitest'
import HostMonitorPanel, { type BreakdownSnapshot, type Snapshot } from './HostMonitorPanel'

const apiMock = vi.fn()
vi.mock('../../api', () => ({
  api: (...args: any[]) => apiMock(...args),
}))

const GB = 1024 ** 3
const MB = 1024 ** 2

const sampleSnap: Snapshot = {
  time: '2026-12-22T10:00:00Z',
  host: { hostname: 'devbox', os: 'Ubuntu 24.04', kernel: '6.8.0', arch: 'amd64', uptimeSec: 90000, load1: 1.5, load5: 1.2, load15: 0.9 },
  cpu: { model: 'i7-14650HX', cores: 24, usagePercent: 22, perCore: [20, 30, 15, 25], tempC: 55 },
  memory: { total: 32 * GB, used: 16 * GB, available: 14 * GB, usagePercent: 50, swapTotal: 24 * GB, swapUsed: 17 * GB },
  disks: [{ device: '/dev/nvme0n1p2', mount: '/', fsType: 'ext4', total: 500 * GB, used: 200 * GB, free: 300 * GB, usagePercent: 40 }],
  gpus: null,
  network: { rxBytesPerSec: 1200000, txBytesPerSec: 100000 },
  history: [
    { t: 1766370000, cpu: 20, mem: 50, swap: 60, gpu: 0, rx: 1000, tx: 500 },
    { t: 1766370003, cpu: 24, mem: 52, swap: 62, gpu: 0, rx: 1200, tx: 600 },
  ],
}

const sampleBreakdown: BreakdownSnapshot = {
  time: '2026-12-22T10:00:00Z',
  zram: {
    active: true,
    diskSize: 16 * GB,
    origDataSize: 12 * GB,
    comprDataSize: 1.8 * GB,
    memUsedTotal: 2 * GB,
    ratio: 6.0,
    algorithm: 'zstd',
  },
  diskSwap: {
    total: 8 * GB,
    used: 5 * GB,
    usagePercent: 62.5,
    devices: ['/swap.img'],
  },
  psi: {
    available: true,
    cpuSomeAvg10: 1.2,
    cpuSomeAvg60: 0.9,
    memSomeAvg10: 0.3,
    memFullAvg10: 0.0,
  },
  summary: [
    { category: 'agent', count: 10, cpuPercent: 8.5, rssBytes: 6 * GB, swapBytes: 2 * GB, totalBytes: 8 * GB },
    { category: 'chrome', count: 8, cpuPercent: 5.0, rssBytes: 2 * GB, swapBytes: 200 * MB, totalBytes: 2.2 * GB },
    { category: 'docker', count: 2, cpuPercent: 1.5, rssBytes: 500 * MB, swapBytes: 100 * MB, totalBytes: 600 * MB },
    { category: 'term', count: 2, cpuPercent: 0.5, rssBytes: 200 * MB, swapBytes: 0, totalBytes: 200 * MB },
    { category: 'orphan', count: 3, cpuPercent: 0.0, rssBytes: 90 * MB, swapBytes: 10 * MB, totalBytes: 100 * MB },
    { category: 'other', count: 20, cpuPercent: 2.0, rssBytes: 1 * GB, swapBytes: 0, totalBytes: 1 * GB },
  ],
  sessions: [
    {
      scope: 'roami-native-pane-live1.scope',
      agent: 'claude',
      pids: [5001],
      mainPid: 5001,
      cpuPercent: 1.5,
      rssBytes: 550 * MB,
      swapBytes: 120 * MB,
      frozen: false,
    },
  ],
  processes: [
    {
      pid: 6001,
      ppid: 6000,
      name: 'chrome',
      cmdline: '/usr/bin/chrome --type=renderer',
      category: 'chrome',
      cpuPercent: 3.2,
      rssBytes: 380 * MB,
      swapBytes: 10 * MB,
      nice: 0,
    },
    {
      pid: 7001,
      ppid: 1,
      name: 'roami',
      cmdline: '/usr/local/bin/roami server',
      category: 'other',
      cpuPercent: 1.2,
      rssBytes: 120 * MB,
      swapBytes: 0,
      nice: 0,
      protected: true,
      protectReason: 'roami-core',
    },
  ],
  containers: [
    {
      id: 'abc123',
      name: 'omniroute',
      image: 'omniroute:latest',
      status: 'Up 2 weeks',
      cpuPercent: 0.6,
      memBytes: 320 * MB,
    },
  ],
  termHosts: [
    { pid: 3001, label: 'host-primary', rssBytes: 20 * MB, swapBytes: 0, panes: 2, draining: false, orphan: false },
  ],
  orphans: {
    count: 3,
    totalBytes: 100 * MB,
    items: [{ pid: 9001, name: 'roami-term', cmdline: '/tmp/TestNative/roami-term', rssBytes: 90 * MB, swapBytes: 10 * MB, reason: 'test-tmp-orphan' }],
  },
}

afterEach(() => {
  cleanup()
  apiMock.mockReset()
})

describe('HostMonitorPanel governance console', () => {
  it('renders zram vs disk swap split, PSI, attribution bar, and session actions', async () => {
    apiMock.mockImplementation(async (method: string, path: string, body?: any) => {
      if (path === '/sessions') {
        return [{ name: 'sess-alpha', label: 'Alpha Agent', agent: 'claude', pid: 5001, attached: 0 }]
      }
      if (body?.command === 'host-monitor.stats') return sampleSnap
      if (body?.command === 'host-monitor.breakdown') return sampleBreakdown
      if (body?.command === 'host-monitor.history') {
        return { range: body.args?.range || '24h', points: sampleSnap.history }
      }
      if (method === 'POST' && path === '/sessions/sess-alpha/reclaim') {
        return { reclaimed: 64 * MB }
      }
      return {}
    })

    render(
      <AntApp>
        <HostMonitorPanel pluginId="roam.host-monitor" enabled t={(k) => k} />
      </AntApp>,
    )

    await waitFor(() => expect(screen.getByText('devbox')).toBeTruthy())
    await waitFor(() => expect(screen.getByText('PSI 1.2%')).toBeTruthy())
    expect(screen.getByText('plugins.monitor.zramLabel')).toBeTruthy()
    expect(screen.getByText('plugins.monitor.diskSwapLabel')).toBeTruthy()
    expect(screen.getByText('Alpha Agent')).toBeTruthy()

    // Switch history range to 24h -> triggers host-monitor.history
    fireEvent.click(screen.getByRole('button', { name: '24h' }))
    await waitFor(() =>
      expect(apiMock).toHaveBeenCalledWith(
        'POST',
        '/plugins/roam.host-monitor/run',
        { command: 'host-monitor.history', args: { range: '24h' } },
        { signal: undefined },
      ),
    )

    // Reclaim cold pages on mapped session -> calls existing /sessions/:name/reclaim API
    fireEvent.click(screen.getByRole('button', { name: 'plugins.monitor.reclaim' }))
    await waitFor(() => expect(apiMock).toHaveBeenCalledWith('POST', '/sessions/sess-alpha/reclaim'))

    // Clicking Chrome category chip switches to Processes & Containers tab and filters to chrome
    fireEvent.click(screen.getAllByRole('button', { name: /plugins\.monitor\.cat\.chrome/ })[1])
    await waitFor(() => expect(screen.getByText('chrome')).toBeTruthy())
    expect(screen.queryByText('omniroute')).toBeNull()

    // Switch to Auto Patrol & Hosts tab
    fireEvent.click(screen.getByRole('tab', { name: 'plugins.monitor.tabPatrol' }))
    await waitFor(() => expect(screen.getByText('host-primary')).toBeTruthy())
    expect(screen.getByRole('button', { name: 'plugins.monitor.cleanOrphans' })).toBeTruthy()
  })
})
