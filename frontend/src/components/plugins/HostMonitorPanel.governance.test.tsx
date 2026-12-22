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
    { category: 'orphan', count: 1, cpuPercent: 0.0, rssBytes: 90 * MB, swapBytes: 10 * MB, totalBytes: 100 * MB },
    { category: 'other', count: 20, cpuPercent: 2.0, rssBytes: 1 * GB, swapBytes: 0, totalBytes: 1 * GB },
  ],
  sessions: [
    {
      scope: 'roami-native-pane-idle1.scope',
      sessionHint: 'sess-alpha',
      agent: 'claude',
      pids: [5001],
      mainPid: 5001,
      cpuPercent: 1.5,
      rssBytes: 550 * MB,
      swapBytes: 120 * MB,
      memLimitBytes: 1100 * MB,
      limitPercent: 50,
      frozen: false,
    },
    {
      scope: 'roami-native-pane-active2.scope',
      sessionHint: 'sess-active',
      agent: 'codex',
      pids: [5002],
      mainPid: 5002,
      cpuPercent: 4.0,
      rssBytes: 600 * MB,
      swapBytes: 0,
      frozen: false,
    },
  ],
  processes: [
    {
      pid: 6001,
      ppid: 6000,
      startTime: 888777,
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
      startTime: 111222,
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
    count: 1,
    totalBytes: 100 * MB,
    items: [{ pid: 9001, name: 'roami-term', cmdline: '/tmp/TestNative/roami-term', rssBytes: 90 * MB, swapBytes: 10 * MB, reason: 'test-tmp-orphan' }],
  },
}

// Realistic GET /sessions roster: NO pid or scope fields (matches internal/api/sessions/native_sessions.go).
// Uses RFC3339 ISO string for last_activity to verify both numeric unix and ISO timestamps work.
const realRoster = [
  { name: 'sess-alpha', id: 'sess-alpha', label: 'Alpha Agent', agent: 'claude', attached: 0, last_activity: new Date(Date.now() - 30 * 60_000).toISOString(), state: 'live' },
  { name: 'sess-active', id: 'sess-active', label: 'Active Codex', agent: 'codex', attached: 1, last_activity: String(Math.floor(Date.now() / 1000) - 5), state: 'live' },
]

afterEach(() => {
  cleanup()
  apiMock.mockReset()
})

describe('HostMonitorPanel governance console', () => {
  it('maps real /sessions roster via sessionHint (without pid/scope), filters batch reclaim to idle sessions, and runs history range queries', async () => {
    apiMock.mockImplementation(async (method: string, path: string, body?: any) => {
      if (path === '/sessions') return realRoster
      if (body?.command === 'host-monitor.stats') return sampleSnap
      if (body?.command === 'host-monitor.breakdown') return sampleBreakdown
      if (body?.command === 'host-monitor.history') {
        return { range: body.args?.range || '24h', points: sampleSnap.history }
      }
      if (method === 'POST' && path === '/sessions/sess-alpha/reclaim') return { reclaimed: 64 * MB }
      return {}
    })

    render(
      <AntApp>
        <HostMonitorPanel pluginId="roam.host-monitor" enabled t={(k) => k} />
      </AntApp>,
    )

    await waitFor(() => expect(screen.getByText('devbox')).toBeTruthy())
    await waitFor(() => expect(screen.getByText('Alpha Agent')).toBeTruthy())
    expect(screen.getByText('Active Codex')).toBeTruthy()
    expect(screen.getByText('plugins.monitor.zramLabel')).toBeTruthy()
    expect(screen.getByText('plugins.monitor.diskSwapLabel')).toBeTruthy()

    // Batch compress idle pages MUST ONLY hit detached sess-alpha, NEVER attached sess-active!
    fireEvent.click(screen.getByRole('button', { name: /plugins\.monitor\.compressIdle/ }))
    await waitFor(() => expect(apiMock).toHaveBeenCalledWith('POST', '/sessions/sess-alpha/reclaim'))
    expect(apiMock).not.toHaveBeenCalledWith('POST', '/sessions/sess-active/reclaim')
    // RFC3339 last_activity parsed into idle duration badge
    expect(screen.getByText('plugins.monitor.idleMin')).toBeTruthy()

    // Switch history range to 24h -> triggers host-monitor.history, while stats stays lightweight (args: {})
    fireEvent.click(screen.getByRole('button', { name: '24h' }))
    await waitFor(() =>
      expect(apiMock).toHaveBeenCalledWith(
        'POST',
        '/plugins/roam.host-monitor/run',
        { command: 'host-monitor.history', args: { range: '24h' } },
        expect.anything(),
      ),
    )
    const statsCalls = apiMock.mock.calls.filter((c) => c[2]?.command === 'host-monitor.stats')
    expect(statsCalls.length).toBeGreaterThan(0)
    for (const c of statsCalls) {
      expect(c[2].args).toEqual({})
    }
  })

  it('skips batch reclaim when /sessions roster fails (never assumes unmatched sessions are idle)', async () => {
    apiMock.mockImplementation(async (_method: string, path: string, body?: any) => {
      if (path === '/sessions') throw new Error('roster unavailable')
      if (body?.command === 'host-monitor.stats') return sampleSnap
      if (body?.command === 'host-monitor.breakdown') return sampleBreakdown
      return {}
    })

    render(
      <AntApp>
        <HostMonitorPanel pluginId="roam.host-monitor" enabled t={(k) => k} />
      </AntApp>,
    )

    await waitFor(() => expect(screen.getAllByText('sess-alpha').length).toBeGreaterThan(0))
    fireEvent.click(screen.getByRole('button', { name: /plugins\.monitor\.compressIdle/ }))
    await waitFor(() => expect(screen.getByText('plugins.monitor.batchReclaimEmpty')).toBeTruthy())
    expect(apiMock).not.toHaveBeenCalledWith('POST', '/sessions/sess-alpha/reclaim')
  })

  it('pauses all polling when active=false (inactive tab)', async () => {
    apiMock.mockResolvedValue(sampleSnap)
    render(
      <AntApp>
        <HostMonitorPanel pluginId="roam.host-monitor" enabled active={false} t={(k) => k} />
      </AntApp>,
    )
    await new Promise((r) => setTimeout(r, 40))
    expect(apiMock).not.toHaveBeenCalled()
  })

  it('hides actions on protected processes, confirms container stop and process terminate with startTime, and lists orphans in modal with error handling', async () => {
    apiMock.mockImplementation(async (_method: string, path: string, body?: any) => {
      if (path === '/sessions') return realRoster
      if (body?.command === 'host-monitor.stats') {
        // Low available RAM (< diskSwap 5G + 2G) -> disables Clear swap with visible inline reason!
        return { ...sampleSnap, memory: { ...sampleSnap.memory, available: 4 * GB } }
      }
      if (body?.command === 'host-monitor.breakdown') return sampleBreakdown
      if (body?.command === 'host-monitor.container-stop') return { name: 'omniroute', ok: true }
      if (body?.command === 'host-monitor.process-action') return { pid: 6001, action: 'terminate', ok: true }
      if (body?.command === 'host-monitor.clean-orphans') {
        if (body.args?.apply === '1') throw new Error('permission denied')
        return { applied: false, matched: 1, totalBytes: 100 * MB, items: sampleBreakdown.orphans.items }
      }
      return {}
    })

    render(
      <AntApp>
        <HostMonitorPanel pluginId="roam.host-monitor" enabled t={(k) => k} />
      </AntApp>,
    )

    await waitFor(() => expect(screen.getByText('plugins.monitor.swapHeadroomHint')).toBeTruthy())
    const clearBtn = screen.getByRole('button', { name: 'plugins.monitor.swapClear' }) as HTMLButtonElement
    expect(clearBtn.disabled).toBe(true)

    // Switch to Processes & Containers tab
    fireEvent.click(screen.getByRole('tab', { name: 'plugins.monitor.tabProcs' }))
    await waitFor(() => expect(screen.getByText('roami')).toBeTruthy())
    expect(screen.getByText('plugins.monitor.protectedLock')).toBeTruthy()

    // Stop container -> opens confirmation modal -> calls container-stop
    fireEvent.click(screen.getByRole('button', { name: /plugins\.monitor\.stopContainer/ }))
    await waitFor(() => expect(screen.getAllByText('plugins.monitor.confirmStopContainerTitle').length).toBeGreaterThan(0))
    const stopConfirmBtns = screen.getAllByRole('button', { name: /plugins\.monitor\.stopContainer/ })
    fireEvent.click(stopConfirmBtns[stopConfirmBtns.length - 1])
    await waitFor(() =>
      expect(apiMock).toHaveBeenCalledWith(
        'POST',
        '/plugins/roam.host-monitor/run',
        { command: 'host-monitor.container-stop', args: { name: 'omniroute' } },
        expect.anything(),
      ),
    )

    // Terminate chrome process -> passes startTime to process-action
    fireEvent.click(screen.getByRole('button', { name: 'plugins.monitor.terminate' }))
    await waitFor(() => expect(screen.getAllByText('plugins.monitor.confirmTerminateTitle').length).toBeGreaterThan(0))
    const termConfirmBtns = screen.getAllByRole('button', { name: 'plugins.monitor.terminate' })
    fireEvent.click(termConfirmBtns[termConfirmBtns.length - 1])
    await waitFor(() =>
      expect(apiMock).toHaveBeenCalledWith(
        'POST',
        '/plugins/roam.host-monitor/run',
        { command: 'host-monitor.process-action', args: { pid: '6001', action: 'terminate', startTime: '888777' } },
        expect.anything(),
      ),
    )

    // Switch to Auto Patrol & Hosts tab -> Clean orphans shows preview item list & handles apply error cleanly
    fireEvent.click(screen.getByRole('tab', { name: 'plugins.monitor.tabPatrol' }))
    await waitFor(() => expect(screen.getByText('host-primary')).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: /plugins\.monitor\.cleanOrphans/ }))
    await waitFor(() => expect(screen.getAllByText('plugins.monitor.confirmCleanOrphansTitle').length).toBeGreaterThan(0))
    expect(screen.getByText(/roami-term/)).toBeTruthy()
    const cleanConfirmBtns = screen.getAllByRole('button', { name: /plugins\.monitor\.cleanOrphans/ })
    fireEvent.click(cleanConfirmBtns[cleanConfirmBtns.length - 1])
    await waitFor(() =>
      expect(apiMock).toHaveBeenCalledWith(
        'POST',
        '/plugins/roam.host-monitor/run',
        { command: 'host-monitor.clean-orphans', args: { apply: '1' } },
        expect.anything(),
      ),
    )
    await waitFor(() => expect(screen.getByText('plugins.monitor.cleanOrphansFailed')).toBeTruthy())
  })
})
