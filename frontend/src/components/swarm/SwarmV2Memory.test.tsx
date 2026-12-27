// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SwarmV2Workspace from './SwarmV2Workspace'
import type { SwarmV2Snapshot } from './swarm-api'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  openEventStream: vi.fn(),
  phone: true,
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  upload: vi.fn(),
  makeClipboardImageFile: (file: File) => file,
  openEventStream: mocks.openEventStream,
}))

vi.mock('../../layout', () => ({
  useLayout: () => ({
    size: mocks.phone ? 'compact' : 'large',
    phone: mocks.phone,
    desktop: !mocks.phone,
    landscape: false,
    coarse: mocks.phone,
    keyboard: 0,
    reducedMotion: false,
  }),
}))

vi.mock('../../i18n', () => ({
  useI18n: () => ({
    locale: 'zh-CN',
    t: (key: string, vars?: Record<string, string | number>) => {
      if (!vars) return key
      return Object.entries(vars).reduce((acc, [k, v]) => `${acc} ${k}=${v}`, key)
    },
  }),
}))

vi.mock('../cluster/node-url', () => ({
  nodeApi: (path: string) => `/api${path}`,
  nodePath: (path: string) => path,
  useCurrentNodeId: () => null,
}))

vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'claude', displayName: 'Claude Code', interactive: true, managed: true },
  ],
  agentDefinition: () => undefined,
}))

vi.mock('../agent/workspace/useAgentData', () => ({
  useAgentData: () => ({ value: undefined, loading: false }),
}))

vi.mock('../files/fileview/FileView', () => ({
  FileView: ({ path }: { path: string }) => <div data-testid="memory-file-view">{path}</div>,
}))

vi.mock('../chat/ExecutorSessionChat', () => ({
  default: () => <div data-testid="executor-session-chat" />,
}))

vi.mock('./studio/studio-scene', () => ({
  createStudio: () => ({
    update: vi.fn(),
    select: vi.fn(),
    highlight: vi.fn(),
    motion: vi.fn(),
    dispose: vi.fn(),
  }),
}))

const snapshot: SwarmV2Snapshot = {
  swarm: {
    id: 'sw-promo',
    slug: 'promo',
    name: 'Promo Team',
    projectId: 'proj-1',
    projectDir: '/repo/promo',
    paused: false,
    archived: false,
    createdMs: 1000,
    updatedMs: 1000,
  },
  members: [
    {
      id: 'mem-main',
      slug: 'main',
      name: 'Main',
      role: 'main',
      mission: 'Lead',
      missionVersion: 1,
      executor: 'claude',
      model: '',
      sessionId: 'sw-promo-main',
      paused: false,
      retired: false,
      lastError: '',
      state: 'idle',
      createdMs: 1000,
      updatedMs: 1000,
    },
  ],
  tasks: [],
  artifacts: [],
  crons: [],
  messages: [],
  messagesLoaded: true,
}

describe('SwarmV2Workspace mobile memory entry', () => {
  beforeEach(() => {
    mocks.phone = true
    mocks.api.mockReset()
    mocks.openEventStream.mockReset()
    mocks.openEventStream.mockImplementation(() => new Promise(() => {}))
    mocks.api.mockImplementation(async (_method: string, path: string) => {
      if (path === '/v2/swarms/sw-promo') return { data: snapshot }
      if (path.startsWith('/v2/swarms/sw-promo/memory?')) return { data: { content: 'managed memory', sha256: 'memory-sha' } }
      if (path === '/v2/swarms/sw-promo/memory/status') {
        throw Object.assign(new Error('NOT_FOUND'), { status: 404 })
      }
      return { data: [] }
    })
  })

  afterEach(() => {
    cleanup()
  })

  it('exposes the memory button on phone in normal state (without drift alerts) and opens the memory drawer', async () => {
    render(<SwarmV2Workspace swarmId="sw-promo" />)

    const memoryBtn = await screen.findByRole('button', { name: 'swarm.v2.memory.entry' })
    expect(memoryBtn.className).toContain('tt-act')
    expect(memoryBtn.className).toContain('ico')

    fireEvent.click(memoryBtn)
    expect((await screen.findByRole('textbox', { name: 'swarm.v2.memory.title' }) as HTMLTextAreaElement).value).toBe('managed memory')

    fireEvent.click(screen.getByRole('tab', { name: 'Main' }))
    await waitFor(() => {
      expect(mocks.api).toHaveBeenCalledWith('GET', expect.stringContaining('scope=member'))
    })
  })

  it('distinguishes drifted-only items from over-limit items and displays memory usage', async () => {
    mocks.api.mockImplementation(async (_method: string, path: string) => {
      if (path === '/v2/swarms/sw-promo') return { data: snapshot }
      if (path === '/v2/swarms/sw-promo/memory/status') {
        return {
          data: {
            items: [
              {
                scope: 'team',
                path: '.roami/teams/promo/MEMORY.md',
                exists: true,
                bytes: 4096,
                lines: 40,
                limitBytes: 32768,
                limitLines: 320,
                drifted: true,
                overLimit: false,
              },
            ],
          },
        }
      }
      return { data: [] }
    })

    render(<SwarmV2Workspace swarmId="sw-promo" />)

    await waitFor(() => {
      expect(screen.getByText(/swarm\.v2\.memory\.driftedOnlySummary/)).toBeTruthy()
    })
    expect(screen.getByRole('button', { name: 'swarm.v2.memory.sync' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'swarm.v2.memory.preview' }))
    await waitFor(() => {
      expect(screen.getByText('4.0 / 32 KB')).toBeTruthy()
    })
  })
})
