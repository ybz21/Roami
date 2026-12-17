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

  it('renders real transcript turns without fake dispatch echoes and provides file upload & voice buttons in rendered mode', async () => {
    let sentMessages: string[] = []
    const renderedFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method || 'GET'
      const json = (data: unknown) =>
        new Response(JSON.stringify({ data }), {
          status: 200,
          headers: { 'content-type': 'application/json' },
        })
      if (url.includes('/api/sdk/health')) {
        return json({ ok: true, roamiVersion: '2.6.0', agents: 2, nativeTerminal: true })
      }
      if (url.includes('/api/sdk/agents')) {
        return json({
          agents: [
            { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false },
          ],
        })
      }
      if (url.includes('/api/sdk/sessions') && method === 'POST' && !url.includes('/messages')) {
        return json({
          sessionId: 'sdk_chat_1',
          workspaceId: 'ws_chat_1',
          agent: 'claude',
          workdir: '/srv/workspaces/demo',
          folders: [],
          skills: [],
          mcps: [],
          nativeSession: true,
          createdAt: new Date().toISOString(),
        })
      }
      if (url.includes('/api/sdk/sessions/sdk_chat_1/messages') && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}'))
        sentMessages.push(body.text)
        return json({ sessionId: 'sdk_chat_1', requestId: 'req_1', delivered: true, agent: 'claude' })
      }
      if (url.includes('/api/sdk/sessions/sdk_chat_1/transcript')) {
        if (sentMessages.length === 0) {
          return json({ messages: [], nextOffset: 0, file: 'session.jsonl', more: false })
        }
        return json({
          messages: [
            { id: 'm1', role: 'user', blocks: [{ kind: 'text', text: sentMessages[0] }], ts: '2026-12-10T10:00:00Z' },
            {
              id: 'm2',
              role: 'assistant',
              blocks: [
                { kind: 'thinking', text: 'Checking directory structure' },
                { kind: 'tool_use', name: 'Read', input: '{"path":"README.md"}' },
                { kind: 'text', text: '这里是来自真实 Claude 会话的回复。' },
              ],
              ts: '2026-12-10T10:00:02Z',
              final: true,
            },
          ],
          nextOffset: 512,
          file: 'session.jsonl',
          more: false,
        })
      }
      if (url.includes('/api/sdk/workspaces/ws_chat_1/files')) {
        return json({
          workspace: { id: 'ws_chat_1', mode: 'path', workdir: '/srv/workspaces/demo', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 },
          files: [{ path: 'README.md', isDir: false, size: 42 }],
        })
      }
      return json({})
    })

    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      fetch: renderedFetch as typeof globalThis.fetch,
    })

    render(
      <RoamiProvider client={client} locale="zh-CN">
        <RoamiAgentStudio
          defaultAgent="claude"
          defaultView="chat"
          workspace={{ mode: 'path', path: '/srv/workspaces/demo' }}
        />
      </RoamiProvider>,
    )

    // Wait for initial session + file listing so composer is ready
    await waitFor(() => {
      expect(screen.getByText('README.md')).toBeTruthy()
    })

    // Verify Roami-native composer controls: "+" menu, model switcher, reasoning effort, upload file, voice input, circular send
    expect(screen.getByLabelText('更多操作')).toBeTruthy()
    expect(screen.getByLabelText('切换模型')).toBeTruthy()
    expect(screen.getByLabelText('思考强度')).toBeTruthy()
    expect(screen.getByLabelText('上传文件')).toBeTruthy()
    expect(screen.getByLabelText('语音输入')).toBeTruthy()
    expect(screen.getByLabelText('会话列表')).toBeTruthy()
    expect(screen.getByLabelText('清空当前会话')).toBeTruthy()
    expect(screen.getByLabelText('新建会话')).toBeTruthy()
    expect(screen.getByRole('button', { name: '渲染' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '原生' })).toBeTruthy()
    expect(screen.getByText('实时输出（原生）')).toBeTruthy()
    expect(screen.getByText('切到原生模式')).toBeTruthy()
    expect(screen.queryByText(/终端/)).toBeNull()

    // Test model switching from composer popover (also shows native-mode interactive picker)
    fireEvent.click(screen.getByLabelText('切换模型'))
    expect(screen.getByText('在原生模式交互选择')).toBeTruthy()
    fireEvent.click(screen.getByText('claude-opus-4-6'))
    await waitFor(() => {
      expect(sentMessages).toContain('/model claude-opus-4-6')
    })

    const textarea = screen.getByPlaceholderText(/发消息/)
    fireEvent.change(textarea, { target: { value: '帮我看一下 README' } })
    fireEvent.click(screen.getByLabelText('发送'))

    await waitFor(() => {
      expect(screen.getByText('这里是来自真实 Claude 会话的回复。')).toBeTruthy()
    })
    // Ensure zero fake dispatch echo ever appears
    expect(screen.queryByText(/Dispatched to remote Roami session/)).toBeNull()
    expect(screen.getByText('推理')).toBeTruthy()
    expect(screen.getByText('read README.md')).toBeTruthy()

    // Open capability drawer and verify Upload Skill + Upload mcp.json controls
    fireEvent.click(screen.getByLabelText('Skills 0 · MCP 0'))
    expect(screen.getByText('上传包 / SKILL.md')).toBeTruthy()
    fireEvent.click(screen.getByText('MCP'))
    expect(screen.getByText('上传 mcp.json')).toBeTruthy()
  })

  it('hides all native-view copy and interactive model picker when features.terminal is false', async () => {
    const mockFetch = createMockRemoteFetch()
    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      fetch: mockFetch as typeof globalThis.fetch,
    })

    render(
      <RoamiProvider client={client} locale="zh-CN">
        <RoamiAgentStudio
          defaultAgent="claude"
          defaultView="terminal"
          features={{ terminal: false, liveTerminalTail: false }}
          workspace={{ mode: 'path', path: '/srv/workspaces/demo' }}
        />
      </RoamiProvider>,
    )

    await waitFor(() => {
      expect(screen.getByText('src/index.ts')).toBeTruthy()
    })

    // Rendered conversation view stays active and omits all native-view/terminal UI & copy.
    expect(screen.queryByRole('group', { name: '视图模式' })).toBeNull()
    expect(screen.queryByText('实时输出（原生）')).toBeNull()
    expect(screen.queryByText(/原生实时输出/)).toBeNull()
    expect(screen.queryByText(/终端/)).toBeNull()
    expect(screen.getByText('直接输入指令、拖拽或上传文件，或使用语音输入。')).toBeTruthy()

    // Model picker keeps presets & custom input but hides the native-view-only interactive /model entry.
    fireEvent.click(screen.getByLabelText('切换模型'))
    expect(screen.getByText('claude-opus-4-6')).toBeTruthy()
    expect(screen.queryByText('在原生模式交互选择')).toBeNull()
  })

  it('displays MCode BYOK models from server and switches via PATCH without sending /model to TUI', async () => {
    const sentMessages: string[] = []
    const patchedModels: string[] = []
    const deepseekCanonical = 'custom_provider:Roami Gateway/roami.gateway/local/node1/gateway/source/guiji/deepseek-ai/DeepSeek-V4.1-Flash'
    const qwenCanonical = 'custom_provider:Roami Gateway/roami.gateway/local/node1/gateway/source/qwen-plan/qwen4-max'
    let activeModel = ''

    const mcodeFetch = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const method = init?.method || 'GET'
      const json = (data: unknown) =>
        new Response(JSON.stringify({ data }), { status: 200, headers: { 'content-type': 'application/json' } })

      if (url.includes('/api/sdk/health')) {
        return json({ ok: true, roamiVersion: '2.6.0', agents: 1, nativeTerminal: true })
      }
      if (url.includes('/api/sdk/agents')) {
        return json({
          agents: [
            {
              kind: 'mcode',
              displayName: 'MiniMax Code',
              interactive: true,
              models: true,
              defaultModel: deepseekCanonical,
              modelSwitchMode: 'restart',
              availableModels: [
                { id: deepseekCanonical, label: 'DeepSeek-V4.1-Flash', provider: 'Roami Gateway' },
                { id: qwenCanonical, label: 'qwen4-max', provider: 'Roami Gateway' },
                { id: 'MiniMax-M4', label: 'M4', provider: 'MiniMax' },
              ],
              renderedChat: true,
              hotReloadable: false,
            },
          ],
        })
      }
      if (url.includes('/api/sdk/sessions') && method === 'POST' && !url.includes('/messages')) {
        return json({
          sessionId: 'sdk_mcode_1',
          workspaceId: 'ws_mcode_1',
          agent: 'mcode',
          model: activeModel,
          workdir: '/srv/workspaces/demo',
          folders: [],
          skills: [],
          mcps: [],
          nativeSession: true,
          createdAt: new Date().toISOString(),
        })
      }
      if (url.includes('/api/sdk/sessions/sdk_mcode_1') && method === 'PATCH') {
        const body = JSON.parse(String(init?.body || '{}'))
        if (body.model) {
          activeModel = body.model
          patchedModels.push(body.model)
        }
        return json({
          sessionId: 'sdk_mcode_1',
          workspaceId: 'ws_mcode_1',
          agent: 'mcode',
          model: activeModel,
          workdir: '/srv/workspaces/demo',
          folders: [],
          skills: [],
          mcps: [],
          nativeSession: true,
          createdAt: new Date().toISOString(),
        })
      }
      if (url.includes('/messages') && method === 'POST') {
        const body = JSON.parse(String(init?.body || '{}'))
        sentMessages.push(String(body.text || ''))
        return json({ sessionId: 'sdk_mcode_1', requestId: 'r1', delivered: true, agent: 'mcode' })
      }
      if (url.includes('/files')) {
        return json({ workspace: { id: 'ws_mcode_1', mode: 'path', workdir: '/srv/workspaces/demo', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 }, files: [] })
      }
      return json({})
    })

    const client = new RoamiClient({
      serverUrl: 'https://roami-remote.example.com:13579',
      fetch: mcodeFetch as typeof globalThis.fetch,
    })

    render(
      <RoamiProvider client={client} locale="zh-CN">
        <RoamiAgentStudio defaultAgent="mcode" workspace={{ mode: 'path', path: '/srv/workspaces/demo' }} />
      </RoamiProvider>,
    )

    // Friendly BYOK default model label renders in the model button instead of hardcoded MiniMax-M2.5.
    await waitFor(() => {
      expect(screen.getByLabelText('切换模型').textContent).toContain('DeepSeek-V4.1-Flash')
    })

    // Model menu lists configured BYOK models and hides freeform custom input + /model TUI entry.
    fireEvent.click(screen.getByLabelText('切换模型'))
    expect(screen.getByText('qwen4-max')).toBeTruthy()
    expect(screen.queryByPlaceholderText(/自定义模型/)).toBeNull()
    expect(screen.queryByText('在原生模式交互选择')).toBeNull()

    // Selecting a BYOK model updates via PATCH and NEVER dispatches "/model ..." into MCode TUI.
    fireEvent.click(screen.getByText('qwen4-max'))
    await waitFor(() => {
      expect(patchedModels).toEqual([qwenCanonical])
    })
    expect(sentMessages).toEqual([])
  })
})
