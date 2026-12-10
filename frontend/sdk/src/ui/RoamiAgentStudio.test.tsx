import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { RoamiClient } from '../client'
import { RoamiProvider } from '../react'
import { RoamiAgentStudio } from './RoamiAgentStudio'

function createMockRemoteFetch() {
  let currentAgent = 'claude'
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method || 'GET'
    const json = (data: unknown) =>
      new Response(JSON.stringify({ data }), {
        status: 200,
        headers: { 'content-type': 'application/json' },
      })

    if (url.includes('/api/sdk/health')) {
      return json({ ok: true, roamiVersion: '2.5.0', agents: 6, nativeTerminal: true })
    }
    if (url.includes('/api/sdk/agents')) {
      return json({
        agents: [
          { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CLAUDE_CONFIG_DIR + --mcp-config' },
          { kind: 'codex', displayName: 'Codex', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CODEX_HOME + config.toml' },
        ],
      })
    }
    if (url.includes('/api/sdk/sessions') && method === 'POST' && !url.includes('/switch-agent') && !url.includes('/messages')) {
      const body = JSON.parse(String(init?.body || '{}'))
      currentAgent = body.agent || 'claude'
      return json({
        sessionId: 'sdk_sess_1',
        workspaceId: 'ws_1',
        agent: currentAgent,
        workdir: body.workspace?.path || '/srv/workspaces/demo',
        folders: body.folders || [],
        skills: body.skills || [],
        mcps: body.mcps || [],
        overlay: {
          sessionId: 'sdk_sess_1',
          agent: currentAgent,
          overlayDir: '/tmp/overlay/sdk_sess_1',
          envPreview: { CLAUDE_CONFIG_DIR: '/tmp/overlay/sdk_sess_1/claude-config' },
          launchArgs: ['--mcp-config', '/tmp/overlay/sdk_sess_1/mcp.json'],
          launchPreview: 'CLAUDE_CONFIG_DIR=/tmp/overlay/sdk_sess_1/claude-config',
          hotReloadable: false,
          skillNames: ['corp-review'],
          mcpNames: ['jira'],
        },
        nativeSession: false,
        createdAt: new Date().toISOString(),
      })
    }
    if (url.includes('/api/sdk/workspaces/ws_1/files')) {
      return json({
        workspace: { id: 'ws_1', mode: 'path', workdir: '/srv/workspaces/demo', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 },
        files: [{ path: 'src/index.ts', isDir: false, size: 120 }],
      })
    }
    if (url.includes('/switch-agent')) {
      const body = JSON.parse(String(init?.body || '{}'))
      currentAgent = body.agent
      return json({
        previousSessionId: 'sdk_sess_1',
        strategy: body.strategy,
        session: {
          sessionId: 'sdk_sess_2',
          workspaceId: 'ws_1',
          agent: currentAgent,
          workdir: '/srv/workspaces/demo',
          folders: [],
          skills: [],
          mcps: [],
          overlay: {
            sessionId: 'sdk_sess_2',
            agent: currentAgent,
            overlayDir: '/tmp/overlay/sdk_sess_2',
            envPreview: { CODEX_HOME: '/tmp/overlay/sdk_sess_2/codex-home' },
            launchArgs: [],
            launchPreview: 'CODEX_HOME=/tmp/overlay/sdk_sess_2/codex-home',
            hotReloadable: false,
            skillNames: ['corp-review'],
            mcpNames: ['jira'],
          },
          nativeSession: false,
          createdAt: new Date().toISOString(),
        },
      })
    }
    return json({})
  })
}

describe('<RoamiAgentStudio /> remote embedding', () => {
  it('connects to remote serverUrl, switches agents, and reconfigures remote endpoint in UI', async () => {
    const mockFetch = createMockRemoteFetch()
    const testBearer = ['sdk1', 'test', 'sig'].join('.')
    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      token: testBearer,
      fetch: mockFetch as typeof globalThis.fetch,
    })

    render(
      <RoamiProvider client={client} locale="zh-CN">
        <RoamiAgentStudio
          defaultAgent="claude"
          workspace={{ mode: 'path', path: '/srv/workspaces/demo' }}
          folders={[{ alias: 'prd', type: 'path', path: '/srv/workspaces/prd', access: 'ro' }]}
          skills={[{ source: 'inline', name: 'corp-review', skillMd: '---\nname: corp-review\n---\nCheck.' }]}
          mcps={[{ name: 'jira', transport: 'streamable_http', url: 'https://mcp.example.com/jira' }]}
        />
      </RoamiProvider>,
    )

    // Initial workspace file loaded from remote Roami
    await waitFor(() => {
      expect(screen.getByText('src/index.ts')).toBeTruthy()
    })
    expect(screen.getByText('Skills 1 · MCP 1')).toBeTruthy()

    // Switch agent from Claude Code -> Codex
    fireEvent.click(screen.getByLabelText('选择智能体'))
    fireEvent.click(screen.getByText('Codex'))
    await waitFor(() => {
      expect(screen.getByLabelText('选择智能体').textContent).toContain('Codex')
    })

    // Open remote server configuration popover and switch to another remote Roami server
    fireEvent.click(screen.getByLabelText('配置远程 Roami 地址'))
    const urlInput = screen.getByLabelText('远程 Roami 服务地址（serverUrl）') as HTMLInputElement
    expect(urlInput.value).toBe('https://roami-remote.example.com:13579')
    fireEvent.change(urlInput, { target: { value: 'https://roami-bj.example.com:13579' } })
    fireEvent.click(screen.getByText('保存并探测连接'))

    await waitFor(() => {
      expect(client.getEndpoint().serverUrl).toBe('https://roami-bj.example.com:13579')
    })
  })

  it('dynamically discovers and switches to newly registered server agents without SDK hardcoding', async () => {
    let activeAgent = 'claude'
    const dynamicFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method || 'GET'
      const json = (data: unknown) =>
        new Response(JSON.stringify({ data }), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        })
      if (url.includes('/api/sdk/health')) {
        return json({ ok: true, roamiVersion: '2.6.0', agents: 3, nativeTerminal: true })
      }
      if (url.includes('/api/sdk/agents')) {
        return json({
          agents: [
            { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CLAUDE_CONFIG_DIR + --mcp-config' },
            { kind: 'mcode', displayName: 'MiniMax Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, requiresScopedLaunch: true, overlayMode: 'MINIMAX_DATA_DIR (scoped) + skills/ + mcp.json' },
            { kind: 'future-harness', displayName: 'Future Harness', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'ROAMI_SDK_OVERLAY_DIR + skills/ + mcp.json' },
          ],
        })
      }
      if (url.includes('/api/sdk/sessions') && method === 'POST' && !url.includes('/switch-agent')) {
        const body = JSON.parse(String(init?.body || '{}'))
        activeAgent = body.agent || 'claude'
        return json({
          sessionId: 'sdk_dyn_1',
          workspaceId: 'ws_dyn_1',
          agent: activeAgent,
          workdir: '/srv/workspaces/demo',
          folders: [],
          skills: [],
          mcps: [],
          nativeSession: false,
          createdAt: new Date().toISOString(),
        })
      }
      if (url.includes('/switch-agent')) {
        const body = JSON.parse(String(init?.body || '{}'))
        activeAgent = body.agent
        return json({
          previousSessionId: 'sdk_dyn_1',
          strategy: body.strategy,
          session: {
            sessionId: 'sdk_dyn_2',
            workspaceId: 'ws_dyn_1',
            agent: activeAgent,
            workdir: '/srv/workspaces/demo',
            folders: [],
            skills: [],
            mcps: [],
            nativeSession: false,
            createdAt: new Date().toISOString(),
          },
        })
      }
      if (url.includes('/files')) {
        return json({ workspace: { id: 'ws_dyn_1', mode: 'path', workdir: '/srv/workspaces/demo', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 }, files: [] })
      }
      return json({})
    })

    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      fetch: dynamicFetch as typeof globalThis.fetch,
    })

    render(
      <RoamiProvider client={client} locale="zh-CN">
        <RoamiAgentStudio workspace={{ mode: 'path', path: '/srv/workspaces/demo' }} />
      </RoamiProvider>,
    )

    fireEvent.click(screen.getByLabelText('选择智能体'))
    await waitFor(() => {
      expect(screen.getByText('MiniMax Code')).toBeTruthy()
      expect(screen.getByText('Future Harness')).toBeTruthy()
    })

    fireEvent.click(screen.getByText('Future Harness'))
    await waitFor(() => {
      expect(screen.getByLabelText('选择智能体').textContent).toContain('Future Harness')
    })
  })
})
