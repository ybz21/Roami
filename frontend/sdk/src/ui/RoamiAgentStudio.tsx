import { useEffect, useRef, useState } from 'react'
import type {
  AgentKind,
  FolderMount,
  MCPImportResult,
  McpServerInput,
  SessionMode,
  SessionRecord,
  SkillInput,
  WorkspaceInput,
} from '../client'
import { useAgentSession, useRemoteConnection, useRoamiContext } from '../react'
import {
  AgentBrandMark,
  ChevronDownIcon,
  CloseIcon,
  FolderIcon,
  HistoryIcon,
  PlusIcon,
  ResetIcon,
  ServerIcon,
  TrashIcon,
  UploadIcon,
} from './icons'
import { SdkConversationView } from './SdkConversationView'
import { SdkFilePane } from './SdkFilePane'
import { SdkTerminalPane, type SdkTerminalHandle } from './SdkTerminalPane'
import { startBrowserSpeechFallback, startWavRecording, type ActiveRecording } from './voice-recorder'
import './studio.css'

export interface RoamiAgentStudioFeatures {
  terminal?: boolean
  liveTerminalTail?: boolean
  fileExplorer?: boolean
  folderUpload?: boolean
  fileUpload?: boolean
  voiceInput?: boolean
  skillDrawer?: boolean
  serverConfig?: boolean
  sessionHistory?: boolean
  sessionReset?: boolean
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
  sessionMode?: SessionMode
  scopeKey?: string
  sessionId?: string
  contextEnvelope?: Record<string, unknown>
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
  onSessionChange?: (session: SessionRecord) => void
  onError?: (err: Error) => void
}

type ContainerSize = 'wide' | 'medium' | 'compact'

function formatRelativeTime(iso?: string, zh = true): string {
  if (!iso) return ''
  const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000))
  if (Number.isNaN(diffSec)) return ''
  if (diffSec < 60) return zh ? '刚刚' : 'just now'
  const min = Math.floor(diffSec / 60)
  if (min < 60) return zh ? `${min}分钟前` : `${min}m ago`
  const hr = Math.floor(min / 60)
  if (hr < 24) return zh ? `${hr}小时前` : `${hr}h ago`
  return zh ? `${Math.floor(hr / 24)}天前` : `${Math.floor(hr / 24)}d ago`
}

export function RoamiAgentStudio(props: RoamiAgentStudioProps) {
  const { client, theme, locale } = useRoamiContext()
  const zh = locale !== 'en-US'
  const sessionMode: SessionMode = props.sessionMode || 'multi'

  const features = {
    terminal: props.features?.terminal ?? true,
    liveTerminalTail: props.features?.liveTerminalTail ?? true,
    fileExplorer: props.features?.fileExplorer ?? true,
    folderUpload: props.features?.folderUpload ?? true,
    fileUpload: props.features?.fileUpload ?? true,
    voiceInput: props.features?.voiceInput ?? true,
    skillDrawer: props.features?.skillDrawer ?? true,
    serverConfig: props.features?.serverConfig ?? true,
    sessionHistory: props.features?.sessionHistory ?? sessionMode !== 'single',
    sessionReset: props.features?.sessionReset ?? true,
  }
  const perms = {
    allowAgentSwitch: props.permissions?.allowAgentSwitch ?? true,
    allowWorkdirChange: props.permissions?.allowWorkdirChange ?? true,
    allowUserManageSkills: props.permissions?.allowUserManageSkills ?? true,
    allowUserManageMcps: props.permissions?.allowUserManageMcps ?? true,
    allowServerConfig: props.permissions?.allowServerConfig ?? true,
  }

  const rootRef = useRef<HTMLDivElement>(null)
  const messagesEndRef = useRef<HTMLDivElement>(null)
  const termApiRef = useRef<SdkTerminalHandle | null>(null)
  const activeRecordingRef = useRef<ActiveRecording | null>(null)
  const skillArchiveRef = useRef<HTMLInputElement>(null)
  const skillDirRef = useRef<HTMLInputElement>(null)
  const mcpFileRef = useRef<HTMLInputElement>(null)

  const [size, setSize] = useState<ContainerSize>('wide')
  // Default to Roami's rendered conversation view (with collapsible LiveTail + 1-click switch to full Terminal).
  const [view, setView] = useState<'chat' | 'terminal'>(
    features.terminal ? (props.defaultView ?? 'chat') : 'chat',
  )
  const [showFiles, setShowFiles] = useState(features.fileExplorer)
  const [previewPath, setPreviewPath] = useState<string | null>(null)
  const [showCaps, setShowCaps] = useState(false)
  const [showLiveTail, setShowLiveTail] = useState(false)
  const [capTab, setCapTab] = useState<'skills' | 'mcps' | 'overlay'>('skills')
  const [openMenu, setOpenMenu] = useState<'none' | 'agent' | 'sessions' | 'workdir' | 'server'>('none')
  const [pendingSwitch, setPendingSwitch] = useState<AgentKind | null>(null)
  const [draft, setDraft] = useState('')
  const [recording, setRecording] = useState(false)
  const [transcribing, setTranscribing] = useState(false)
  const [voiceNote, setVoiceNote] = useState<string | null>(null)
  const [mcpImportNote, setMcpImportNote] = useState<string | null>(null)
  const [mcpJsonDraft, setMcpJsonDraft] = useState('')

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
    sessionMode,
    scopeKey: props.scopeKey,
    sessionId: props.sessionId,
    workspace: props.workspace,
    folders: props.folders,
    skills: props.skills,
    mcps: props.mcps,
    contextEnvelope: props.contextEnvelope,
    autoConnect: props.autoConnect,
    pollTranscript: view === 'chat',
    pollTail: view === 'chat' && features.terminal && features.liveTerminalTail && showLiveTail,
    onAgentChange: props.onAgentChange,
    onWorkspaceChange: props.onWorkspaceChange,
    onSessionChange: props.onSessionChange,
    onError: props.onError,
  })

  // Fall back to rendered chat automatically if terminal is disabled or the connected agent has no PTY terminal.
  useEffect(() => {
    if (view === 'terminal' && (!features.terminal || (sessionState.session && !sessionState.session.nativeSession))) {
      setView('chat')
    }
  }, [features.terminal, sessionState.session, view])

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
      } else if (w < 920) {
        setSize('medium')
        setShowFiles(false)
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

  // Sync explicit fileExplorer prop toggle without remounting the session!
  useEffect(() => {
    if (!features.fileExplorer) {
      setShowFiles(false)
    } else if (size === 'wide') {
      setShowFiles(true)
    }
  }, [features.fileExplorer, size])

  const activeAgentInfo = sessionState.agents.find((a) => a.kind === sessionState.agent)
  const enabledSessionSkills = sessionState.skills.filter((s) => s.enabled !== false)
  const enabledUserSkills = sessionState.userSkills.filter((s) => s.enabledDefault)
  const enabledSessionMcps = sessionState.mcps.filter((m) => m.enabled !== false)
  const enabledUserMcps = sessionState.userMcps.filter((m) => m.enabledDefault)
  const totalSkillCount = enabledSessionSkills.length + enabledUserSkills.length
  const totalMcpCount = enabledSessionMcps.length + enabledUserMcps.length
  const composerSkillChips: SkillInput[] = [
    ...enabledSessionSkills,
    ...enabledUserSkills
      .filter((u) => !enabledSessionSkills.some((s) => s.name === u.name))
      .map((u) => ({ id: u.id, source: 'path' as const, name: u.name, description: u.description })),
  ]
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

  const handleOpenFileInPane = (path: string) => {
    if (!features.fileExplorer) return
    setShowCaps(false)
    setShowFiles(true)
    setPreviewPath(path)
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
      // Error reflected in remote.probe
    }
  }

  const summarizeMcpImport = (res: MCPImportResult) => {
    const okCount = res.imported?.length || 0
    const rejCount = res.rejected?.length || 0
    if (rejCount > 0) {
      const reasons = res.rejected.map((r) => `${r.name || '?'}: ${r.code}`).join('; ')
      setMcpImportNote(
        zh ? `已导入 ${okCount} 项，拦截 ${rejCount} 项（${reasons}）` : `Imported ${okCount}, rejected ${rejCount} (${reasons})`,
      )
    } else {
      setMcpImportNote(zh ? `已导入 ${okCount} 项 MCP 配置并加入默认能力库` : `Imported ${okCount} MCP servers`)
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
          <button
            type="button"
            className="roami-sdk-btn"
            disabled={!perms.allowAgentSwitch}
            aria-label={zh ? '选择智能体' : 'Select agent'}
            onClick={() => setOpenMenu((m) => (m === 'agent' ? 'none' : 'agent'))}
          >
            <AgentBrandMark kind={sessionState.agent} />
            <strong>{activeAgentInfo?.displayName || sessionState.agent || (zh ? '智能体' : 'Agent')}</strong>
            {perms.allowAgentSwitch && <ChevronDownIcon />}
          </button>

          {features.sessionHistory && (
            <button
              type="button"
              className={`roami-sdk-btn ${openMenu === 'sessions' ? 'active' : ''}`}
              aria-label={zh ? '会话列表' : 'Session list'}
              onClick={() => {
                if (openMenu !== 'sessions') void sessionState.refreshSessions()
                setOpenMenu((m) => (m === 'sessions' ? 'none' : 'sessions'))
              }}
            >
              <HistoryIcon />
              <span className="roami-sdk-session-title">
                {sessionState.session?.title || (zh ? '会话列表' : 'Sessions')}
              </span>
              {sessionState.sessions.length > 0 && (
                <span className="roami-sdk-count">{sessionState.sessions.length}</span>
              )}
            </button>
          )}

          {features.sessionReset && (
            <button
              type="button"
              className="roami-sdk-btn"
              disabled={sessionState.busy || !sessionState.session}
              aria-label={zh ? '清空当前会话' : 'Reset session'}
              title={zh ? '清空对话（保留工作区文件与能力）' : 'Clear conversation (keeps files & capabilities)'}
              onClick={() => void sessionState.resetSession().catch(() => {})}
            >
              <ResetIcon />
              <span className="roami-sdk-hide-compact">{zh ? '清空' : 'Clear'}</span>
            </button>
          )}

          {features.sessionHistory && (
            <button
              type="button"
              className="roami-sdk-btn roami-sdk-hide-compact"
              disabled={sessionState.busy}
              aria-label={zh ? '新建会话' : 'New session'}
              title={zh ? '新建会话' : 'New session'}
              onClick={() => void sessionState.newSession().catch(() => {})}
            >
              <PlusIcon />
            </button>
          )}

          {perms.allowWorkdirChange && (
            <button
              type="button"
              className="roami-sdk-btn roami-sdk-hide-compact"
              aria-label={zh ? '设置工作目录' : 'Configure working directory'}
              onClick={() => {
                setWorkdirDraft(sessionState.workdir)
                setOpenMenu((m) => (m === 'workdir' ? 'none' : 'workdir'))
              }}
            >
              <FolderIcon />
              <span className="roami-sdk-path">{sessionState.workdir || (zh ? '工作目录' : 'Workdir')}</span>
            </button>
          )}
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
              <button type="button" className={view === 'chat' ? 'active' : ''} onClick={() => setView('chat')}>
                {zh ? '渲染' : 'Rendered'}
              </button>
              <button type="button" className={view === 'terminal' ? 'active' : ''} onClick={() => setView('terminal')}>
                {zh ? '原生' : 'Native'}
              </button>
            </div>
          )}

          {features.skillDrawer && (
            <button
              type="button"
              className={`roami-sdk-btn ${showCaps ? 'active' : ''}`}
              aria-label={`Skills ${totalSkillCount} · MCP ${totalMcpCount}`}
              onClick={() => {
                setShowCaps((v) => {
                  const next = !v
                  if (next) setShowFiles(false)
                  return next
                })
              }}
            >
              <span className="roami-sdk-dot ok" />
              <span className="roami-sdk-hide-compact">{`Skills ${totalSkillCount} · MCP ${totalMcpCount}`}</span>
              <span className="roami-sdk-show-compact">{`${zh ? '能力' : 'Caps'} ${totalSkillCount + totalMcpCount}`}</span>
            </button>
          )}

          {features.fileExplorer && (
            <button
              type="button"
              className={`roami-sdk-btn ${showFiles ? 'active' : ''}`}
              aria-label={zh ? '切换工作区文件面板' : 'Toggle workspace files'}
              onClick={() => {
                setShowFiles((v) => {
                  const next = !v
                  if (next) setShowCaps(false)
                  return next
                })
              }}
            >
              <FolderIcon />
            </button>
          )}
        </div>
      </div>

      {/* Popover: Session List */}
      {openMenu === 'sessions' && (
        <div className="roami-sdk-popover" role="dialog" aria-label={zh ? '会话列表' : 'Sessions'}>
          <div className="roami-sdk-popover-head">
            <strong>{zh ? '会话列表' : 'Sessions'}</strong>
            <div className="roami-sdk-bar-group">
              {features.sessionReset && sessionState.session && (
                <button
                  type="button"
                  className="roami-sdk-chip"
                  onClick={() => {
                    setOpenMenu('none')
                    void sessionState.resetSession().catch(() => {})
                  }}
                >
                  {zh ? '清空当前' : 'Reset'}
                </button>
              )}
              <button
                type="button"
                className="roami-sdk-btn-primary"
                style={{ height: 24, padding: '0 8px' }}
                onClick={() => {
                  setOpenMenu('none')
                  void sessionState.newSession().catch(() => {})
                }}
              >
                <PlusIcon />
                <span>{zh ? '新建' : 'New'}</span>
              </button>
            </div>
          </div>

          <div className="roami-sdk-session-list">
            {sessionState.sessions.length === 0 ? (
              <div className="roami-sdk-empty-hint">{zh ? '暂无会话' : 'No sessions yet'}</div>
            ) : (
              sessionState.sessions.map((item) => {
                const isActive = item.sessionId === sessionState.session?.sessionId
                return (
                  <div key={item.sessionId} className={`roami-sdk-row ${isActive ? 'selected' : ''}`}>
                    <button
                      type="button"
                      className="roami-sdk-session-item"
                      onClick={() => {
                        setOpenMenu('none')
                        void sessionState.selectSession(item.sessionId).catch(() => {})
                      }}
                    >
                      <AgentBrandMark kind={item.agent} size={14} />
                      <span className="roami-sdk-session-meta">
                        <span className="roami-sdk-session-name">{item.title || item.sessionId}</span>
                        <span className="roami-sdk-session-sub">
                          {`${item.agent} · ${formatRelativeTime(item.lastActiveAt || item.createdAt, zh)}`}
                        </span>
                      </span>
                    </button>
                    <button
                      type="button"
                      className="roami-sdk-back-btn"
                      aria-label={zh ? `删除会话 ${item.title || item.sessionId}` : `Delete ${item.sessionId}`}
                      onClick={() => void sessionState.deleteSession(item.sessionId).catch(() => {})}
                    >
                      <TrashIcon />
                    </button>
                  </div>
                )
              })
            )}
          </div>
        </div>
      )}

      {/* Popover: Agent Switcher */}
      {openMenu === 'agent' && (
        <div className="roami-sdk-popover" role="menu" aria-label={zh ? '智能体列表' : 'Agents'}>
          {sessionState.agents.length === 0 ? (
            <div className="roami-sdk-empty-hint">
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
                  {item.kind === sessionState.agent ? (zh ? '当前' : 'Active') : zh ? '就绪' : 'Ready'}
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

      {/* Main Split Body: Left Conversation/Terminal Stage + Right File Pane / Capability Drawer */}
      <div className="roami-sdk-body">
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
            <SdkConversationView
              messages={sessionState.messages}
              awaitingReply={sessionState.awaitingReply}
              busy={sessionState.busy}
              agent={sessionState.agent}
              agentDisplayName={activeAgentInfo?.displayName || sessionState.agent || 'Agent'}
              model={sessionState.model}
              defaultModel={activeAgentInfo?.defaultModel}
              availableModels={activeAgentInfo?.availableModels}
              modelSwitchMode={activeAgentInfo?.modelSwitchMode}
              effort={sessionState.effort}
              sessionTitle={sessionState.session?.title}
              workdir={sessionState.workdir}
              draft={draft}
              onDraftChange={setDraft}
              onSend={handleSend}
              onInterrupt={() => void sessionState.interruptSession().catch(() => {})}
              onChangeModel={(m) => void sessionState.changeModel(m).catch(() => {})}
              onChangeEffort={(lvl) => void sessionState.changeEffort(lvl).catch(() => {})}
              onCommand={(cmd) => void sessionState.sendCommand(cmd).catch(() => {})}
              onFilePick={(f) => void handleFilePick(f)}
              onVoiceToggle={() => void handleVoiceToggle()}
              onOpenFile={features.fileExplorer ? handleOpenFileInPane : undefined}
              onSwitchToTerminal={features.terminal ? () => setView('terminal') : undefined}
              onInsertSkill={(name) => insertToken(`/${name}`)}
              enabledSkills={composerSkillChips}
              tailLines={sessionState.tailLines}
              tailRunning={sessionState.tailRunning || Boolean(sessionState.session?.nativeSession)}
              showLiveTail={showLiveTail}
              onToggleLiveTail={() => setShowLiveTail((v) => !v)}
              allowFileUpload={features.fileUpload}
              allowVoiceInput={features.voiceInput}
              allowTerminal={features.terminal && features.liveTerminalTail}
              recording={recording}
              transcribing={transcribing}
              voiceNote={voiceNote}
              zh={zh}
              messagesEndRef={messagesEndRef}
            />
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
            <div className="roami-sdk-terminal" aria-label={zh ? '智能体原生视图' : 'Agent native view'}>
              <div className="roami-sdk-term-banner">
                <span className="roami-sdk-dot warn" />
                <span>{zh ? '正在启动远程智能体会话…' : 'Starting remote agent session…'}</span>
              </div>
            </div>
          )}
        </div>

        {/* Right-Hand File Workspace (matching "对话框 + 右边的文件") */}
        {features.fileExplorer && showFiles && (
          <SdkFilePane
            files={sessionState.files}
            folders={sessionState.folders}
            allowUpload={features.folderUpload}
            onUploadDirectory={(fl) => void sessionState.uploadDirectory(fl).catch(() => {})}
            onUploadFiles={(fl) => void sessionState.uploadFiles(fl).catch(() => {})}
            onInsertMention={insertToken}
            onReadFile={sessionState.readFile}
            onClose={size !== 'wide' ? () => setShowFiles(false) : undefined}
            previewPath={previewPath}
            onClearPreview={() => setPreviewPath(null)}
            zh={zh}
          />
        )}

        {/* Right Capability Drawer (with Upload Skill Package & Import mcp.json!) */}
        {features.skillDrawer && showCaps && (
          <aside className="roami-sdk-drawer" aria-label={zh ? '能力与上传管理' : 'Capabilities'}>
            <div className="roami-sdk-pane-head">
              <span>{zh ? 'Skill 与 MCP 管理' : 'Skills & MCP'}</span>
              <button
                type="button"
                className="roami-sdk-back-btn"
                aria-label={zh ? '关闭能力面板' : 'Close capabilities'}
                onClick={() => setShowCaps(false)}
              >
                <CloseIcon />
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
                  {perms.allowUserManageSkills && (
                    <div className="roami-sdk-card">
                      <div style={{ fontWeight: 600, fontSize: 12, marginBottom: 6 }}>
                        {zh ? '上传 Skill（压缩包 / 目录 / SKILL.md）' : 'Upload Skill (.zip / .tar.gz / folder / SKILL.md)'}
                      </div>
                      <input
                        ref={skillArchiveRef}
                        type="file"
                        accept=".zip,.tar.gz,.tgz,.md"
                        style={{ display: 'none' }}
                        onChange={(e) => {
                          if (e.target.files?.length) {
                            void sessionState.uploadSkill(e.target.files).catch(() => {})
                            e.target.value = ''
                          }
                        }}
                      />
                      <input
                        ref={skillDirRef}
                        type="file"
                        multiple
                        style={{ display: 'none' }}
                        {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
                        onChange={(e) => {
                          if (e.target.files?.length) {
                            void sessionState.uploadSkill(e.target.files).catch(() => {})
                            e.target.value = ''
                          }
                        }}
                      />
                      <div className="roami-sdk-bar-group" style={{ flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className="roami-sdk-btn-primary"
                          disabled={sessionState.busy}
                          onClick={() => skillArchiveRef.current?.click()}
                        >
                          <UploadIcon />
                          <span>{zh ? '上传包 / SKILL.md' : 'Upload archive'}</span>
                        </button>
                        <button
                          type="button"
                          className="roami-sdk-btn"
                          disabled={sessionState.busy}
                          onClick={() => skillDirRef.current?.click()}
                        >
                          <FolderIcon />
                          <span>{zh ? '上传目录' : 'Upload dir'}</span>
                        </button>
                      </div>
                    </div>
                  )}

                  {sessionState.userSkills.length > 0 && (
                    <>
                      <div className="roami-sdk-section-label">{zh ? '我的 Skill 库（跨会话复用）' : 'My uploaded skills'}</div>
                      {sessionState.userSkills.map((s) => (
                        <div key={s.id} className="roami-sdk-card">
                          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 6 }}>
                            <strong style={{ fontSize: 13 }}>{s.name}</strong>
                            <div className="roami-sdk-bar-group">
                              <button
                                type="button"
                                className={`roami-sdk-badge ${s.enabledDefault ? 'ok' : ''}`}
                                onClick={() => void sessionState.toggleUserSkill(s.id, !s.enabledDefault).catch(() => {})}
                              >
                                {s.enabledDefault ? (zh ? '默认启用' : 'On') : zh ? '已停用' : 'Off'}
                              </button>
                              <button
                                type="button"
                                className="roami-sdk-back-btn"
                                aria-label={zh ? `删除 Skill ${s.name}` : `Delete skill ${s.name}`}
                                onClick={() => void sessionState.deleteUserSkill(s.id).catch(() => {})}
                              >
                                <TrashIcon />
                              </button>
                            </div>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-dim)', marginTop: 4 }}>
                            {s.description || `${s.fileCount} files`}
                          </div>
                        </div>
                      ))}
                    </>
                  )}

                  {sessionState.skills.length > 0 && (
                    <>
                      <div className="roami-sdk-section-label">{zh ? '宿主 / 会话注入' : 'Host injected'}</div>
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
                              {s.locked ? (zh ? '宿主锁定' : 'Locked') : s.enabled !== false ? (zh ? '已启用' : 'On') : zh ? '已停用' : 'Off'}
                            </button>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-dim)', marginTop: 4 }}>
                            {s.description || s.source}
                          </div>
                        </div>
                      ))}
                    </>
                  )}

                  {perms.allowUserManageSkills && (
                    <div className="roami-sdk-card">
                      <div className="roami-sdk-field">
                        <label htmlFor="roami-add-skill-name">{zh ? '在线编写内联 Skill' : 'Add inline Skill'}</label>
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
                        className="roami-sdk-btn"
                        onClick={() => {
                          if (!skillName.trim() || !skillMd.trim()) return
                          const next = { source: 'inline' as const, name: skillName.trim(), skillMd: skillMd.trim() }
                          setSkillName('')
                          setSkillMd('')
                          void sessionState.addSkill(next).catch(() => {})
                        }}
                      >
                        {zh ? '注入当前会话' : 'Inject Skill'}
                      </button>
                    </div>
                  )}
                </>
              )}

              {capTab === 'mcps' && (
                <>
                  {perms.allowUserManageMcps && (
                    <div className="roami-sdk-card">
                      <div style={{ fontWeight: 600, fontSize: 12, marginBottom: 6 }}>
                        {zh ? '上传 / 导入 mcp.json' : 'Upload / Import mcp.json'}
                      </div>
                      <input
                        ref={mcpFileRef}
                        type="file"
                        accept=".json,application/json"
                        style={{ display: 'none' }}
                        onChange={(e) => {
                          const f = e.target.files?.[0]
                          if (f) {
                            void sessionState.importMcps(f).then(summarizeMcpImport).catch(() => {})
                            e.target.value = ''
                          }
                        }}
                      />
                      <div className="roami-sdk-bar-group" style={{ marginBottom: 8 }}>
                        <button
                          type="button"
                          className="roami-sdk-btn-primary"
                          disabled={sessionState.busy}
                          onClick={() => mcpFileRef.current?.click()}
                        >
                          <UploadIcon />
                          <span>{zh ? '上传 mcp.json' : 'Upload mcp.json'}</span>
                        </button>
                      </div>
                      <div className="roami-sdk-field">
                        <textarea
                          rows={3}
                          value={mcpJsonDraft}
                          onChange={(e) => setMcpJsonDraft(e.target.value)}
                          placeholder='{"mcpServers":{"docs":{"type":"streamable_http","url":"https://..."}}}'
                        />
                      </div>
                      <button
                        type="button"
                        className="roami-sdk-btn"
                        disabled={sessionState.busy || !mcpJsonDraft.trim()}
                        onClick={() => {
                          try {
                            const parsed = JSON.parse(mcpJsonDraft)
                            setMcpJsonDraft('')
                            void sessionState.importMcps(parsed).then(summarizeMcpImport).catch(() => {})
                          } catch {
                            setMcpImportNote(zh ? 'JSON 格式无效，请检查语法' : 'Invalid JSON')
                          }
                        }}
                      >
                        {zh ? '粘贴导入 JSON' : 'Import JSON'}
                      </button>
                      {mcpImportNote && (
                        <div style={{ fontSize: 11.5, color: 'var(--accent)', marginTop: 6 }}>{mcpImportNote}</div>
                      )}
                    </div>
                  )}

                  {sessionState.userMcps.length > 0 && (
                    <>
                      <div className="roami-sdk-section-label">{zh ? '我的 MCP 库（跨会话复用）' : 'My imported MCPs'}</div>
                      {sessionState.userMcps.map((m) => (
                        <div key={m.id} className="roami-sdk-card">
                          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 6 }}>
                            <strong style={{ fontSize: 13 }}>{m.name}</strong>
                            <div className="roami-sdk-bar-group">
                              <button
                                type="button"
                                className={`roami-sdk-badge ${m.enabledDefault ? 'ok' : ''}`}
                                onClick={() => void sessionState.toggleUserMcp(m.id, !m.enabledDefault).catch(() => {})}
                              >
                                {m.enabledDefault ? (zh ? '默认启用' : 'On') : zh ? '已停用' : 'Off'}
                              </button>
                              <button
                                type="button"
                                className="roami-sdk-back-btn"
                                aria-label={zh ? `删除 MCP ${m.name}` : `Delete MCP ${m.name}`}
                                onClick={() => void sessionState.deleteUserMcp(m.id).catch(() => {})}
                              >
                                <TrashIcon />
                              </button>
                            </div>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-dim)', marginTop: 4 }}>
                            {m.transport} · {m.url || m.templateId}
                          </div>
                        </div>
                      ))}
                    </>
                  )}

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
                          {m.locked ? (zh ? '宿主锁定' : 'Locked') : m.enabled !== false ? (zh ? '已启用' : 'On') : zh ? '已停用' : 'Off'}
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
                        <label htmlFor="roami-add-mcp-name">{zh ? '快速添加远程 MCP' : 'Attach remote MCP'}</label>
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
                        className="roami-sdk-btn"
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
