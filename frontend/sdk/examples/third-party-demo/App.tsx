import { useEffect, useMemo, useRef, useState } from 'react'
import { RoamiClient, type FolderMount, type McpServerInput, type SkillInput } from '@roami/agent-sdk/client'
import { RoamiProvider, type SdkTheme } from '@roami/agent-sdk/react'
import { RoamiAgentChat, RoamiAgentStudio } from '@roami/agent-sdk/ui'
import { registerRoamiElements, type RoamiAgentStudioElement } from '@roami/agent-sdk/element'
import '@roami/agent-sdk/style.css'
import { createMockRemoteFetch } from './mock-remote-fetch'
import './demo.css'

registerRoamiElements()

type EmbedVariant = 'studio' | 'chat' | 'element'
type ConnectionMode = 'mock' | 'remote'

interface EventEntry {
  id: number
  time: string
  name: string
  detail: string
}

const INITIAL_FOLDERS: FolderMount[] = [
  { id: 'prd', alias: 'prd-docs', type: 'path', path: '/srv/workspaces/prd/billing', access: 'ro', locked: true },
  {
    id: 'ticket',
    alias: 'ticket-context',
    type: 'virtual',
    access: 'ro',
    files: [{ path: 'TICKET-408.md', content: '# TICKET-408\n修复账单聚合并发超时问题。' }],
  },
]

const INITIAL_SKILLS: SkillInput[] = [
  {
    id: 'corp-review',
    source: 'inline',
    name: 'corp-code-review',
    description: '企业 Go 服务编码规范与单测门禁（宿主锁定）',
    skillMd: '---\nname: corp-code-review\n---\n改动代码后必须运行对应包的 go test。',
    locked: true,
    enabled: true,
  },
  {
    id: 'billing-rules',
    source: 'inline',
    name: 'billing-domain',
    description: '账单幂等键规则与重试退避约束',
    skillMd: '---\nname: billing-domain\n---\n查询下游超时须使用带抖动的指数退避。',
    enabled: true,
  },
]

const INITIAL_MCPS: McpServerInput[] = [
  {
    id: 'jira',
    name: 'jira',
    transport: 'streamable_http',
    url: 'https://mcp.corp.internal/jira',
    headerSecretRefs: { Authorization: 'jira_bot_token' },
    locked: true,
    enabled: true,
  },
  {
    id: 'metrics',
    name: 'corp-metrics-ro',
    transport: 'ref',
    refName: 'corp-metrics-ro',
    enabled: true,
  },
]

export function App() {
  const [connMode, setConnMode] = useState<ConnectionMode>('mock')
  const [serverUrl, setServerUrl] = useState('https://roami-remote.example.com:13579')
  const [nodeId, setNodeId] = useState('devbox-sh-01')
  const [embedToken, setEmbedToken] = useState('')
  const [variant, setVariant] = useState<EmbedVariant>('studio')
  const [drawerMode, setDrawerMode] = useState(false)
  const [theme, setTheme] = useState<SdkTheme>('dark')
  const [events, setEvents] = useState<EventEntry[]>([])
  const eventSeq = useRef(1)
  const wcRef = useRef<RoamiAgentStudioElement | null>(null)

  const pushEvent = (name: string, payload: unknown) => {
    const time = new Date().toTimeString().slice(0, 8)
    setEvents((prev) => [{ id: eventSeq.current++, time, name, detail: JSON.stringify(payload) }, ...prev].slice(0, 20))
  }

  useEffect(() => {
    document.documentElement.setAttribute('data-demo-theme', theme === 'light' ? 'light' : 'dark')
  }, [theme])

  const client = useMemo(() => {
    const fetchImpl = connMode === 'mock' ? createMockRemoteFetch() : undefined
    return new RoamiClient({
      serverUrl,
      nodeId: nodeId.trim() || undefined,
      token: embedToken.trim() || undefined,
      fetch: fetchImpl,
    })
  }, [connMode]) // eslint-disable-line react-hooks/exhaustive-deps

  const applyConnection = () => {
    try {
      const ep = client.setEndpoint({
        serverUrl,
        nodeId: nodeId.trim() || undefined,
        token: embedToken.trim() || undefined,
      })
      pushEvent('host.setEndpoint', { mode: connMode, serverUrl: ep.serverUrl, nodeId: ep.nodeId })
    } catch (err) {
      pushEvent('host.error', { message: err instanceof Error ? err.message : String(err) })
    }
  }

  // Bind JS config onto the Shadow DOM Web Component when element mode is selected
  useEffect(() => {
    if (variant !== 'element' || !wcRef.current) return
    const el = wcRef.current
    el.config = {
      serverUrl,
      nodeId: nodeId.trim() || undefined,
      token: embedToken.trim() || undefined,
      defaultAgent: 'codex',
      allowedAgents: ['claude', 'codex', 'opencode', 'pi', 'antigravity', 'roami'],
      workspace: { mode: 'path', path: '/srv/workspaces/billing-api' },
      folders: INITIAL_FOLDERS,
      skills: INITIAL_SKILLS,
      mcps: INITIAL_MCPS,
      theme,
      locale: 'zh-CN',
      autoConnect: connMode === 'remote',
    }
    const onAgent = (e: Event) => pushEvent('wc:roami:agent-change', (e as CustomEvent).detail)
    const onWs = (e: Event) => pushEvent('wc:roami:workspace-change', (e as CustomEvent).detail)
    el.addEventListener('roami:agent-change', onAgent)
    el.addEventListener('roami:workspace-change', onWs)
    return () => {
      el.removeEventListener('roami:agent-change', onAgent)
      el.removeEventListener('roami:workspace-change', onWs)
    }
  }, [variant, serverUrl, nodeId, embedToken, theme, connMode])

  return (
    <div className="demo-shell">
      <header className="demo-header">
        <div className="demo-brand">
          <span>第三方研发平台 Demo</span>
          <span className="demo-tag ok">@roami/agent-sdk 实机嵌入</span>
        </div>

        <div className="demo-bar-controls">
          <div className="demo-seg" role="group" aria-label="连接后端模式">
            <button type="button" className={connMode === 'mock' ? 'active' : ''} onClick={() => setConnMode('mock')}>
              内置模拟远端
            </button>
            <button type="button" className={connMode === 'remote' ? 'active' : ''} onClick={() => setConnMode('remote')}>
              直连真实 Roami
            </button>
          </div>

          <div className="demo-seg" role="group" aria-label="嵌入形态">
            <button type="button" className={variant === 'studio' ? 'active' : ''} onClick={() => setVariant('studio')}>
              React Studio
            </button>
            <button type="button" className={variant === 'chat' ? 'active' : ''} onClick={() => setVariant('chat')}>
              React Chat
            </button>
            <button type="button" className={variant === 'element' ? 'active' : ''} onClick={() => setVariant('element')}>
              Web Component
            </button>
          </div>

          <div className="demo-seg" role="group" aria-label="布局模式">
            <button type="button" className={!drawerMode ? 'active' : ''} onClick={() => setDrawerMode(false)}>
              全宽工作台
            </button>
            <button type="button" className={drawerMode ? 'active' : ''} onClick={() => setDrawerMode(true)}>
              右侧抽屉
            </button>
          </div>

          <button type="button" className="demo-btn" onClick={() => setTheme((t) => (t === 'dark' ? 'light' : 'dark'))}>
            {theme === 'dark' ? '切换亮色' : '切换暗色'}
          </button>
        </div>
      </header>

      <div className="demo-connect-bar">
        <span style={{ color: 'var(--demo-dim)' }}>远端 Roami 地址:</span>
        <input
          className="demo-input"
          style={{ width: 260 }}
          value={serverUrl}
          onChange={(e) => setServerUrl(e.target.value)}
          placeholder="https://roami.example.com:13579"
          aria-label="远端 Roami 地址"
        />
        <span style={{ color: 'var(--demo-dim)' }}>Hub Node ID:</span>
        <input
          className="demo-input"
          style={{ width: 130 }}
          value={nodeId}
          onChange={(e) => setNodeId(e.target.value)}
          placeholder="可选，如 devbox-01"
          aria-label="Hub 节点 ID"
        />
        <span style={{ color: 'var(--demo-dim)' }}>EmbedToken:</span>
        <input
          className="demo-input"
          type="password"
          style={{ width: 170 }}
          value={embedToken}
          onChange={(e) => setEmbedToken(e.target.value)}
          placeholder="BFF 签发的 Bearer Token"
          aria-label="EmbedToken"
        />
        <button type="button" className="demo-btn-primary" onClick={applyConnection}>
          应用远程配置
        </button>
      </div>

      <div className="demo-main">
        {drawerMode && (
          <section className="demo-host-page" aria-label="宿主业务页面">
            <div className="demo-host-card">
              <h2>宿主工单 #TICKET-408 · 账单聚合接口超时修复</h2>
              <p>
                当前页面模拟第三方研发平台（如内部工单系统 / IDE / SaaS），右侧以 460px 抽屉形式嵌入
                <code>@roami/agent-sdk</code>。组件自动基于容器宽度切换为紧凑自适应模式，不污染宿主样式。
              </p>
              <p>
                你也可以切换到「直连真实 Roami」，填入远端 Roami 服务的 <code>serverUrl</code> 与 BFF 签发的
                <code>EmbedToken</code> 立即联调。
              </p>
            </div>

            <div className="demo-host-card">
              <h2>宿主事件监听日志（onAgentChange / onWorkspaceChange）</h2>
              <div className="demo-events">
                {events.length === 0 ? (
                  <div className="demo-event-row" style={{ color: 'var(--demo-dim)' }}>
                    在右侧 SDK 切换智能体、改工作目录或发消息，这里会实时收到回调事件...
                  </div>
                ) : (
                  events.map((ev) => (
                    <div key={ev.id} className="demo-event-row">
                      <span style={{ color: 'var(--demo-dim)', marginRight: 6 }}>{ev.time}</span>
                      <strong style={{ color: 'var(--demo-accent)', marginRight: 6 }}>{ev.name}</strong>
                      <span>{ev.detail}</span>
                    </div>
                  ))
                )}
              </div>
            </div>
          </section>
        )}

        <div className={`demo-sdk-slot ${drawerMode ? 'drawer' : ''}`}>
          {variant === 'element' ? (
            <roami-agent-studio
              ref={wcRef}
              server-url={serverUrl}
              node-id={nodeId}
              theme={theme}
              locale="zh-CN"
              style={{ display: 'block', height: '100%' }}
            />
          ) : (
            <RoamiProvider client={client} theme={theme} locale="zh-CN">
              {variant === 'studio' ? (
                <RoamiAgentStudio
                  defaultAgent="claude"
                  allowedAgents={['claude', 'codex', 'opencode', 'pi', 'antigravity', 'roami']}
                  workspace={{ mode: 'path', path: '/srv/workspaces/billing-api' }}
                  folders={INITIAL_FOLDERS}
                  skills={INITIAL_SKILLS}
                  mcps={INITIAL_MCPS}
                  onAgentChange={(e) => pushEvent('onAgentChange', e)}
                  onWorkspaceChange={(workdir, workspaceId) => pushEvent('onWorkspaceChange', { workdir, workspaceId })}
                  onError={(err) => pushEvent('onError', { message: err.message })}
                />
              ) : (
                <RoamiAgentChat
                  defaultAgent="codex"
                  allowedAgents={['claude', 'codex', 'opencode', 'pi', 'antigravity', 'roami']}
                  workspace={{ mode: 'path', path: '/srv/workspaces/billing-api' }}
                  folders={INITIAL_FOLDERS}
                  skills={INITIAL_SKILLS}
                  mcps={INITIAL_MCPS}
                  onAgentChange={(e) => pushEvent('onAgentChange', e)}
                  onWorkspaceChange={(workdir, workspaceId) => pushEvent('onWorkspaceChange', { workdir, workspaceId })}
                  onError={(err) => pushEvent('onError', { message: err.message })}
                />
              )}
            </RoamiProvider>
          )}
        </div>
      </div>
    </div>
  )
}
