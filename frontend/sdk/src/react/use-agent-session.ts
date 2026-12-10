import { useCallback, useEffect, useRef, useState } from 'react'
import type {
  AgentDescriptor,
  AgentKind,
  FolderMount,
  McpServerInput,
  SessionRecord,
  SkillInput,
  TranscriptBlock,
  TranscriptMessage,
  WorkspaceFileInfo,
  WorkspaceInput,
} from '../client'
import { useRoamiContext } from './provider'

export interface ChatTimelineItem {
  id: string
  role: 'user' | 'assistant' | 'system'
  agent?: AgentKind
  text: string
  blocks?: TranscriptBlock[]
  timestamp: string
  source?: 'transcript' | 'optimistic' | 'system'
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
  pollTranscript?: boolean
  onAgentChange?: (event: { from?: AgentKind; to: AgentKind; sessionId: string; strategy: 'init' | 'clean' | 'handoff' }) => void
  onWorkspaceChange?: (workdir: string, workspaceId: string) => void
  onError?: (err: Error) => void
}

function extractPlainText(blocks: TranscriptBlock[] | undefined): string {
  if (!Array.isArray(blocks) || blocks.length === 0) return ''
  return blocks
    .filter((b) => b.kind === 'text' && typeof b.text === 'string' && b.text.trim())
    .map((b) => b.text!.trim())
    .join('\n\n')
}

function normalizeTranscriptTurn(
  msg: TranscriptMessage,
  agent: AgentKind,
  index: number,
  fileKey: string,
): ChatTimelineItem | null {
  const blocks = Array.isArray(msg.blocks) ? msg.blocks : []
  const text = extractPlainText(blocks)
  if (!text && blocks.length === 0) return null
  const role: ChatTimelineItem['role'] =
    msg.role === 'user' ? 'user' : msg.role === 'system' ? 'system' : 'assistant'
  return {
    id: msg.id ? `tr_${msg.id}` : `tr_${fileKey}_${index}_${role}_${msg.ts || ''}`,
    role,
    agent: role === 'assistant' ? agent : undefined,
    text,
    blocks,
    timestamp: msg.ts || new Date().toISOString(),
    source: 'transcript',
  }
}

function buildSeedAgents(allowedAgents?: AgentKind[], defaultAgent?: AgentKind): AgentDescriptor[] {
  const kinds = new Set<string>()
  for (const kind of allowedAgents || []) {
    const trimmed = kind.trim()
    if (trimmed) kinds.add(trimmed)
  }
  if (defaultAgent?.trim() && (!allowedAgents?.length || kinds.has(defaultAgent.trim()))) {
    kinds.add(defaultAgent.trim())
  }
  return Array.from(kinds).map((kind) => ({
    kind,
    displayName: kind,
    interactive: true,
    models: true,
    renderedChat: true,
    hotReloadable: kind === 'roami',
  }))
}

export function useAgentSession(opts: UseAgentSessionOptions) {
  const { client, endpoint } = useRoamiContext()
  const [agents, setAgents] = useState<AgentDescriptor[]>(() =>
    buildSeedAgents(opts.allowedAgents, opts.defaultAgent),
  )
  const [agentsLoaded, setAgentsLoaded] = useState(false)
  const [agent, setAgent] = useState<AgentKind>(
    opts.defaultAgent || opts.allowedAgents?.[0] || '',
  )
  const [workspace, setWorkspaceState] = useState<WorkspaceInput>(
    opts.workspace || { mode: 'upload', files: [] },
  )
  const [folders, setFolders] = useState<FolderMount[]>(opts.folders || [])
  const [skills, setSkills] = useState<SkillInput[]>(opts.skills || [])
  const [mcps, setMcps] = useState<McpServerInput[]>(opts.mcps || [])
  const [session, setSession] = useState<SessionRecord | null>(null)
  const [files, setFiles] = useState<WorkspaceFileInfo[]>([])
  const [messages, setMessages] = useState<ChatTimelineItem[]>([])
  const [awaitingReply, setAwaitingReply] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const transcriptCursorRef = useRef<{ sessionId: string; offset: number; file: string; turnCount: number }>({
    sessionId: '',
    offset: 0,
    file: '',
    turnCount: 0,
  })
  const transcriptInFlightRef = useRef(false)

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

  // Dynamically discover available agents from the remote server registry whenever endpoint changes.
  useEffect(() => {
    const ac = new AbortController()
    setAgentsLoaded(false)
    client
      .listAgents(ac.signal)
      .then((rows) => {
        const filtered = opts.allowedAgents?.length
          ? rows.filter((r) => opts.allowedAgents!.includes(r.kind))
          : rows
        setAgents(filtered)
        setAgentsLoaded(true)
        if (filtered.length) {
          setAgent((prev) => (prev && filtered.some((r) => r.kind === prev) ? prev : filtered[0].kind))
        }
      })
      .catch(() => {
        setAgentsLoaded(true)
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
          ...(targetAgent ? { agent: targetAgent } : {}),
          model: targetAgent ? opts.defaultModel?.[targetAgent] : undefined,
          workspace: targetWs,
          folders: targetFolders,
          skills: targetSkills,
          mcps: targetMcps,
        })
        transcriptCursorRef.current = { sessionId: created.sessionId, offset: 0, file: '', turnCount: 0 }
        setMessages([])
        setAwaitingReply(false)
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

  const fetchTranscript = useCallback(
    async (targetSession: SessionRecord, signal?: AbortSignal) => {
      if (transcriptInFlightRef.current) return
      transcriptInFlightRef.current = true
      try {
        const cur = transcriptCursorRef.current
        if (cur.sessionId !== targetSession.sessionId) {
          cur.sessionId = targetSession.sessionId
          cur.offset = 0
          cur.file = ''
          cur.turnCount = 0
        }
        const page = await client.getTranscript(
          targetSession.sessionId,
          cur.offset > 0 ? { offset: cur.offset, file: cur.file } : undefined,
          signal,
        )
        if (signal?.aborted) return

        // Reset cursor if backend rotated to a new transcript file.
        const fileChanged = Boolean(cur.file && page.file && cur.file !== page.file)
        if (fileChanged) {
          cur.turnCount = 0
        }
        if (page.file) cur.file = page.file
        if (typeof page.nextOffset === 'number' && page.nextOffset >= 0) {
          cur.offset = page.nextOffset
        }

        if (!page.messages.length) return

        const baseIdx = cur.turnCount
        const incoming: ChatTimelineItem[] = []
        for (let i = 0; i < page.messages.length; i++) {
          const item = normalizeTranscriptTurn(page.messages[i], targetSession.agent, baseIdx + i, cur.file || targetSession.sessionId)
          if (item) incoming.push(item)
        }
        cur.turnCount += page.messages.length
        if (!incoming.length) return

        let sawAssistant = false
        for (const item of incoming) {
          if (item.role === 'assistant') sawAssistant = true
        }
        if (sawAssistant) setAwaitingReply(false)

        setMessages((prev) => {
          const base = fileChanged ? prev.filter((m) => m.source === 'system') : [...prev]
          const existingIds = new Set(base.map((m) => m.id))
          for (const item of incoming) {
            if (existingIds.has(item.id)) continue
            if (item.role === 'user') {
              // Replace matching optimistic user bubble with confirmed transcript turn.
              const optIdx = base.findIndex(
                (m) => m.source === 'optimistic' && m.role === 'user' && m.text.trim() === item.text.trim(),
              )
              if (optIdx >= 0) {
                base[optIdx] = item
                existingIds.add(item.id)
                continue
              }
            }
            base.push(item)
            existingIds.add(item.id)
          }
          return base
        })
      } catch {
        // Transcript file may not exist yet before the first turn is written by the agent.
      } finally {
        transcriptInFlightRef.current = false
      }
    },
    [client],
  )

  // Poll real session transcripts while Rendered chat view is active and tab is visible.
  useEffect(() => {
    if (!opts.pollTranscript || !session) return
    const ac = new AbortController()
    const run = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      void fetchTranscript(session, ac.signal)
    }
    run()
    const timer = setInterval(run, 1500)
    const onVis = () => {
      if (document.visibilityState === 'visible') run()
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVis)
    }
    return () => {
      ac.abort()
      clearInterval(timer)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVis)
      }
    }
  }, [fetchTranscript, opts.pollTranscript, session])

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
        transcriptCursorRef.current = { sessionId: res.session.sessionId, offset: 0, file: '', turnCount: 0 }
        setAwaitingReply(false)
        setSession(res.session)
        setAgent(res.session.agent)
        setMessages((prev) =>
          strategy === 'clean'
            ? [
                {
                  id: `sys_${Date.now()}`,
                  role: 'system',
                  source: 'system',
                  text: `Switched to ${res.session.agent} in ${res.session.workdir} (clean session).`,
                  timestamp: new Date().toISOString(),
                },
              ]
            : [
                ...prev,
                {
                  id: `sys_${Date.now()}`,
                  role: 'system',
                  source: 'system',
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
        const items = Array.from(fileList)
        const uploadedPaths = items.map((f) =>
          ((f as File & { webkitRelativePath?: string }).webkitRelativePath || f.name).replace(/^\/+/, ''),
        )
        const res = await client.uploadDirectoryFiles(active.workspaceId, items)
        setFiles(res.files)
        return { ...res, uploadedPaths }
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, reportError, session, startSession],
  )

  const transcribeVoice = useCallback(
    async (audio: Blob) => {
      try {
        return await client.transcribeSpeech(audio)
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, reportError],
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
        {
          id: `u_${Date.now()}_${Math.random().toString(36).slice(2, 6)}`,
          role: 'user',
          source: 'optimistic',
          text: trimmed,
          timestamp: new Date().toISOString(),
        },
      ])
      setAwaitingReply(true)
      setBusy(true)
      setError(null)
      try {
        const receipt = await client.sendMessage(active.sessionId, trimmed)
        void fetchTranscript(active)
        return receipt
      } catch (err) {
        setAwaitingReply(false)
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, fetchTranscript, reportError, session, startSession],
  )

  return {
    agents,
    agentsLoaded,
    agent,
    session,
    workspace,
    workdir: session?.workdir || (workspace.mode === 'path' ? workspace.path : ''),
    files,
    folders,
    skills,
    mcps,
    messages,
    awaitingReply,
    busy,
    error,
    clearError: () => setError(null),
    startSession,
    switchAgent,
    setWorkdir,
    uploadDirectory,
    uploadFiles: uploadDirectory,
    transcribeVoice,
    mountFolder,
    toggleSkill,
    addSkill,
    toggleMcp,
    addMcp,
    send,
  }
}
