import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { RoamiClient } from '../client'
import { RoamiProvider } from './provider'
import { useAgentSession } from './use-agent-session'

interface RecordedCreateBody {
  agent?: string
  workspaceId?: string
  workspace?: { mode?: string; path?: string }
  scopeKey?: string
}

function createWorkspaceLifecycleHarness() {
  const createBodies: RecordedCreateBody[] = []
  const switchBodies: Array<{ sessionId: string; body: Record<string, unknown> }> = []
  let nextSess = 2

  const sessions = new Map<string, Record<string, unknown>>([
    [
      'sess_a',
      {
        sessionId: 'sess_a',
        workspaceId: 'ws_a',
        scopeKey: 'plan:a',
        title: 'Plan A',
        agent: 'claude',
        workdir: '/srv/workspaces/project-a',
        folders: [{ alias: 'docs', type: 'path', path: '/srv/workspaces/docs', access: 'ro' }],
        skills: [{ source: 'inline', name: 'chem-check', skillMd: '---\nname: chem-check\n---\nCheck.' }],
        mcps: [{ name: 'chem-sim', transport: 'streamable_http', url: 'https://mcp.example.com/chem' }],
        nativeSession: false,
        createdAt: '2026-12-15T00:00:00Z',
      },
    ],
    [
      'sess_b',
      {
        sessionId: 'sess_b',
        workspaceId: 'ws_b',
        scopeKey: 'plan:a',
        title: 'Plan B',
        agent: 'codex',
        workdir: '/srv/workspaces/project-b',
        folders: [],
        skills: [],
        mcps: [],
        nativeSession: false,
        createdAt: '2026-12-15T00:01:00Z',
      },
    ],
  ])

  const workspaceFiles = new Map<string, { mode: string; workdir: string; files: Array<{ path: string; isDir: boolean; size: number }> }>([
    ['ws_a', { mode: 'path', workdir: '/srv/workspaces/project-a', files: [{ path: 'README.md', isDir: false, size: 64 }] }],
    ['ws_b', { mode: 'path', workdir: '/srv/workspaces/project-b', files: [{ path: 'plan-b.md', isDir: false, size: 128 }] }],
  ])

  const mockFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method || 'GET'
    const json = (data: unknown, status = 200) =>
      new Response(JSON.stringify(status >= 400 ? { error: data } : { data }), {
        status,
        headers: { 'content-type': 'application/json' },
      })

    if (url.includes('/api/sdk/agents')) {
      return json({
        agents: [
          { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false },
          { kind: 'codex', displayName: 'Codex', interactive: true, models: true, renderedChat: true, hotReloadable: false },
        ],
      })
    }
    if (url.includes('/api/sdk/skills') || url.includes('/api/sdk/mcps')) {
      return json({ skills: [], mcps: [] })
    }
    if (url.includes('/api/sdk/sessions/ensure') && method === 'POST') {
      return json({ session: sessions.get('sess_a'), resumed: true })
    }
    if (url.endsWith('/api/sdk/sessions') && method === 'GET') {
      return json({ sessions: Array.from(sessions.values()) })
    }
    if (url.includes('/api/sdk/sessions') && url.includes('/switch-agent') && method === 'POST') {
      const match = url.match(/\/api\/sdk\/sessions\/([^/]+)\/switch-agent/)
      const prevId = match?.[1] || ''
      const prev = sessions.get(prevId)!
      const body = JSON.parse(String(init?.body || '{}')) as Record<string, unknown>
      switchBodies.push({ sessionId: prevId, body })
      const newId = `sess_sw_${nextSess++}`
      const switched = {
        ...prev,
        sessionId: newId,
        agent: String(body.agent || 'codex'),
      }
      sessions.set(newId, switched)
      return json({
        session: switched,
        previousSessionId: prevId,
        strategy: body.strategy || 'clean',
      })
    }
    if (url.endsWith('/api/sdk/sessions') && method === 'POST') {
      const body = JSON.parse(String(init?.body || '{}')) as RecordedCreateBody
      createBodies.push(body)
      if (body.workspace?.path === '/etc/forbidden') {
        return json({ code: 'FORBIDDEN_BY_POLICY', message: 'path outside allowed roots' }, 403)
      }
      const id = `sess_new_${nextSess++}`
      let wsId = body.workspaceId || ''
      let workdir = body.workspace?.path || '/srv/workspaces/ephemeral'
      if (wsId && workspaceFiles.has(wsId)) {
        workdir = workspaceFiles.get(wsId)!.workdir
      } else {
        wsId = `ws_${nextSess}`
        workspaceFiles.set(wsId, {
          mode: body.workspace?.mode || 'path',
          workdir,
          files: [{ path: `${wsId}.txt`, isDir: false, size: 12 }],
        })
      }
      const created = {
        sessionId: id,
        workspaceId: wsId,
        scopeKey: body.scopeKey || 'plan:a',
        title: 'New Session',
        agent: body.agent || 'claude',
        workdir,
        folders: [],
        skills: [],
        mcps: [],
        nativeSession: false,
        createdAt: '2026-12-15T00:05:00Z',
      }
      sessions.set(id, created)
      return json(created)
    }
    const getSessMatch = url.match(/\/api\/sdk\/sessions\/([^/?]+)$/)
    if (getSessMatch && method === 'GET') {
      return json(sessions.get(getSessMatch[1]))
    }
    const wsFilesMatch = url.match(/\/api\/sdk\/workspaces\/([^/]+)\/files/)
    if (wsFilesMatch && method === 'GET') {
      const ws = workspaceFiles.get(wsFilesMatch[1])
      if (!ws) return json({ code: 'WORKSPACE_NOT_FOUND' }, 404)
      return json({
        workspace: { id: wsFilesMatch[1], mode: ws.mode, workdir: ws.workdir, ephemeral: ws.mode === 'upload', readOnly: false, folders: [], createdAt: '', totalBytes: 0 },
        files: ws.files,
      })
    }
    return json({})
  })

  const client = new RoamiClient({
    serverUrl: 'https://roami-remote.example.com:13579',
    fetch: mockFetch as typeof globalThis.fetch,
  })
  const wrapper = ({ children }: { children: ReactNode }) => (
    <RoamiProvider client={client} locale="zh-CN">
      {children}
    </RoamiProvider>
  )
  return { wrapper, createBodies, switchBodies }
}

describe('useAgentSession workspace & workdir preservation', () => {
  it('preserves workspaceId, workdir, and files across clean and handoff switchAgent and subsequent newSession', async () => {
    const { wrapper, createBodies, switchBodies } = createWorkspaceLifecycleHarness()
    const { result } = renderHook(
      () =>
        useAgentSession({
          defaultAgent: 'claude',
          scopeKey: 'plan:a',
          workspace: { mode: 'path', path: '/srv/workspaces/project-a' },
        }),
      { wrapper },
    )

    await waitFor(() => {
      expect(result.current.session?.sessionId).toBe('sess_a')
      expect(result.current.files.map((f) => f.path)).toEqual(['README.md'])
    })

    await act(async () => {
      await result.current.switchAgent('codex', 'clean')
    })
    expect(result.current.agent).toBe('codex')
    expect(result.current.session?.workspaceId).toBe('ws_a')
    expect(result.current.workdir).toBe('/srv/workspaces/project-a')
    expect(result.current.workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-a' })
    expect(result.current.files.map((f) => f.path)).toEqual(['README.md'])

    await act(async () => {
      await result.current.switchAgent('claude', 'handoff', 'Continue task')
    })
    expect(switchBodies).toHaveLength(2)
    expect(switchBodies[1].body).toMatchObject({ agent: 'claude', strategy: 'handoff', handoffBrief: 'Continue task' })
    expect(result.current.session?.workspaceId).toBe('ws_a')
    expect(result.current.workdir).toBe('/srv/workspaces/project-a')

    // Subsequent newSession reuses the active workspaceId instead of drifting or creating an empty workspace.
    await act(async () => {
      await result.current.newSession()
    })
    expect(createBodies).toHaveLength(1)
    expect(createBodies[0].workspaceId).toBe('ws_a')
    expect(createBodies[0].workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-a' })
    expect(result.current.session?.workspaceId).toBe('ws_a')
    expect(result.current.workdir).toBe('/srv/workspaces/project-a')
  })

  it('syncs workspace and workdir on selectSession so subsequent newSession does not drift back', async () => {
    const { wrapper, createBodies } = createWorkspaceLifecycleHarness()
    const { result } = renderHook(
      () =>
        useAgentSession({
          defaultAgent: 'claude',
          scopeKey: 'plan:a',
          workspace: { mode: 'path', path: '/srv/workspaces/project-a' },
        }),
      { wrapper },
    )

    await waitFor(() => {
      expect(result.current.session?.sessionId).toBe('sess_a')
    })

    await act(async () => {
      await result.current.selectSession('sess_b')
    })
    expect(result.current.session?.sessionId).toBe('sess_b')
    expect(result.current.session?.workspaceId).toBe('ws_b')
    expect(result.current.workdir).toBe('/srv/workspaces/project-b')
    expect(result.current.workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-b' })
    expect(result.current.files.map((f) => f.path)).toEqual(['plan-b.md'])

    await act(async () => {
      await result.current.newSession()
    })
    expect(createBodies).toHaveLength(1)
    expect(createBodies[0].workspaceId).toBe('ws_b')
    expect(createBodies[0].workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-b' })
    expect(result.current.workdir).toBe('/srv/workspaces/project-b')
  })

  it('keeps prior workspace/workdir when setWorkdir fails and omits stale workspaceId when setWorkdir succeeds', async () => {
    const { wrapper, createBodies } = createWorkspaceLifecycleHarness()
    const { result } = renderHook(
      () =>
        useAgentSession({
          defaultAgent: 'claude',
          scopeKey: 'plan:a',
          workspace: { mode: 'path', path: '/srv/workspaces/project-a' },
        }),
      { wrapper },
    )

    await waitFor(() => {
      expect(result.current.session?.sessionId).toBe('sess_a')
    })

    // Rejected path must NOT corrupt local workspace/workdir state.
    await act(async () => {
      await expect(result.current.setWorkdir({ mode: 'path', path: '/etc/forbidden' })).rejects.toThrow()
    })
    expect(result.current.session?.workspaceId).toBe('ws_a')
    expect(result.current.workdir).toBe('/srv/workspaces/project-a')
    expect(result.current.workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-a' })

    // Valid setWorkdir omits stale workspaceId and updates active workspace/workdir.
    await act(async () => {
      await result.current.setWorkdir({ mode: 'path', path: '/srv/workspaces/project-c' })
    })
    expect(createBodies[1].workspaceId).toBeUndefined()
    expect(createBodies[1].workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-c' })
    expect(result.current.workdir).toBe('/srv/workspaces/project-c')
    expect(result.current.workspace).toEqual({ mode: 'path', path: '/srv/workspaces/project-c' })
    const newWsId = result.current.session?.workspaceId

    // Switching agent after setWorkdir stays in /srv/workspaces/project-c.
    await act(async () => {
      await result.current.switchAgent('codex', 'clean')
    })
    expect(result.current.session?.workspaceId).toBe(newWsId)
    expect(result.current.workdir).toBe('/srv/workspaces/project-c')
  })

  it('updates repeated streaming transcript message IDs in-place and respects pending state', async () => {
    let pollStep = 0
    const streamingFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method || 'GET'
      const json = (data: unknown) =>
        new Response(JSON.stringify({ data }), { status: 200, headers: { 'content-type': 'application/json' } })

      if (url.includes('/api/sdk/agents')) {
        return json({
          agents: [{ kind: 'mcode', displayName: 'MiniMax Code', interactive: true, models: true, modelSwitchMode: 'restart', renderedChat: true, hotReloadable: false }],
        })
      }
      if (url.includes('/api/sdk/skills') || url.includes('/api/sdk/mcps')) {
        return json({ skills: [], mcps: [] })
      }
      if (url.includes('/api/sdk/sessions/ensure') && method === 'POST') {
        return json({
          resumed: true,
          session: {
            sessionId: 'sess_mc',
            workspaceId: 'ws_mc',
            agent: 'mcode',
            workdir: '/srv/workspaces/project-a',
            folders: [],
            skills: [],
            mcps: [],
            nativeSession: true,
            createdAt: '2026-12-17T00:00:00Z',
          },
        })
      }
      if (url.includes('/api/sdk/sessions/sess_mc/transcript')) {
        pollStep++
        if (pollStep === 1) {
          return json({
            file: 'mvs_1',
            nextOffset: 2,
            pending: true,
            messages: [
              { id: 'u1', role: 'user', blocks: [{ kind: 'text', text: 'Run analysis' }], ts: '2026-12-17T00:00:01Z' },
              { id: 'a1', role: 'assistant', blocks: [{ kind: 'text', text: 'Step 1/7 running...' }], ts: '2026-12-17T00:00:02Z', final: false },
            ],
          })
        }
        return json({
          file: 'mvs_1',
          nextOffset: 3,
          pending: false,
          messages: [
            // Same id "a1" updated in-place + new final assistant message "a2".
            { id: 'a1', role: 'assistant', blocks: [{ kind: 'text', text: 'Step 1/7 complete' }], ts: '2026-12-17T00:00:02Z', final: false },
            { id: 'a2', role: 'assistant', blocks: [{ kind: 'text', text: 'All 7/7 tasks finished' }], ts: '2026-12-17T00:05:00Z', final: true },
          ],
        })
      }
      if (url.includes('/files')) {
        return json({ workspace: { id: 'ws_mc', mode: 'path', workdir: '/srv/workspaces/project-a', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 }, files: [] })
      }
      return json({ sessions: [] })
    })

    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      fetch: streamingFetch as typeof globalThis.fetch,
    })
    const wrapper = ({ children }: { children: ReactNode }) => (
      <RoamiProvider client={client} locale="zh-CN">
        {children}
      </RoamiProvider>
    )

    const { result } = renderHook(
      () =>
        useAgentSession({
          defaultAgent: 'mcode',
          pollTranscript: true,
          workspace: { mode: 'path', path: '/srv/workspaces/project-a' },
        }),
      { wrapper },
    )

    // Poll 1: pending=true keeps awaitingReply=true even though assistant text arrived.
    await waitFor(() => {
      expect(result.current.messages.some((m) => m.text === 'Step 1/7 running...')).toBe(true)
    })
    expect(result.current.awaitingReply).toBe(true)

    // Poll 2 (1.5s interval): repeated id "a1" updates in-place and final "a2" clears awaitingReply.
    await waitFor(
      () => {
        expect(result.current.messages.some((m) => m.text === 'Step 1/7 complete')).toBe(true)
        expect(result.current.messages.some((m) => m.text === 'All 7/7 tasks finished')).toBe(true)
        expect(result.current.awaitingReply).toBe(false)
      },
      { timeout: 4000 },
    )
    // Ensure a1 was updated in-place rather than duplicated.
    expect(result.current.messages.filter((m) => m.id === 'tr_a1')).toHaveLength(1)
  })
})
