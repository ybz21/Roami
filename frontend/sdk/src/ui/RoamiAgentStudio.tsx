import { useEffect, useRef, useState } from 'react'
import type { AgentKind, FolderMount, McpServerInput, SkillInput, TranscriptBlock, WorkspaceInput } from '../client'
import { useAgentSession, useRemoteConnection, useRoamiContext } from '../react'
import {
  AgentBrandMark,
  ChevronDownIcon,
  FileIcon,
  FolderIcon,
  MicIcon,
  PaperclipIcon,
  SendIcon,
  ServerIcon,
} from './icons'
import { SdkTerminalPane, type SdkTerminalHandle } from './SdkTerminalPane'
import { startBrowserSpeechFallback, startWavRecording, type ActiveRecording } from './voice-recorder'
import './studio.css'

export interface RoamiAgentStudioFeatures {
  terminal?: boolean
  fileExplorer?: boolean
  folderUpload?: boolean
  fileUpload?: boolean
  voiceInput?: boolean
  skillDrawer?: boolean
  serverConfig?: boolean
}

export interface RoamiAgentStudioPermissions {
  allowAgentSwitch?: boolean
  allowWorkdirChange?: boolean
  allowUserManageSkills?: boolean
  allowUserManageMcps?: boolean
  allowServerConfig?: boolean
}

export interface RoamiAgentStudioProps {
  defaultAgent?: AgentKind
  allowedAgents?: AgentKind[]
  defaultModel?: Partial<Record<string, string>>
  defaultView?: 'terminal' | 'chat'
  agentSwitchStrategy?: 'ask' | 'clean' | 'handoff'
  workspace?: WorkspaceInput
  folders?: FolderMount[]
  skills?: SkillInput[]
  mcps?: McpServerInput[]
  features?: RoamiAgentStudioFeatures
  permissions?: RoamiAgentStudioPermissions
  autoConnect?: boolean
  className?: string
  onAgentChange?: (event: { from?: AgentKind; to: AgentKind; sessionId: string; strategy: 'init' | 'clean' | 'handoff' }) => void
  onWorkspaceChange?: (workdir: string, workspaceId: string) => void
  onError?: (err: Error) => void
}

type ContainerSize = 'wide' | 'medium' | 'compact'

function renderMessageBlocks(blocks: TranscriptBlock[] | undefined, fallbackText: string, zh: boolean) {
  if (!blocks || blocks.length === 0) {
    return <div className="roami-sdk-msg-bubble">{fallbackText}</div>
  }
  return (
    <div className="roami-sdk-msg-blocks">
      {blocks.map((block, idx) => {
        if (block.kind === 'text') {
          if (!block.text?.trim()) return null
          return (
            <div key={idx} className="roami-sdk-msg-bubble">
              {block.text}
            </div>
          )
        }
        if (block.kind === 'thinking') {
          if (!block.text?.trim()) return null
          return (
            <details key={idx} className="roami-sdk-thinking">
              <summary>{zh ? '思考过程' : 'Thinking'}</summary>
              <pre className="roami-sdk-thinking-body">{block.text}</pre>
            </details>
          )
        }
        if (block.kind === 'tool_use') {
          return (
            <details key={idx} className="roami-sdk-tool">
              <summary>{`${zh ? '调用工具' : 'Tool'}: ${block.name || 'tool'}`}</summary>
              {block.input && <pre className="roami-sdk-tool-body">{block.input}</pre>}
            </details>
          )
        }
        if (block.kind === 'tool_result') {
          return (
            <details key={idx} className={`roami-sdk-tool ${block.isError ? 'is-error' : ''}`}>
              <summary>{block.isError ? (zh ? '工具执行失败' : 'Tool error') : zh ? '工具结果' : 'Tool result'}</summary>
              {block.text && <pre className="roami-sdk-tool-body">{block.text}</pre>}
            </details>
          )
        }
        return null
      })}
    </div>
  )
}

export function RoamiAgentStudio(props: RoamiAgentStudioProps) {
  const { client, theme, locale } = useRoamiContext()
  const zh = locale !== 'en-US'

  const features = {
    terminal: props.features?.terminal ?? true,
    fileExplorer: props.features?.fileExplorer ?? true,
    folderUpload: props.features?.folderUpload ?? true,
    fileUpload: props.features?.fileUpload ?? true,
    voiceInput: props.features?.voiceInput ?? true,
    skillDrawer: props.features?.skillDrawer ?? true,
    serverConfig: props.features?.serverConfig ?? true,
  }
  const perms = {
    allowAgentSwitch: props.permissions?.allowAgentSwitch ?? true,
    allowWorkdirChange: props.permissions?.allowWorkdirChange ?? true,
    allowUserManageSkills: props.permissions?.allowUserManageSkills ?? true,
    allowUserManageMcps: props.permissions?.allowUserManageMcps ?? true,
    allowServerConfig: props.permissions?.allowServerConfig ?? true,
  }

  const rootRef = useRef<HTMLDivElement>(null)
  const dirInputRef = useRef<HTMLInputElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const messagesEndRef = useRef<HTMLDivElement>(null)
  const termApiRef = useRef<SdkTerminalHandle | null>(null)
  const activeRecordingRef = useRef<ActiveRecording | null>(null)

  const [size, setSize] = useState<ContainerSize>('wide')
  const [view, setView] = useState<'chat' | 'terminal'>(
    props.defaultView ?? (features.terminal ? 'terminal' : 'chat'),
  )
  const [showFiles, setShowFiles] = useState(features.fileExplorer)
  const [showCaps, setShowCaps] = useState(false)
  const [capTab, setCapTab] = useState<'skills' | 'mcps' | 'overlay'>('skills')
  const [openMenu, setOpenMenu] = useState<'none' | 'agent' | 'workdir' | 'server'>('none')
  const [pendingSwitch, setPendingSwitch] = useState<AgentKind | null>(null)
  const [draft, setDraft] = useState('')
  const [recording, setRecording] = useState(false)
  const [transcribing, setTranscribing] = useState(false)
  const [voiceNote, setVoiceNote] = useState<string | null>(null)

  // Remote server config form state
  const remote = useRemoteConnection(props.autoConnect !== false)
  const [serverDraft, setServerDraft] = useState(remote.endpoint.serverUrl)
  const [nodeDraft, setNodeDraft] = useState(remote.endpoint.nodeId || '')
  const [tokenDraft, setTokenDraft] = useState(typeof remote.endpoint.token === 'string' ? remote.endpoint.token : '')

  // Workdir & capability inline forms
  const [workdirDraft, setWorkdirDraft] = useState(props.workspace?.mode === 'path' ? props.workspace.path : '')
  const [skillName, setSkillName] = useState('')
  const [skillMd, setSkillMd] = useState('')
  const [mcpName, setMcpName] = useState('')
  const [mcpUrl, setMcpUrl] = useState('')
  const [mcpTransport, setMcpTransport] = useState<'streamable_http' | 'sse'>('streamable_http')

  const sessionState = useAgentSession({
    defaultAgent: props.defaultAgent,
    allowedAgents: props.allowedAgents,
    defaultModel: props.defaultModel,
    workspace: props.workspace,
    folders: props.folders,
    skills: props.skills,
    mcps: props.mcps,
    autoConnect: props.autoConnect,
    pollTranscript: view === 'chat',
    onAgentChange: props.onAgentChange,
    onWorkspaceChange: props.onWorkspaceChange,
    onError: props.onError,
  })

  // Fall back to rendered chat automatically if the connected agent has no PTY terminal.
  useEffect(() => {
    if (sessionState.session && !sessionState.session.nativeSession && view === 'terminal') {
      setView('chat')
    }
  }, [sessionState.session, view])

  // Auto-scroll rendered conversation on new turns.
  useEffect(() => {
    if (view === 'chat') {
      messagesEndRef.current?.scrollIntoView?.({ behavior: 'smooth', block: 'end' })
    }
  }, [sessionState.messages.length, sessionState.awaitingReply, view])

  // Release microphone resources on unmount.
  useEffect(() => {
    return () => {
      activeRecordingRef.current?.cancel()
      activeRecordingRef.current = null
    }
  }, [])

  // Container-first responsive sizing (never reads window.innerWidth)
  useEffect(() => {
    const el = rootRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const update = (w: number) => {
      if (w < 560) {
        setSize('compact')
        setShowFiles(false)
      } else if (w < 960) {
        setSize('medium')
      } else {
        setSize('wide')
      }
    }
    update(el.getBoundingClientRect().width || 1024)
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width
      if (w) update(w)
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const activeAgentInfo = sessionState.agents.find((a) => a.kind === sessionState.agent)
  const enabledSkills = sessionState.skills.filter((s) => s.enabled !== false)
  const enabledMcps = sessionState.mcps.filter((m) => m.enabled !== false)
  const resolvedTheme = theme === 'auto' ? 'dark' : theme

  const handleAgentPick = (nextKind: AgentKind) => {
    setOpenMenu('none')
    if (nextKind === sessionState.agent) return
    const strategy = props.agentSwitchStrategy || 'ask'
    if (strategy === 'ask' && sessionState.messages.length > 0) {
      setPendingSwitch(nextKind)
      return
    }
    void sessionState.switchAgent(nextKind, strategy === 'handoff' ? 'handoff' : 'clean').catch(() => {})
  }

  const handleSend = () => {
    if (!draft.trim()) return
    const text = draft
    setDraft('')
    void sessionState.send(text).catch(() => {})
  }

  const insertToken = (token: string) => {
    if (view === 'terminal' && termApiRef.current) {
      termApiRef.current.sendInput(token + ' ')
      return
    }
    setDraft((prev) => (prev ? prev.trimEnd() + ' ' : '') + token + ' ')
  }

  const handleFilePick = async (files: FileList | null) => {
    if (!files?.length) return
    try {
      const res = await sessionState.uploadFiles(files)
      const tokens = (res.uploadedPaths || []).map((p) => `@${p}`).join(' ')
      if (tokens) insertToken(tokens)
    } catch {
      // Error surfaced via sessionState.error
    }
  }

  const handleVoiceToggle = async () => {
    setVoiceNote(null)
    if (recording && activeRecordingRef.current) {
      setRecording(false)
      setTranscribing(true)
      const rec = activeRecordingRef.current
      activeRecordingRef.current = null
      try {
        const wav = await rec.stop()
        const text = await sessionState.transcribeVoice(wav)
        if (text) {
          setDraft((prev) => (prev ? prev.trimEnd() + ' ' : '') + text)
        } else {
          setVoiceNote(zh ? '未识别到语音内容' : 'No speech detected')
        }
      } catch (err) {
        // Fallback to browser SpeechRecognition if remote ASR is unconfigured
        try {
          const text = await startBrowserSpeechFallback(locale || 'zh-CN')
          if (text) setDraft((prev) => (prev ? prev.trimEnd() + ' ' : '') + text)
        } catch {
          setVoiceNote(err instanceof Error ? err.message : String(err))
        }
      } finally {
        setTranscribing(false)
      }
      return
    }

    try {
      const rec = await startWavRecording()
      activeRecordingRef.current = rec
      setRecording(true)
    } catch (err) {
      // Fallback to browser SpeechRecognition when MediaDevices/AudioContext isn't available
      setTranscribing(true)
      try {
        const text = await startBrowserSpeechFallback(locale || 'zh-CN')
        if (text) setDraft((prev) => (prev ? prev.trimEnd() + ' ' : '') + text)
      } catch {
        setVoiceNote(err instanceof Error ? err.message : String(err))
      } finally {
        setTranscribing(false)
      }
    }
  }

  const handleServerSave = async () => {
    try {
      await remote.configure({
        serverUrl: serverDraft,
        nodeId: nodeDraft || undefined,
        token: tokenDraft || remote.endpoint.token,
      })
      setOpenMenu('none')
    } catch {
      // Error is reflected in remote.probe
    }
  }

  const statusDotClass =
    remote.status === 'connected' ? 'ok' : remote.status === 'error' ? 'danger' : 'warn'

  return (
    <div
      ref={rootRef}
      className={`roami-sdk ${props.className || ''}`.trim()}
      data-theme={resolvedTheme}
      data-size={size}
      data-pointer="fine"
    >
      {/* Top Toolbar */}
      <div className="roami-sdk-topbar">
        <div className="roami-sdk-bar-group">
          {features.fileExplorer && (
            <button
              type="button"
              className={`roami-sdk-btn ${showFiles ? 'active' : ''}`}
              aria-label={zh ? '切换工作区文件面板' : 'Toggle workspace files'}
              onClick={() => {
                setShowFiles((v) => {
                  const next = !v
                  if (next && size !== 'wide') setShowCaps(false)
                  return next
                })
              }}
            >
              <FolderIcon />
            </button>
          )}

          <button
            type="button"
            className="roami-sdk-btn"
            disabled={!perms.allowAgentSwitch}
            aria-label={zh ? '选择智能体' : 'Select agent'}
            onClick={() => setOpenMenu((m) => (m === 'agent' ? 'none' : 'agent'))}
          >
            <AgentBrandMark kind={sessionState.agent} />
            <strong>{activeAgentInfo?.displayName || sessionState.agent || (zh ? '默认智能体' : 'Default agent')}</strong>
            {perms.allowAgentSwitch && <ChevronDownIcon />}
          </button>

          <button
            type="button"
            className="roami-sdk-btn"
            disabled={!perms.allowWorkdirChange}
            aria-label={zh ? '设置工作目录' : 'Configure working directory'}
            onClick={() => {
              setWorkdirDraft(sessionState.workdir)
              setOpenMenu((m) => (m === 'workdir' ? 'none' : 'workdir'))
            }}
          >
            <FolderIcon />
            <span className="roami-sdk-path">{sessionState.workdir || (zh ? '选择工作目录' : 'Select workdir')}</span>
          </button>
        </div>

        <div className="roami-sdk-bar-group">
          {features.serverConfig && (
            <button
              type="button"
              className={`roami-sdk-btn ${openMenu === 'server' ? 'active' : ''}`}
              disabled={!perms.allowServerConfig}
              aria-label={zh ? '配置远程 Roami 地址' : 'Configure remote Roami server'}
              onClick={() => {
                setServerDraft(remote.endpoint.serverUrl)
                setNodeDraft(remote.endpoint.nodeId || '')
                setOpenMenu((m) => (m === 'server' ? 'none' : 'server'))
              }}
            >
              <span className={`roami-sdk-dot ${statusDotClass}`} />
              <ServerIcon />
              <span className="roami-sdk-hide-compact">
                {remote.probe?.ok ? `${remote.probe.latencyMs}ms` : zh ? '远程连接' : 'Remote'}
              </span>
            </button>
          )}

          {features.terminal && (
            <div className="roami-sdk-seg" role="group" aria-label={zh ? '视图模式' : 'View mode'}>
              <button type="button" className={view === 'terminal' ? 'active' : ''} onClick={() => setView('terminal')}>
                {zh ? '终端' : 'Terminal'}
              </button>
              <button type="button" className={view === 'chat' ? 'active' : ''} onClick={() => setView('chat')}>
                {zh ? '渲染' : 'Rendered'}
              </button>
            </div>
          )}

          {features.skillDrawer && (
            <button
              type="button"
              className={`roami-sdk-btn ${showCaps ? 'active' : ''}`}
              aria-label={`Skills ${enabledSkills.length} · MCP ${enabledMcps.length}`}
              onClick={() => {
                setShowCaps((v) => {
                  const next = !v
                  if (next && size !== 'wide') setShowFiles(false)
                  return next
                })
              }}
            >
              <span className="roami-sdk-dot ok" />
              <span className="roami-sdk-hide-compact">{`Skills ${enabledSkills.length} · MCP ${enabledMcps.length}`}</span>
              <span className="roami-sdk-show-compact">{`${zh ? '能力' : 'Caps'} ${enabledSkills.length + enabledMcps.length}`}</span>
            </button>
          )}
        </div>
      </div>

      {/* Popover: Agent Switcher */}
      {openMenu === 'agent' && (
        <div className="roami-sdk-popover" role="menu" aria-label={zh ? '智能体列表' : 'Agents'}>
          {sessionState.agents.length === 0 ? (
            <div style={{ padding: '8px 10px', fontSize: 12, color: 'var(--text-dim)' }}>
              {sessionState.agentsLoaded
                ? zh
                  ? '暂无可用智能体，请检查远程连接或 Token 权限'
                  : 'No agents available; check remote server or token policy'
                : zh
                  ? '正在从远程服务加载智能体列表…'
                  : 'Loading agents from remote server…'}
            </div>
          ) : (
            sessionState.agents.map((item) => (
              <button
                key={item.kind}
                type="button"
                className={`roami-sdk-row ${item.kind === sessionState.agent ? 'selected' : ''}`}
                style={{ width: '100%' }}
                onClick={() => handleAgentPick(item.kind)}
              >
                <span className="roami-sdk-bar-group">
                  <AgentBrandMark kind={item.kind} />
                  <span style={{ textAlign: 'left' }}>
                    <div style={{ fontWeight: 600 }}>{item.displayName}</div>
                    <div style={{ fontSize: 11, color: 'var(--text-dim)' }}>{item.overlayMode || item.kind}</div>
                  </span>
                </span>
                <span className={`roami-sdk-badge ${item.kind === sessionState.agent ? 'accent' : 'ok'}`}>
                  {item.kind === sessionState.agent ? (zh ? '当前' : 'Active') : (zh ? '就绪' : 'Ready')}
                </span>
              </button>
            ))
          )}
        </div>
      )}

      {/* Popover: Workdir Configuration */}
      {openMenu === 'workdir' && (
        <div className="roami-sdk-popover" role="dialog" aria-label={zh ? '工作目录配置' : 'Workdir'}>
          <div className="roami-sdk-field">
            <label htmlFor="roami-workdir-input">{zh ? '远程宿主机工作目录（受白名单围栏保护）' : 'Remote Working Directory'}</label>
            <input
              id="roami-workdir-input"
              value={workdirDraft}
              onChange={(e) => setWorkdirDraft(e.target.value)}
              placeholder="/srv/workspaces/project-a"
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 6 }}>
            <button type="button" className="roami-sdk-btn" onClick={() => setOpenMenu('none')}>
              {zh ? '取消' : 'Cancel'}
            </button>
            <button
              type="button"
              className="roami-sdk-btn-primary"
              onClick={() => {
                if (!workdirDraft.trim()) return
                setOpenMenu('none')
                void sessionState.setWorkdir({ mode: 'path', path: workdirDraft.trim() }).catch(() => {})
              }}
            >
              {zh ? '应用工作目录' : 'Apply Workdir'}
            </button>
          </div>
        </div>
      )}

      {/* Popover: Remote Roami Server Configuration */}
      {openMenu === 'server' && (
        <div className="roami-sdk-popover right" role="dialog" aria-label={zh ? '远程 Roami 连接配置' : 'Remote Server'}>
          <div className="roami-sdk-field">
            <label htmlFor="roami-server-url">{zh ? '远程 Roami 服务地址（serverUrl）' : 'Remote Roami Server URL'}</label>
            <input
              id="roami-server-url"
              value={serverDraft}
              onChange={(e) => setServerDraft(e.target.value)}
              placeholder="https://roami.example.com:13579"
            />
          </div>
          <div className="roami-sdk-field">
            <label htmlFor="roami-node-id">{zh ? '集群节点 ID（可选，经 Hub 路由）' : 'Hub Node ID (optional)'}</label>
            <input
              id="roami-node-id"
              value={nodeDraft}
              onChange={(e) => setNodeDraft(e.target.value)}
              placeholder="workstation-01"
            />
          </div>
          <div className="roami-sdk-field">
            <label htmlFor="roami-embed-token">{zh ? 'EmbedToken（Bearer）' : 'EmbedToken (Bearer)'}</label>
            <input
              id="roami-embed-token"
              type="password"
              value={tokenDraft}
              onChange={(e) => setTokenDraft(e.target.value)}
              placeholder="sdk1...."
            />
          </div>
          {remote.probe && (
            <div style={{ fontSize: 12, marginBottom: 8, color: remote.probe.ok ? 'var(--ok)' : 'var(--danger)' }}>
              {remote.probe.ok
                ? `${zh ? '已连接' : 'Connected'} · ${remote.probe.latencyMs}ms · Roami ${remote.probe.roamiVersion || ''}`
                : `${zh ? '连接失败' : 'Failed'}: ${remote.probe.error}`}
            </div>
          )}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 6 }}>
            <button type="button" className="roami-sdk-btn" onClick={() => setOpenMenu('none')}>
              {zh ? '关闭' : 'Close'}
            </button>
            <button type="button" className="roami-sdk-btn-primary" onClick={() => void handleServerSave()}>
              {zh ? '保存并探测连接' : 'Save & Probe'}
            </button>
          </div>
        </div>
      )}

      {/* Main Split Body */}
      <div className="roami-sdk-body">
        {features.fileExplorer && showFiles && (
          <aside className="roami-sdk-files" aria-label={zh ? '工作区与文件夹' : 'Workspace files'}>
            <div className="roami-sdk-pane-head">
              <span>{zh ? '工作区与文件夹' : 'Workspace'}</span>
              {features.folderUpload && (
                <>
                  <input
                    ref={dirInputRef}
                    type="file"
                    multiple
                    style={{ display: 'none' }}
                    {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
                    onChange={(e) => {
                      if (e.target.files?.length) {
                        void sessionState.uploadDirectory(e.target.files).catch(() => {})
                        e.target.value = ''
                      }
                    }}
                  />
                  <button
                    type="button"
                    className="roami-sdk-chip"
                    onClick={() => dirInputRef.current?.click()}
                  >
                    {zh ? '上传文件夹' : 'Upload dir'}
                  </button>
                </>
              )}
            </div>
            <div className="roami-sdk-scroll">
              <div style={{ fontSize: 11, color: 'var(--text-dimmer)', padding: '4px 6px' }}>
                {zh ? '工作目录文件' : 'Working directory'}
              </div>
              {sessionState.files.length === 0 ? (
                <div style={{ fontSize: 12, color: 'var(--text-dim)', padding: '6px 8px' }}>
                  {zh ? '暂无文件，可上传文件夹或切换目录' : 'No files yet'}
                </div>
              ) : (
                sessionState.files.map((f) => (
                  <div key={f.path} className="roami-sdk-row">
                    <span className="roami-sdk-row-label">
                      {f.isDir ? <FolderIcon /> : <FileIcon />}
                      <span className="roami-sdk-path" title={f.path}>{f.path}</span>
                    </span>
                    <button
                      type="button"
                      className="roami-sdk-chip"
                      aria-label={`Mention ${f.path}`}
                      onClick={() => insertToken(`@${f.path}`)}
                    >
                      @
                    </button>
                  </div>
                ))
              )}

              <div style={{ fontSize: 11, color: 'var(--text-dimmer)', padding: '10px 6px 4px' }}>
                {zh ? '挂载文件夹 (folders)' : 'Mounted folders'}
              </div>
              {sessionState.folders.map((fl) => (
                <div key={fl.id || fl.alias} className="roami-sdk-row">
                  <span className="roami-sdk-row-label">
                    <FolderIcon />
                    <span className="roami-sdk-path" title={`${fl.alias}/`}>{fl.alias}/</span>
                  </span>
                  <span className="roami-sdk-bar-group">
                    <span className="roami-sdk-badge">{(fl.access || 'ro').toUpperCase()}</span>
                    <button
                      type="button"
                      className="roami-sdk-chip"
                      onClick={() => insertToken(`@${fl.alias}/`)}
                    >
                      @
                    </button>
                  </span>
                </div>
              ))}
            </div>
          </aside>
        )}

        {/* Center Chat / Terminal Stage */}
        <div className="roami-sdk-stage">
          {sessionState.error && (
            <div className="roami-sdk-error" role="alert">
              <span>{sessionState.error}</span>
              <button type="button" className="roami-sdk-chip" onClick={sessionState.clearError}>
                {zh ? '关闭' : 'Dismiss'}
              </button>
            </div>
          )}

          {view === 'chat' ? (
            <>
              <div className="roami-sdk-messages">
                {sessionState.messages.length === 0 ? (
                  <div className="roami-sdk-msg system">
                    <div className="roami-sdk-msg-bubble">
                      {zh
                        ? `当前智能体：${activeAgentInfo?.displayName || sessionState.agent}。直接发送消息、上传文件或使用语音输入；也可切到「终端」查看实时 TUI。`
                        : `Agent: ${activeAgentInfo?.displayName || sessionState.agent}. Send a message, attach files, or use voice input; switch to Terminal for live TUI.`}
                    </div>
                  </div>
                ) : (
                  sessionState.messages.map((m) => (
                    <div key={m.id} className={`roami-sdk-msg ${m.role}`}>
                      {m.role !== 'system' && (
                        <div className="roami-sdk-msg-meta">
                          {m.role === 'assistant' && m.agent && <AgentBrandMark kind={m.agent} />}
                          <span>{m.role === 'user' ? (zh ? '你' : 'You') : m.agent || sessionState.agent}</span>
                        </div>
                      )}
                      {renderMessageBlocks(m.blocks, m.text, zh)}
                    </div>
                  ))
                )}
                {sessionState.awaitingReply && (
                  <div className="roami-sdk-typing" role="status">
                    <span className="roami-sdk-dot warn" />
                    <span>{zh ? '智能体正在处理…' : 'Agent is working…'}</span>
                  </div>
                )}
                <div ref={messagesEndRef} />
              </div>

              <div className="roami-sdk-composer">
                <div className="roami-sdk-composer-box">
                  <textarea
                    value={draft}
                    onChange={(e) => setDraft(e.target.value)}
                    placeholder={zh ? '输入指令（Ctrl/Cmd+Enter 发送）' : 'Message agent (Ctrl/Cmd+Enter to send)'}
                    onKeyDown={(e) => {
                      if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                        e.preventDefault()
                        handleSend()
                      }
                    }}
                  />
                  {voiceNote && (
                    <div style={{ fontSize: 12, color: 'var(--warn)' }}>{voiceNote}</div>
                  )}
                  <div className="roami-sdk-composer-foot">
                    <div className="roami-sdk-chips">
                      {enabledSkills.map((s) => (
                        <button
                          key={s.id || s.name}
                          type="button"
                          className="roami-sdk-chip"
                          onClick={() => insertToken(`/${s.name}`)}
                        >
                          /{s.name}
                        </button>
                      ))}
                    </div>
                    <div className="roami-sdk-composer-actions">
                      {features.fileUpload && (
                        <>
                          <input
                            ref={fileInputRef}
                            type="file"
                            multiple
                            style={{ display: 'none' }}
                            onChange={(e) => {
                              void handleFilePick(e.target.files)
                              e.target.value = ''
                            }}
                          />
                          <button
                            type="button"
                            className="roami-sdk-icon-btn"
                            disabled={sessionState.busy}
                            aria-label={zh ? '上传文件' : 'Upload files'}
                            onClick={() => fileInputRef.current?.click()}
                          >
                            <PaperclipIcon />
                          </button>
                        </>
                      )}
                      {features.voiceInput && (
                        <button
                          type="button"
                          className={`roami-sdk-icon-btn ${recording ? 'recording' : ''}`}
                          disabled={transcribing}
                          aria-label={
                            recording
                              ? zh ? '停止语音输入' : 'Stop voice input'
                              : zh ? '语音输入' : 'Voice input'
                          }
                          aria-pressed={recording}
                          onClick={() => void handleVoiceToggle()}
                        >
                          <MicIcon />
                          {(recording || transcribing) && (
                            <span>{recording ? (zh ? '录音中' : 'Rec') : zh ? '识别中' : '…'}</span>
                          )}
                        </button>
                      )}
                      <button
                        type="button"
                        className="roami-sdk-btn-primary"
                        disabled={sessionState.busy || !draft.trim()}
                        onClick={handleSend}
                      >
                        <SendIcon />
                        <span>{zh ? '发送' : 'Send'}</span>
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            </>
          ) : sessionState.session ? (
            <SdkTerminalPane
              client={client}
              sessionId={sessionState.session.sessionId}
              nativeSession={sessionState.session.nativeSession}
              theme={resolvedTheme}
              locale={locale}
              apiRef={termApiRef}
            />
          ) : (
            <div className="roami-sdk-terminal" aria-label={zh ? '远程实时终端' : 'Remote live terminal'}>
              <div className="roami-sdk-term-banner">
                <span className="roami-sdk-dot warn" />
                <span>{zh ? '正在启动远程智能体会话…' : 'Starting remote agent session…'}</span>
              </div>
            </div>
          )}
        </div>

        {/* Right Capability Drawer */}
        {features.skillDrawer && showCaps && (
          <aside className="roami-sdk-drawer" aria-label={zh ? '能力覆盖层配置' : 'Capabilities'}>
            <div className="roami-sdk-pane-head">
              <span>{zh ? '会话能力覆盖层' : 'Session Overlay'}</span>
              <button type="button" className="roami-sdk-chip" onClick={() => setShowCaps(false)}>
                {zh ? '关闭' : 'Close'}
              </button>
            </div>
            <div className="roami-sdk-tabs" role="tablist">
              <button type="button" className={capTab === 'skills' ? 'active' : ''} onClick={() => setCapTab('skills')}>
                Skills
              </button>
              <button type="button" className={capTab === 'mcps' ? 'active' : ''} onClick={() => setCapTab('mcps')}>
                MCP
              </button>
              <button type="button" className={capTab === 'overlay' ? 'active' : ''} onClick={() => setCapTab('overlay')}>
                {zh ? '注入预览' : 'Overlay'}
              </button>
            </div>
            <div className="roami-sdk-scroll">
              {capTab === 'skills' && (
                <>
                  {sessionState.skills.map((s) => (
                    <div key={s.id || s.name} className="roami-sdk-card">
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                        <strong style={{ fontSize: 13 }}>{s.name}</strong>
                        <button
                          type="button"
                          className={`roami-sdk-badge ${s.enabled !== false ? 'ok' : ''}`}
                          disabled={s.locked || !perms.allowUserManageSkills}
                          onClick={() => void sessionState.toggleSkill(s.name).catch(() => {})}
                        >
                          {s.locked ? (zh ? '宿主锁定' : 'Locked') : s.enabled !== false ? (zh ? '已启用' : 'On') : (zh ? '已停用' : 'Off')}
                        </button>
                      </div>
                      <div style={{ fontSize: 11.5, color: 'var(--text-dim)', marginTop: 4 }}>
                        {s.description || s.source}
                      </div>
                    </div>
                  ))}
                  {perms.allowUserManageSkills && (
                    <div className="roami-sdk-card">
                      <div className="roami-sdk-field">
                        <label htmlFor="roami-add-skill-name">{zh ? '注入内联 Skill' : 'Add inline Skill'}</label>
                        <input
                          id="roami-add-skill-name"
                          value={skillName}
                          onChange={(e) => setSkillName(e.target.value)}
                          placeholder="sql-audit"
                        />
                      </div>
                      <div className="roami-sdk-field">
                        <textarea
                          rows={2}
                          value={skillMd}
                          onChange={(e) => setSkillMd(e.target.value)}
                          placeholder="SKILL.md content..."
                        />
                      </div>
                      <button
                        type="button"
                        className="roami-sdk-btn-primary"
                        onClick={() => {
                          if (!skillName.trim() || !skillMd.trim()) return
                          const next = { source: 'inline' as const, name: skillName.trim(), skillMd: skillMd.trim() }
                          setSkillName('')
                          setSkillMd('')
                          void sessionState.addSkill(next).catch(() => {})
                        }}
                      >
                        {zh ? '注入会话' : 'Inject Skill'}
                      </button>
                    </div>
                  )}
                </>
              )}

              {capTab === 'mcps' && (
                <>
                  {sessionState.mcps.map((m) => (
                    <div key={m.id || m.name} className="roami-sdk-card">
                      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                        <strong style={{ fontSize: 13 }}>{m.name}</strong>
                        <button
                          type="button"
                          className={`roami-sdk-badge ${m.enabled !== false ? 'ok' : ''}`}
                          disabled={m.locked || !perms.allowUserManageMcps}
                          onClick={() => void sessionState.toggleMcp(m.name).catch(() => {})}
                        >
                          {m.locked ? (zh ? '宿主锁定' : 'Locked') : m.enabled !== false ? (zh ? '已启用' : 'On') : (zh ? '已停用' : 'Off')}
                        </button>
                      </div>
                      <div style={{ fontSize: 11.5, color: 'var(--text-dim)', marginTop: 4 }}>
                        {m.transport} · {m.url || m.refName || m.templateId}
                      </div>
                    </div>
                  ))}
                  {perms.allowUserManageMcps && (
                    <div className="roami-sdk-card">
                      <div className="roami-sdk-field">
                        <label htmlFor="roami-add-mcp-name">{zh ? '接入远程 MCP' : 'Attach remote MCP'}</label>
                        <input
                          id="roami-add-mcp-name"
                          value={mcpName}
                          onChange={(e) => setMcpName(e.target.value)}
                          placeholder="jira"
                        />
                      </div>
                      <div className="roami-sdk-field">
                        <select value={mcpTransport} onChange={(e) => setMcpTransport(e.target.value as 'streamable_http' | 'sse')}>
                          <option value="streamable_http">streamable_http</option>
                          <option value="sse">sse</option>
                        </select>
                      </div>
                      <div className="roami-sdk-field">
                        <input
                          value={mcpUrl}
                          onChange={(e) => setMcpUrl(e.target.value)}
                          placeholder="https://mcp.example.com/jira"
                        />
                      </div>
                      <button
                        type="button"
                        className="roami-sdk-btn-primary"
                        onClick={() => {
                          if (!mcpName.trim() || !mcpUrl.trim()) return
                          const next = { name: mcpName.trim(), transport: mcpTransport, url: mcpUrl.trim() }
                          setMcpName('')
                          setMcpUrl('')
                          void sessionState.addMcp(next).catch(() => {})
                        }}
                      >
                        {zh ? '挂载 MCP' : 'Attach MCP'}
                      </button>
                    </div>
                  )}
                </>
              )}

              {capTab === 'overlay' && (
                <pre className="roami-sdk-pre">
                  {sessionState.session?.overlay?.launchPreview ||
                    (zh ? '会话建立后将展示隔离 Overlay 启动预览。' : 'Overlay preview appears after session starts.')}
                </pre>
              )}
            </div>
          </aside>
        )}
      </div>

      {/* Agent Switch Handoff Confirmation */}
      {pendingSwitch && (
        <div className="roami-sdk-modal-backdrop" role="dialog" aria-modal="true">
          <div className="roami-sdk-modal">
            <h3 style={{ margin: '0 0 8px', fontSize: 15 }}>
              {zh ? `切换到 ${pendingSwitch}` : `Switch to ${pendingSwitch}`}
            </h3>
            <p style={{ margin: '0 0 12px', fontSize: 13, color: 'var(--text-dim)' }}>
              {zh
                ? '当前工作目录、挂载文件夹、Skill 与 MCP 将自动按目标智能体重新物化。'
                : 'Working directory, mounted folders, skills, and MCPs will be preserved and rematerialized.'}
            </p>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, flexWrap: 'wrap' }}>
              <button type="button" className="roami-sdk-btn" onClick={() => setPendingSwitch(null)}>
                {zh ? '取消' : 'Cancel'}
              </button>
              <button
                type="button"
                className="roami-sdk-btn"
                onClick={() => {
                  const target = pendingSwitch
                  setPendingSwitch(null)
                  void sessionState.switchAgent(target, 'clean').catch(() => {})
                }}
              >
                {zh ? '新建干净会话' : 'Clean session'}
              </button>
              <button
                type="button"
                className="roami-sdk-btn-primary"
                onClick={() => {
                  const target = pendingSwitch
                  setPendingSwitch(null)
                  const brief = sessionState.messages
                    .slice(-6)
                    .map((m) => `${m.role}: ${m.text}`)
                    .join('\n')
                  void sessionState.switchAgent(target, 'handoff', brief).catch(() => {})
                }}
              >
                {zh ? '携带摘要交接' : 'Handoff with brief'}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
