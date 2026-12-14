import type {
  AgentDescriptor,
  FolderMount,
  MaterializedOverlay,
  McpServerInput,
  SessionRecord,
  SkillInput,
  WorkspaceFileInfo,
} from '@roami/agent-sdk/client'

const DEMO_AGENTS: AgentDescriptor[] = [
  { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CLAUDE_CONFIG_DIR + --mcp-config + --add-dir' },
  { kind: 'codex', displayName: 'Codex', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CODEX_HOME + config.toml + --add-dir' },
  { kind: 'opencode', displayName: 'OpenCode', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'XDG_CONFIG_HOME + OPENCODE_CONFIG' },
  { kind: 'pi', displayName: 'Pi', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'PI_CODING_AGENT_DIR + skills/' },
  { kind: 'antigravity', displayName: 'Antigravity', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'ANTIGRAVITY_SKILLS_DIR + MCP Profile' },
  { kind: 'mcode', displayName: 'MiniMax Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, requiresScopedLaunch: true, overlayMode: 'MINIMAX_DATA_DIR (scoped) + skills/ + mcp.json' },
  { kind: 'roami', displayName: 'Roami 助手', interactive: true, models: true, renderedChat: true, hotReloadable: true, overlayMode: 'agent-runtime per-session 热重载' },
]

function buildPreview(agent: string, sessionId: string, workdir: string, skills: SkillInput[], mcps: McpServerInput[], folders: FolderMount[]): MaterializedOverlay {
  const activeSkills = skills.filter((s) => s.enabled !== false)
  const activeMcps = mcps.filter((m) => m.enabled !== false)
  const root = `~/.roami/sdk-overlays/${sessionId}`
  let launchPreview = ''

  if (agent === 'claude') {
    launchPreview = [
      `CLAUDE_CONFIG_DIR=${root}/claude-config`,
      `claude --mcp-config ${root}/mcp.json --strict-mcp-config ${folders.map((f) => `--add-dir ${f.path || root + '/mounts/' + f.alias}`).join(' ')}`.trim(),
      '',
      `# Skills (${activeSkills.length}): ${activeSkills.map((s) => s.name).join(', ') || 'none'}`,
      `# MCPs (${activeMcps.length}): ${activeMcps.map((m) => `${m.name}(${m.transport})`).join(', ') || 'none'}`,
    ].join('\n')
  } else if (agent === 'codex') {
    launchPreview = [
      `CODEX_HOME=${root}/codex-home`,
      `codex --model gpt-5.3-codex`,
      '',
      ...activeMcps.map((m) => `[mcp_servers.${m.name}]\nurl = "${m.url || 'registry://' + m.refName}"`),
      '',
      `# Skills (${activeSkills.length}): ${activeSkills.map((s) => s.name).join(', ') || 'none'}`,
    ].join('\n')
  } else if (agent === 'roami') {
    launchPreview = JSON.stringify(
      {
        hotReload: true,
        workdir,
        skills: activeSkills.map((s) => s.name),
        mcps: activeMcps.map((m) => m.name),
        folders: folders.map((f) => ({ alias: f.alias, access: f.access || 'ro' })),
      },
      null,
      2,
    )
  } else {
    launchPreview = `ROAMI_SDK_OVERLAY_DIR=${root}\nagent=${agent}\nworkdir=${workdir}\nskills=${activeSkills.map((s) => s.name).join(',')}\nmcps=${activeMcps.map((m) => m.name).join(',')}`
  }

  return {
    sessionId,
    agent,
    overlayDir: root,
    envPreview: { ROAMI_SDK_OVERLAY_DIR: root },
    launchArgs: [],
    launchPreview,
    hotReloadable: agent === 'roami',
    skillNames: activeSkills.map((s) => s.name),
    mcpNames: activeMcps.map((m) => m.name),
  }
}

/**
 * In-memory mock implementation of the remote Roami /api/sdk/* HTTP contract.
 * Lets developers run and interact with the Demo immediately without starting a remote Roami server.
 */
export function createMockRemoteFetch(): typeof globalThis.fetch {
  const allowedPrefix = '/srv/workspaces'
  const sessions = new Map<string, SessionRecord>()
  const workspaceFiles = new Map<string, WorkspaceFileInfo[]>()
  const userSkills: Array<{ id: string; name: string; description?: string; source: string; fileCount: number; totalBytes: number; enabledDefault: boolean; createdAt: string; updatedAt: string }> = [
    { id: 'usk_demo_1', name: 'go-perf-checklist', description: 'Go 并发性能与 pprof 排查清单（用户上传）', source: 'upload_archive', fileCount: 3, totalBytes: 4820, enabledDefault: true, createdAt: new Date().toISOString(), updatedAt: new Date().toISOString() },
  ]
  const userMcps: Array<{ id: string; name: string; transport: string; url?: string; enabledDefault: boolean; createdAt: string; updatedAt: string }> = [
    { id: 'umcp_demo_1', name: 'billing-staging-mcp', transport: 'streamable_http', url: 'https://mcp.corp.internal/billing', enabledDefault: true, createdAt: new Date().toISOString(), updatedAt: new Date().toISOString() },
  ]
  const sampleFileContents: Record<string, string> = {
    'src/billing/aggregator.go': `package billing\n\nimport (\n\t"context"\n\t"time"\n)\n\n// AggregateInvoices merges downstream billing batches with bounded retry.\nfunc AggregateInvoices(ctx context.Context, tenantID string) error {\n\t// TODO(TICKET-408): apply jittered exponential backoff on timeout\n\t_ = time.Second\n\treturn nil\n}\n`,
    'src/billing/retry_policy.go': `package billing\n\nimport "time"\n\ntype RetryPolicy struct {\n\tMaxAttempts int\n\tBaseDelay   time.Duration\n}\n`,
    'src/billing/aggregator_test.go': `package billing\n\nimport "testing"\n\nfunc TestAggregateInvoices(t *testing.T) {}\n`,
    'go.mod': `module corp.internal/billing-api\n\ngo 1.24\n`,
  }
  const transcriptMessages: Array<Record<string, unknown>> = [
    {
      id: 'm_u1',
      role: 'user',
      ts: new Date(Date.now() - 45_000).toISOString(),
      blocks: [{ kind: 'text', text: '请先阅读 TICKET-408 和 src/billing/aggregator.go，定位账单聚合超时原因并给出修复方案。' }],
    },
    {
      id: 'm_a1',
      role: 'assistant',
      ts: new Date(Date.now() - 38_000).toISOString(),
      blocks: [
        { kind: 'thinking', text: '先检查工作区挂载的 ticket-context 与 aggregator.go，确认重试退避和 context 超时配置。' },
        { kind: 'tool_use', id: 'tu_1', name: 'Read', input: JSON.stringify({ file_path: 'src/billing/aggregator.go' }) },
        { kind: 'tool_result', toolUseId: 'tu_1', text: sampleFileContents['src/billing/aggregator.go'], isError: false },
        { kind: 'tool_use', id: 'tu_2', name: 'Bash', input: JSON.stringify({ command: 'go test ./src/billing/...' }) },
        { kind: 'tool_result', toolUseId: 'tu_2', text: 'PASS\nok  \tcorp.internal/billing-api/src/billing\t0.142s', isError: false },
        {
          kind: 'text',
          text: '已定位到 **TICKET-408** 的根因：`AggregateInvoices` 目前未对下游查询超时做带抖动的指数退避（见 `billing-domain` Skill 约束）。\n\n建议修复步骤：\n1. 在 `src/billing/retry_policy.go` 增加 `JitterRatio` 字段与计算方法；\n2. 在 `AggregateInvoices` 中复用 `RetryPolicy` 并正确传递 `ctx`；\n3. 运行 `go test ./src/billing/...` 验证并发超时回归用例。',
        },
      ],
    },
  ]
  let seq = 1

  const createDemoSession = (body: Record<string, any>) => {
    const wsInput = body.workspace || { mode: 'path', path: '/srv/workspaces/billing-api' }
    const workdir = wsInput.mode === 'path' ? wsInput.path : wsInput.mode === 'worktree' ? wsInput.repoPath : '~/.roami/sdk-workspaces/ws_upload'
    if (wsInput.mode === 'path' && !String(workdir).startsWith(allowedPrefix)) {
      return { error: { code: 'FORBIDDEN_BY_POLICY', message: `FORBIDDEN_BY_POLICY: "${workdir}" 不在服务端 allowedRoots (${allowedPrefix}) 白名单内` }, status: 403 }
    }
    const mcps: McpServerInput[] = body.mcps || []
    for (const m of mcps) {
      if (m.transport === 'stdio') {
        return { error: { code: 'MCP_STDIO_FORBIDDEN', message: 'MCP_STDIO_FORBIDDEN: 禁止浏览器端直传任意 stdio MCP 命令' }, status: 403 }
      }
    }
    const id = `sdk_demo_${seq++}`
    const wsId = `ws_demo_${seq}`
    const folders: FolderMount[] = body.folders || []
    const skills: SkillInput[] = body.skills || []
    const agent = body.agent || 'claude'
    const now = new Date().toISOString()
    const rec: SessionRecord = {
      sessionId: id,
      workspaceId: wsId,
      agent,
      model: body.model,
      workdir,
      title: 'TICKET-408 账单聚合并发超时排查',
      status: 'running',
      scopeKey: body.scopeKey || 'default',
      folders,
      skills,
      mcps,
      overlay: buildPreview(agent, id, workdir, skills, mcps, folders),
      nativeSession: false,
      createdAt: now,
      updatedAt: now,
      lastActiveAt: now,
    }
    sessions.set(id, rec)
    workspaceFiles.set(wsId, [
      { path: 'src/billing/aggregator.go', isDir: false, size: 4210 },
      { path: 'src/billing/retry_policy.go', isDir: false, size: 1980 },
      { path: 'src/billing/aggregator_test.go', isDir: false, size: 3120 },
      { path: 'go.mod', isDir: false, size: 480 },
    ])
    return { rec }
  }

  const jsonResp = (data: unknown, status = 200) =>
    new Response(JSON.stringify(status >= 400 ? { error: data } : { data }), {
      status,
      headers: { 'content-type': 'application/json' },
    })

  return (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input))
    const path = url.pathname.replace(/^\/n\/[^/]+/, '')
    const method = (init?.method || 'GET').toUpperCase()
    const body = init?.body ? JSON.parse(String(init.body)) : {}

    if (path === '/api/sdk/health') {
      return jsonResp({ ok: true, sdkVersion: '1.0.0', roamiVersion: 'demo-sandbox', nativeTerminal: false, agents: DEMO_AGENTS.length })
    }

    if (path === '/api/sdk/agents') {
      return jsonResp({ agents: DEMO_AGENTS })
    }

    if (path === '/api/sdk/ws-ticket') {
      return jsonResp({ ticket: `demo_tk_${Date.now()}`, expiresIn: 30 })
    }

    if (path === '/api/sdk/sessions' && method === 'GET') {
      return jsonResp({ sessions: Array.from(sessions.values()) })
    }

    if (path === '/api/sdk/sessions/ensure' && method === 'POST') {
      const existing = Array.from(sessions.values())[0]
      if (existing) return jsonResp({ session: existing, created: false, resumed: true })
      const created = createDemoSession(body)
      if ('error' in created) return jsonResp(created.error, created.status)
      return jsonResp({ session: created.rec, created: true, resumed: false })
    }

    if (path === '/api/sdk/sessions' && method === 'POST') {
      const created = createDemoSession(body)
      if ('error' in created) return jsonResp(created.error, created.status)
      return jsonResp(created.rec)
    }

    if (path === '/api/sdk/skills' && method === 'GET') {
      return jsonResp({ skills: userSkills })
    }

    if (path === '/api/sdk/mcps' && method === 'GET') {
      return jsonResp({ mcps: userMcps })
    }

    const fileReadMatch = path.match(/^\/api\/sdk\/workspaces\/([^/]+)\/file$/)
    if (fileReadMatch && method === 'GET') {
      const rel = url.searchParams.get('path') || ''
      const content = sampleFileContents[rel] ?? `// ${rel}\n// Demo preview content\n`
      return jsonResp({ path: rel, size: content.length, content, truncated: false, isBinary: false })
    }

    const transcriptMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/transcript$/)
    if (transcriptMatch && method === 'GET') {
      return jsonResp({ messages: transcriptMessages, nextOffset: transcriptMessages.length, file: 'demo-transcript.jsonl', more: false })
    }

    const tailMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/tail$/)
    if (tailMatch && method === 'GET') {
      return jsonResp({
        lines: [
          '$ go test ./src/billing/...',
          'PASS',
          'ok  \tcorp.internal/billing-api/src/billing\t0.142s',
        ],
        running: true,
      })
    }

    const resetMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/reset$/)
    if (resetMatch && method === 'POST') {
      const prev = sessions.get(decodeURIComponent(resetMatch[1]))
      if (!prev) return jsonResp({ code: 'SESSION_NOT_FOUND', message: 'session not found' }, 404)
      transcriptMessages.length = 0
      const updated = { ...prev, title: '新会话', updatedAt: new Date().toISOString() }
      sessions.set(prev.sessionId, updated)
      return jsonResp({ session: updated })
    }

    const filesMatch = path.match(/^\/api\/sdk\/workspaces\/([^/]+)\/files$/)
    if (filesMatch) {
      const wsId = decodeURIComponent(filesMatch[1])
      if (method === 'PUT') {
        const current = workspaceFiles.get(wsId) || []
        const incoming: WorkspaceFileInfo[] = (body.files || []).map((f: { path: string; content: string }) => ({
          path: f.path,
          isDir: false,
          size: f.content.length,
        }))
        const merged = [...current.filter((c) => !incoming.some((n) => n.path === c.path)), ...incoming]
        workspaceFiles.set(wsId, merged)
        return jsonResp({ writtenBytes: incoming.reduce((a, b) => a + b.size, 0), files: merged })
      }
      return jsonResp({
        workspace: { id: wsId, mode: 'path', workdir: '/srv/workspaces/billing-api', ephemeral: false, readOnly: false, folders: [], createdAt: '', totalBytes: 0 },
        files: workspaceFiles.get(wsId) || [],
      })
    }

    const switchMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/switch-agent$/)
    if (switchMatch && method === 'POST') {
      const prev = sessions.get(decodeURIComponent(switchMatch[1]))
      if (!prev) return jsonResp({ code: 'SESSION_NOT_FOUND', message: 'session not found' }, 404)
      const nextId = `sdk_demo_${seq++}`
      const next: SessionRecord = {
        ...prev,
        sessionId: nextId,
        agent: body.agent,
        overlay: buildPreview(body.agent, nextId, prev.workdir, prev.skills, prev.mcps, prev.folders),
      }
      sessions.set(nextId, next)
      return jsonResp({ session: next, previousSessionId: prev.sessionId, strategy: body.strategy || 'clean' })
    }

    const overlayMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/overlay$/)
    if (overlayMatch && method === 'PATCH') {
      const rec = sessions.get(decodeURIComponent(overlayMatch[1]))
      if (!rec) return jsonResp({ code: 'SESSION_NOT_FOUND', message: 'session not found' }, 404)
      const nextSkills: SkillInput[] = body.skills ?? rec.skills
      const nextMcps: McpServerInput[] = body.mcps ?? rec.mcps
      const overlay = buildPreview(rec.agent, rec.sessionId, rec.workdir, nextSkills, nextMcps, rec.folders)
      const updated: SessionRecord = { ...rec, skills: nextSkills, mcps: nextMcps, overlay }
      sessions.set(rec.sessionId, updated)
      return jsonResp({ applied: overlay.hotReloadable ? 'hot' : 'restart_required', overlay, session: updated })
    }

    const msgMatch = path.match(/^\/api\/sdk\/sessions\/([^/]+)\/messages$/)
    if (msgMatch && method === 'POST') {
      const rec = sessions.get(decodeURIComponent(msgMatch[1]))
      if (!rec) return jsonResp({ code: 'SESSION_NOT_FOUND', message: 'session not found' }, 404)
      return jsonResp({ sessionId: rec.sessionId, requestId: body.requestId || `req_${Date.now()}`, delivered: true, agent: rec.agent })
    }

    return jsonResp({ code: 'NOT_FOUND', message: `Unhandled mock route ${method} ${path}` }, 404)
  }) as typeof globalThis.fetch
}
