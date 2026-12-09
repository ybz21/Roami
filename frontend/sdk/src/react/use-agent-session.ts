import { useCallback, useEffect, useRef, useState } from 'react'
import type {
  AgentDescriptor,
  AgentKind,
  FolderMount,
  McpServerInput,
  SessionRecord,
  SkillInput,
  WorkspaceFileInfo,
  WorkspaceInput,
} from '../client'
import { useRoamiContext } from './provider'

export interface ChatTimelineItem {
  id: string
  role: 'user' | 'assistant' | 'system'
  agent?: AgentKind
  text: string
  timestamp: string
}

export interface UseAgentSessionOptions {
  defaultAgent?: AgentKind
  allowedAgents?: AgentKind[]
  defaultModel?: Partial<Record<string, string>>
  workspace?: WorkspaceInput
  folders?: FolderMount[]
  skills?: SkillInput[]
  mcps?: McpServerInput[]
  autoConnect?: boolean
  onAgentChange?: (event: { from?: AgentKind; to: AgentKind; sessionId: string; strategy: 'init' | 'clean' | 'handoff' }) => void
  onWorkspaceChange?: (workdir: string, workspaceId: string) => void
  onError?: (err: Error) => void
}

const FALLBACK_AGENTS: AgentDescriptor[] = [
  { kind: 'claude', displayName: 'Claude Code', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CLAUDE_CONFIG_DIR + --mcp-config' },
  { kind: 'codex', displayName: 'Codex', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'CODEX_HOME + config.toml' },
  { kind: 'opencode', displayName: 'OpenCode', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'XDG_CONFIG_HOME + OPENCODE_CONFIG' },
  { kind: 'pi', displayName: 'Pi', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'PI_CODING_AGENT_DIR' },
  { kind: 'antigravity', displayName: 'Antigravity', interactive: true, models: true, renderedChat: true, hotReloadable: false, overlayMode: 'ANTIGRAVITY_SKILLS_DIR' },
  { kind: 'roami', displayName: 'Roami', interactive: true, models: true, renderedChat: true, hotReloadable: true, overlayMode: 'agent-runtime hot reload' },
]

export function useAgentSession(opts: UseAgentSessionOptions) {
  const { client, endpoint } = useRoamiContext()
  const [agents, setAgents] = useState<AgentDescriptor[]>(() =>
    opts.allowedAgents?.length
      ? FALLBACK_AGENTS.filter((a) => opts.allowedAgents!.includes(a.kind))
      : FALLBACK_AGENTS,
  )
  const [agent, setAgent] = useState<AgentKind>(opts.defaultAgent || 'claude')
  const [workspace, setWorkspaceState] = useState<WorkspaceInput>(
    opts.workspace || { mode: 'upload', files: [] },
  )
  const [folders, setFolders] = useState<FolderMount[]>(opts.folders || [])
  const [skills, setSkills] = useState<SkillInput[]>(opts.skills || [])
  const [mcps, setMcps] = useState<McpServerInput[]>(opts.mcps || [])
  const [session, setSession] = useState<SessionRecord | null>(null)
  const [files, setFiles] = useState<WorkspaceFileInfo[]>([])
  const [messages, setMessages] = useState<ChatTimelineItem[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const latestCallbacks = useRef({
    onAgentChange: opts.onAgentChange,
    onWorkspaceChange: opts.onWorkspaceChange,
    onError: opts.onError,
  })
  latestCallbacks.current = {
    onAgentChange: opts.onAgentChange,
    onWorkspaceChange: opts.onWorkspaceChange,
    onError: opts.onError,
  }

  const reportError = useCallback((err: unknown) => {
    const e = err instanceof Error ? err : new Error(String(err))
    setError(e.message)
    latestCallbacks.current.onError?.(e)
    return e
  }, [])

  // Refresh available agents whenever remote endpoint changes.
  useEffect(() => {
    const ac = new AbortController()
    client
      .listAgents(ac.signal)
      .then((rows) => {
        if (!rows.length) return
        const filtered = opts.allowedAgents?.length
          ? rows.filter((r) => opts.allowedAgents!.includes(r.kind))
          : rows
        if (filtered.length) setAgents(filtered)
      })
      .catch(() => {
        // Keep fallback catalog until authenticated/reachable.
      })
    return () => ac.abort()
  }, [client, endpoint.serverUrl, endpoint.nodeId, opts.allowedAgents])

  const startSession = useCallback(
    async (override?: {
      agent?: AgentKind
      workspace?: WorkspaceInput
      folders?: FolderMount[]
      skills?: SkillInput[]
      mcps?: McpServerInput[]
    }) => {
      const targetAgent = override?.agent || agent
      const targetWs = override?.workspace || workspace
      const targetFolders = override?.folders || folders
      const targetSkills = override?.skills || skills
      const targetMcps = override?.mcps || mcps

      setBusy(true)
      setError(null)
      try {
        const created = await client.createSession({
          agent: targetAgent,
          model: opts.defaultModel?.[targetAgent],
          workspace: targetWs,
          folders: targetFolders,
          skills: targetSkills,
          mcps: targetMcps,
        })
        setSession(created)
        setAgent(created.agent)
        setFolders(created.folders || targetFolders)
        const listing = await client.listWorkspaceFiles(created.workspaceId).catch(() => null)
        if (listing) setFiles(listing.files || [])
        latestCallbacks.current.onAgentChange?.({
          to: created.agent,
          sessionId: created.sessionId,
          strategy: 'init',
        })
        latestCallbacks.current.onWorkspaceChange?.(created.workdir, created.workspaceId)
        return created
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [agent, client, folders, mcps, opts.defaultModel, reportError, skills, workspace],
  )

  useEffect(() => {
    if (opts.autoConnect === false) return
    void startSession().catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [endpoint.serverUrl, endpoint.nodeId])

  const switchAgent = useCallback(
    async (nextAgent: AgentKind, strategy: 'clean' | 'handoff' = 'clean', handoffBrief?: string) => {
      if (!session) {
        return startSession({ agent: nextAgent })
      }
      setBusy(true)
      setError(null)
      try {
        const prevAgent = session.agent
        const res = await client.switchAgent(session.sessionId, {
          agent: nextAgent,
          model: opts.defaultModel?.[nextAgent],
          strategy,
          handoffBrief,
        })
        setSession(res.session)
        setAgent(res.session.agent)
        setMessages((prev) =>
          strategy === 'clean'
            ? [
                {
                  id: `sys_${Date.now()}`,
                  role: 'system',
                  text: `Switched to ${res.session.agent} in ${res.session.workdir} (clean session).`,
                  timestamp: new Date().toISOString(),
                },
              ]
            : [
                ...prev,
                {
                  id: `sys_${Date.now()}`,
                  role: 'system',
                  text: `Switched from ${prevAgent} to ${res.session.agent} with handoff brief.`,
                  timestamp: new Date().toISOString(),
                },
              ],
        )
        latestCallbacks.current.onAgentChange?.({
          from: prevAgent,
          to: res.session.agent,
          sessionId: res.session.sessionId,
          strategy,
        })
        return res.session
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, opts.defaultModel, reportError, session, startSession],
  )

  const setWorkdir = useCallback(
    async (nextWorkspace: WorkspaceInput) => {
      setWorkspaceState(nextWorkspace)
      return startSession({ workspace: nextWorkspace })
    },
    [startSession],
  )

  const uploadDirectory = useCallback(
    async (fileList: FileList | File[]) => {
      setBusy(true)
      setError(null)
      try {
        let active = session
        if (!active) {
          active = await startSession({ workspace: { mode: 'upload', files: [] } })
        }
        const res = await client.uploadDirectoryFiles(active.workspaceId, fileList)
        setFiles(res.files)
        return res
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, reportError, session, startSession],
  )

  const mountFolder = useCallback(
    async (folder: FolderMount) => {
      const next = [...folders, folder]
      setFolders(next)
      if (session) {
        await startSession({ folders: next })
      }
    },
    [folders, session, startSession],
  )

  const syncOverlay = useCallback(
    async (nextSkills: SkillInput[], nextMcps: McpServerInput[]) => {
      setSkills(nextSkills)
      setMcps(nextMcps)
      if (!session) return null
      setBusy(true)
      setError(null)
      try {
        const res = await client.updateOverlay(session.sessionId, {
          skills: nextSkills,
          mcps: nextMcps,
        })
        setSession(res.session)
        return res
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, reportError, session],
  )

  const toggleSkill = useCallback(
    async (name: string) => {
      const next = skills.map((s) =>
        s.name === name && !s.locked ? { ...s, enabled: s.enabled === false ? true : false } : s,
      )
      return syncOverlay(next, mcps)
    },
    [mcps, skills, syncOverlay],
  )

  const addSkill = useCallback(
    async (skill: SkillInput) => {
      return syncOverlay([...skills, { ...skill, enabled: skill.enabled ?? true }], mcps)
    },
    [mcps, skills, syncOverlay],
  )

  const toggleMcp = useCallback(
    async (name: string) => {
      const next = mcps.map((m) =>
        m.name === name && !m.locked ? { ...m, enabled: m.enabled === false ? true : false } : m,
      )
      return syncOverlay(skills, next)
    },
    [mcps, skills, syncOverlay],
  )

  const addMcp = useCallback(
    async (mcp: McpServerInput) => {
      return syncOverlay(skills, [...mcps, { ...mcp, enabled: mcp.enabled ?? true }])
    },
    [mcps, skills, syncOverlay],
  )

  const send = useCallback(
    async (text: string) => {
      const trimmed = text.trim()
      if (!trimmed) return
      let active = session
      if (!active) {
        active = await startSession()
      }
      setMessages((prev) => [
        ...prev,
        { id: `u_${Date.now()}`, role: 'user', text: trimmed, timestamp: new Date().toISOString() },
      ])
      setBusy(true)
      setError(null)
      try {
        const receipt = await client.sendMessage(active.sessionId, trimmed)
        setMessages((prev) => [
          ...prev,
          {
            id: `a_${Date.now()}`,
            role: 'assistant',
            agent: active!.agent,
            text: receipt.delivered
              ? `[${active!.agent}] Dispatched to remote Roami session ${active!.sessionId} (workdir: ${active!.workdir}).`
              : `[${active!.agent}] Accepted by remote Roami SDK endpoint (${active!.sessionId}). Switch to Terminal view for live PTY output.`,
            timestamp: new Date().toISOString(),
          },
        ])
        return receipt
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, reportError, session, startSession],
  )

  return {
    agents,
    agent,
    session,
    workspace,
    workdir: session?.workdir || (workspace.mode === 'path' ? workspace.path : ''),
    files,
    folders,
    skills,
    mcps,
    messages,
    busy,
    error,
    clearError: () => setError(null),
    startSession,
    switchAgent,
    setWorkdir,
    uploadDirectory,
    mountFolder,
    toggleSkill,
    addSkill,
    toggleMcp,
    addMcp,
    send,
  }
}
