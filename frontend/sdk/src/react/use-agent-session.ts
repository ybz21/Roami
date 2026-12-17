import { useCallback, useEffect, useRef, useState } from 'react'
import type {
  AgentDescriptor,
  AgentKind,
  FolderMount,
  MCPImportResult,
  McpServerInput,
  SessionMode,
  SessionRecord,
  SkillInput,
  TranscriptBlock,
  TranscriptMessage,
  UserMCPRecord,
  UserSkillRecord,
  WorkspaceFileContent,
  WorkspaceFileInfo,
  WorkspaceInput,
} from '../client'
import { useRoamiContext } from './provider'

export interface ChatTimelineItem {
  id: string
  role: 'user' | 'assistant' | 'tool' | 'system'
  agent?: AgentKind
  text: string
  blocks?: TranscriptBlock[]
  timestamp: string
  final?: boolean
  source?: 'transcript' | 'optimistic' | 'system'
}

export interface UseAgentSessionOptions {
  defaultAgent?: AgentKind
  allowedAgents?: AgentKind[]
  defaultModel?: Partial<Record<string, string>>
  sessionMode?: SessionMode
  scopeKey?: string
  sessionId?: string
  workspace?: WorkspaceInput
  folders?: FolderMount[]
  skills?: SkillInput[]
  mcps?: McpServerInput[]
  contextEnvelope?: Record<string, unknown>
  autoConnect?: boolean
  pollTranscript?: boolean
  pollTail?: boolean
  onAgentChange?: (event: { from?: AgentKind; to: AgentKind; sessionId: string; strategy: 'init' | 'clean' | 'handoff' }) => void
  onWorkspaceChange?: (workdir: string, workspaceId: string) => void
  onSessionChange?: (session: SessionRecord) => void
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
    msg.role === 'user'
      ? 'user'
      : msg.role === 'tool'
        ? 'tool'
        : msg.role === 'system'
          ? 'system'
          : 'assistant'
  return {
    id: msg.id ? `tr_${msg.id}` : `tr_${fileKey}_${index}_${role}_${msg.ts || ''}`,
    role,
    agent: role === 'assistant' ? agent : undefined,
    text,
    blocks,
    final: msg.final,
    timestamp: msg.ts || new Date().toISOString(),
    source: 'transcript',
  }
}

function workspaceInputKey(ws?: WorkspaceInput): string {
  if (!ws) return ''
  if (ws.mode === 'path') return `path:${ws.path}:${ws.allowCreate ? '1' : '0'}`
  if (ws.mode === 'worktree') return `worktree:${ws.repoPath}:${ws.baseBranch || ''}:${ws.branch || ''}`
  return `upload:${ws.files?.length || 0}`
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
  const sessionMode: SessionMode = opts.sessionMode || 'multi'
  const effectiveScopeKey =
    sessionMode === 'bound'
      ? opts.scopeKey || 'default'
      : sessionMode === 'single'
        ? opts.scopeKey || 'single'
        : opts.scopeKey || ''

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
  const [userSkills, setUserSkills] = useState<UserSkillRecord[]>([])
  const [userMcps, setUserMcps] = useState<UserMCPRecord[]>([])
  const [sessions, setSessions] = useState<SessionRecord[]>([])
  const [session, setSession] = useState<SessionRecord | null>(null)
  const [files, setFiles] = useState<WorkspaceFileInfo[]>([])
  const [messages, setMessages] = useState<ChatTimelineItem[]>([])
  const [awaitingReply, setAwaitingReply] = useState(false)
  const [tailLines, setTailLines] = useState<string[]>([])
  const [tailRunning, setTailRunning] = useState(false)
  const [effort, setEffort] = useState<'default' | 'low' | 'medium' | 'high'>('default')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const transcriptCursorRef = useRef<{ sessionId: string; generation: number; offset: number; file: string; turnCount: number }>({
    sessionId: '',
    generation: 0,
    offset: 0,
    file: '',
    turnCount: 0,
  })
  const transcriptInFlightRef = useRef(false)
  const activeWorkspaceIdRef = useRef('')
  const activeWorkdirRef = useRef(opts.workspace?.mode === 'path' ? opts.workspace.path : '')
  const prevOptsWorkspaceKeyRef = useRef(workspaceInputKey(opts.workspace))

  const latestCallbacks = useRef({
    onAgentChange: opts.onAgentChange,
    onWorkspaceChange: opts.onWorkspaceChange,
    onSessionChange: opts.onSessionChange,
    onError: opts.onError,
  })
  latestCallbacks.current = {
    onAgentChange: opts.onAgentChange,
    onWorkspaceChange: opts.onWorkspaceChange,
    onSessionChange: opts.onSessionChange,
    onError: opts.onError,
  }

  // Sync workspace state only when the host explicitly changes opts.workspace by value.
  const optsWorkspaceKey = workspaceInputKey(opts.workspace)
  useEffect(() => {
    if (optsWorkspaceKey === prevOptsWorkspaceKeyRef.current) return
    prevOptsWorkspaceKeyRef.current = optsWorkspaceKey
    activeWorkspaceIdRef.current = ''
    if (opts.workspace) {
      setWorkspaceState(opts.workspace)
      activeWorkdirRef.current = opts.workspace.mode === 'path' ? opts.workspace.path : ''
    }
  }, [opts.workspace, optsWorkspaceKey])

  const syncWorkspaceFromRecord = useCallback((rec: SessionRecord, workspaceMode?: string) => {
    if (rec.workspaceId) activeWorkspaceIdRef.current = rec.workspaceId
    if (rec.workdir) activeWorkdirRef.current = rec.workdir
    if (workspaceMode === 'path' && rec.workdir) {
      setWorkspaceState({ mode: 'path', path: rec.workdir })
      return
    }
    if (workspaceMode === 'upload' || workspaceMode === 'managed') {
      setWorkspaceState((prev) => (prev.mode === 'upload' ? prev : { mode: 'upload', files: [] }))
      return
    }
    if (rec.workdir) {
      setWorkspaceState((prev) => (prev.mode === 'path' ? { ...prev, path: rec.workdir } : prev))
    }
  }, [])

  const reportError = useCallback((err: unknown) => {
    const e = err instanceof Error ? err : new Error(String(err))
    setError(e.message)
    latestCallbacks.current.onError?.(e)
    return e
  }, [])

  const activateSession = useCallback(
    async (rec: SessionRecord, strategy: 'init' | 'clean' | 'handoff' = 'init', prevAgent?: AgentKind) => {
      const prevWorkspaceId = activeWorkspaceIdRef.current
      transcriptCursorRef.current = {
        sessionId: rec.sessionId,
        generation: rec.generation || 1,
        offset: 0,
        file: '',
        turnCount: 0,
      }
      setMessages([])
      setAwaitingReply(false)
      setTailLines([])
      setSession(rec)
      setAgent(rec.agent)
      syncWorkspaceFromRecord(rec)
      if (rec.folders?.length) setFolders(rec.folders)
      if (rec.skills?.length) setSkills(rec.skills)
      if (rec.mcps?.length) setMcps(rec.mcps)
      setSessions((prev) => {
        const rest = prev.filter((item) => item.sessionId !== rec.sessionId)
        return [rec, ...rest]
      })
      const listing = rec.workspaceId
        ? await client.listWorkspaceFiles(rec.workspaceId).catch(() => null)
        : null
      if (listing) {
        setFiles(listing.files || [])
        if (listing.workspace?.mode) {
          syncWorkspaceFromRecord(
            listing.workspace.workdir && !rec.workdir ? { ...rec, workdir: listing.workspace.workdir } : rec,
            listing.workspace.mode,
          )
        }
      } else if (prevWorkspaceId && prevWorkspaceId !== rec.workspaceId) {
        setFiles([])
      }
      latestCallbacks.current.onSessionChange?.(rec)
      latestCallbacks.current.onAgentChange?.({
        from: prevAgent,
        to: rec.agent,
        sessionId: rec.sessionId,
        strategy,
      })
      latestCallbacks.current.onWorkspaceChange?.(rec.workdir, rec.workspaceId)
      return rec
    },
    [client, syncWorkspaceFromRecord],
  )

  const refreshSessions = useCallback(async () => {
    try {
      const list = await client.listSessions(
        sessionMode === 'bound' && effectiveScopeKey ? { scopeKey: effectiveScopeKey } : undefined,
      )
      setSessions(list)
      return list
    } catch {
      return []
    }
  }, [client, effectiveScopeKey, sessionMode])

  const refreshLibrary = useCallback(async () => {
    const [sk, mc] = await Promise.all([
      client.listUserSkills().catch(() => null),
      client.listUserMCPs().catch(() => null),
    ])
    if (sk) setUserSkills(sk)
    if (mc) setUserMcps(mc)
  }, [client])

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
    void refreshLibrary()
    return () => ac.abort()
  }, [client, endpoint.serverUrl, endpoint.nodeId, opts.allowedAgents, refreshLibrary])

  const buildSessionPayload = useCallback(
    (override?: {
      agent?: AgentKind
      workspace?: WorkspaceInput
      workspaceId?: string
      folders?: FolderMount[]
      skills?: SkillInput[]
      mcps?: McpServerInput[]
      scopeKey?: string
      title?: string
    }) => {
      const targetAgent = override?.agent || agent
      const explicitWorkspace = Boolean(override?.workspace)
      const explicitFolders = Boolean(override?.folders)
      const inheritedWorkspaceId =
        override?.workspaceId ??
        (!explicitWorkspace && !explicitFolders && (override?.scopeKey === undefined || override.scopeKey === effectiveScopeKey)
          ? activeWorkspaceIdRef.current || undefined
          : undefined)
      const resolvedWorkspace =
        override?.workspace ||
        (workspace.mode === 'path' && activeWorkdirRef.current && workspace.path !== activeWorkdirRef.current
          ? { ...workspace, path: activeWorkdirRef.current }
          : workspace)
      return {
        ...(targetAgent ? { agent: targetAgent } : {}),
        model: targetAgent ? opts.defaultModel?.[targetAgent] : undefined,
        scopeKey: override?.scopeKey ?? effectiveScopeKey,
        title: override?.title,
        ...(inheritedWorkspaceId ? { workspaceId: inheritedWorkspaceId } : {}),
        workspace: resolvedWorkspace,
        folders: override?.folders || folders,
        skills: override?.skills || skills,
        mcps: override?.mcps || mcps,
        contextEnvelope: opts.contextEnvelope,
      }
    },
    [agent, effectiveScopeKey, folders, mcps, opts.contextEnvelope, opts.defaultModel, skills, workspace],
  )

  // Explicit new session creation (triggered by "+ 新建" or setWorkdir).
  const newSession = useCallback(
    async (override?: {
      agent?: AgentKind
      workspace?: WorkspaceInput
      folders?: FolderMount[]
      skills?: SkillInput[]
      mcps?: McpServerInput[]
      title?: string
    }) => {
      setBusy(true)
      setError(null)
      try {
        const created = await client.createSession(buildSessionPayload(override))
        await activateSession(created, 'init')
        void refreshSessions()
        return created
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [activateSession, buildSessionPayload, client, refreshSessions, reportError],
  )

  // Idempotent ensure: resumes an existing active session on mount/remount/layout-switch instead of spawning duplicates.
  const ensureOrResumeSession = useCallback(async () => {
    setBusy(true)
    setError(null)
    try {
      if (sessionMode === 'controlled') {
        if (!opts.sessionId) return null
        const loaded = await client.getSession(opts.sessionId)
        await activateSession(loaded, 'init')
        return loaded
      }

      if (opts.sessionId) {
        try {
          const loaded = await client.getSession(opts.sessionId)
          await activateSession(loaded, 'init')
          void refreshSessions()
          return loaded
        } catch {
          // Fall through to ensure
        }
      }

      try {
        const ensured = await client.ensureSession(buildSessionPayload())
        if (ensured?.session?.sessionId) {
          await activateSession(ensured.session, 'init')
          void refreshSessions()
          return ensured.session
        }
      } catch {
        // Fallback to createSession for older servers / unit test mocks that don't mock /sessions/ensure.
      }
      const created = await client.createSession(buildSessionPayload())
      await activateSession(created, 'init')
      void refreshSessions()
      return created
    } catch (err) {
      throw reportError(err)
    } finally {
      setBusy(false)
    }
  }, [activateSession, buildSessionPayload, client, opts.sessionId, refreshSessions, reportError, sessionMode])

  useEffect(() => {
    if (opts.autoConnect === false) return
    activeWorkspaceIdRef.current = ''
    activeWorkdirRef.current = opts.workspace?.mode === 'path' ? opts.workspace.path : ''
    void ensureOrResumeSession().catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [endpoint.serverUrl, endpoint.nodeId, effectiveScopeKey, opts.sessionId])

  const selectSession = useCallback(
    async (sessionId: string) => {
      if (!sessionId || session?.sessionId === sessionId) return session
      setBusy(true)
      setError(null)
      try {
        const loaded = await client.getSession(sessionId)
        return await activateSession(loaded, 'init', session?.agent)
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [activateSession, client, reportError, session],
  )

  const resetSession = useCallback(async () => {
    if (!session) return null
    setBusy(true)
    setError(null)
    try {
      const res = await client.resetSession(session.sessionId)
      const next = res?.session || session
      transcriptCursorRef.current = {
        sessionId: next.sessionId,
        generation: next.generation || (session.generation || 1) + 1,
        offset: 0,
        file: '',
        turnCount: 0,
      }
      setMessages([])
      setAwaitingReply(false)
      setTailLines([])
      setSession(next)
      setSessions((prev) => prev.map((s) => (s.sessionId === next.sessionId ? next : s)))
      return next
    } catch (err) {
      throw reportError(err)
    } finally {
      setBusy(false)
    }
  }, [client, reportError, session])

  const interruptSession = useCallback(async () => {
    if (!session) return null
    try {
      const res = await client.interruptSession(session.sessionId)
      setAwaitingReply(false)
      return res
    } catch (err) {
      throw reportError(err)
    }
  }, [client, reportError, session])

  const renameSession = useCallback(
    async (sessionId: string, title: string) => {
      const trimmed = title.trim()
      if (!trimmed) return null
      try {
        const updated = await client.patchSession(sessionId, { title: trimmed })
        if (session?.sessionId === sessionId) setSession(updated)
        setSessions((prev) => prev.map((s) => (s.sessionId === sessionId ? updated : s)))
        return updated
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, reportError, session],
  )

  const deleteSession = useCallback(
    async (sessionId: string) => {
      setBusy(true)
      setError(null)
      try {
        await client.deleteSession(sessionId)
        const remaining = sessions.filter((s) => s.sessionId !== sessionId)
        setSessions(remaining)
        if (session?.sessionId === sessionId) {
          if (remaining.length > 0) {
            await activateSession(remaining[0], 'init', session.agent)
          } else {
            activeWorkspaceIdRef.current = ''
            setSession(null)
            setMessages([])
            setFiles([])
          }
        }
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [activateSession, client, reportError, session, sessions],
  )

  const fetchTranscript = useCallback(
    async (targetSession: SessionRecord, signal?: AbortSignal) => {
      if (transcriptInFlightRef.current) return
      transcriptInFlightRef.current = true
      try {
        const cur = transcriptCursorRef.current
        const targetGen = targetSession.generation || 1
        if (cur.sessionId !== targetSession.sessionId || cur.generation !== targetGen) {
          cur.sessionId = targetSession.sessionId
          cur.generation = targetGen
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

        const fileChanged = Boolean(page.replace || (cur.file && page.file && cur.file !== page.file))
        if (fileChanged) {
          cur.turnCount = 0
        }
        if (page.file) cur.file = page.file
        if (typeof page.nextOffset === 'number' && page.nextOffset >= 0) {
          cur.offset = page.nextOffset
        }

        if (typeof page.pending === 'boolean') {
          if (page.pending) {
            setAwaitingReply(true)
          } else if (page.messages.length > 0 || cur.offset > 0) {
            setAwaitingReply(false)
          }
        }

        if (!page.messages.length) return

        const baseIdx = cur.turnCount
        const incoming: ChatTimelineItem[] = []
        for (let i = 0; i < page.messages.length; i++) {
          const item = normalizeTranscriptTurn(
            page.messages[i],
            targetSession.agent,
            baseIdx + i,
            cur.file || targetSession.sessionId,
          )
          if (item) incoming.push(item)
        }
        cur.turnCount += page.messages.length
        if (!incoming.length) return

        if (typeof page.pending !== 'boolean') {
          let sawFinalAssistant = false
          for (const item of incoming) {
            const hasToolUse = Boolean(item.blocks?.some((b) => b.kind === 'tool_use'))
            if (item.role === 'assistant' && (item.final || (!hasToolUse && item.text.trim().length > 0))) {
              sawFinalAssistant = true
            }
          }
          if (sawFinalAssistant) setAwaitingReply(false)
        }

        setMessages((prev) => {
          const base = fileChanged ? prev.filter((m) => m.source === 'system') : [...prev]
          const indexById = new Map<string, number>()
          for (let i = 0; i < base.length; i++) {
            indexById.set(base[i].id, i)
          }
          for (const item of incoming) {
            const existingIdx = indexById.get(item.id)
            if (existingIdx !== undefined) {
              // Update streaming rows in-place (e.g. MCode repeats the latest row as content/tool results arrive).
              base[existingIdx] = item
              continue
            }
            if (item.role === 'user') {
              const optIdx = base.findIndex(
                (m) => m.source === 'optimistic' && m.role === 'user' && m.text.trim() === item.text.trim(),
              )
              if (optIdx >= 0) {
                base[optIdx] = item
                indexById.set(item.id, optIdx)
                continue
              }
            }
            indexById.set(item.id, base.length)
            base.push(item)
          }
          return base
        })
      } catch {
        // Transcript file may not exist yet before the first turn is written.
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

  // Poll compact LiveTail lines when requested in rendered chat view.
  useEffect(() => {
    if (!opts.pollTail || !session || !session.nativeSession) return
    const ac = new AbortController()
    const run = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      void client
        .getSessionTail(session.sessionId, ac.signal)
        .then((res) => {
          if (ac.signal.aborted) return
          setTailLines(res.lines)
          setTailRunning(res.running)
        })
        .catch(() => {})
    }
    run()
    const timer = setInterval(run, 2500)
    return () => {
      ac.abort()
      clearInterval(timer)
    }
  }, [client, opts.pollTail, session])

  const switchAgent = useCallback(
    async (nextAgent: AgentKind, strategy: 'clean' | 'handoff' = 'clean', handoffBrief?: string) => {
      if (!session) {
        return newSession({ agent: nextAgent })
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
        const nextSession: SessionRecord = {
          ...res.session,
          workspaceId: res.session.workspaceId || session.workspaceId,
          workdir: res.session.workdir || session.workdir,
          folders: res.session.folders?.length ? res.session.folders : session.folders,
          skills: res.session.skills?.length ? res.session.skills : session.skills,
          mcps: res.session.mcps?.length ? res.session.mcps : session.mcps,
        }
        await activateSession(nextSession, strategy, prevAgent)
        void refreshSessions()
        return nextSession
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [activateSession, client, newSession, opts.defaultModel, refreshSessions, reportError, session],
  )

  const setWorkdir = useCallback(
    async (nextWorkspace: WorkspaceInput) => {
      const created = await newSession({ workspace: nextWorkspace })
      setWorkspaceState(
        nextWorkspace.mode === 'path' && created.workdir
          ? { ...nextWorkspace, path: created.workdir }
          : nextWorkspace,
      )
      return created
    },
    [newSession],
  )

  const uploadDirectory = useCallback(
    async (fileList: FileList | File[]) => {
      setBusy(true)
      setError(null)
      try {
        let active = session
        if (!active) {
          active = await newSession({ workspace: { mode: 'upload', files: [] } })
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
    [client, newSession, reportError, session],
  )

  const refreshFiles = useCallback(async () => {
    if (!session) return []
    const listing = await client.listWorkspaceFiles(session.workspaceId).catch(() => null)
    if (listing) {
      setFiles(listing.files || [])
      return listing.files || []
    }
    return files
  }, [client, files, session])

  const readFile = useCallback(
    async (path: string): Promise<WorkspaceFileContent> => {
      if (!session) throw new Error('No active session')
      return client.readWorkspaceFile(session.workspaceId, path)
    },
    [client, session],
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
        await newSession({ folders: next })
      }
    },
    [folders, newSession, session],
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

  // Per-user uploaded Skill & imported MCP library actions
  const uploadSkill = useCallback(
    async (fileList: FileList | File[]) => {
      setBusy(true)
      setError(null)
      try {
        const created = await client.uploadSkillFiles(fileList, true)
        await refreshLibrary()
        if (session) {
          await client.updateOverlay(session.sessionId, { skills, mcps }).catch(() => {})
        }
        return created
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, mcps, refreshLibrary, reportError, session, skills],
  )

  const toggleUserSkill = useCallback(
    async (id: string, enabledDefault: boolean) => {
      try {
        const updated = await client.patchUserSkill(id, enabledDefault)
        setUserSkills((prev) => prev.map((s) => (s.id === id ? updated : s)))
        if (session) {
          await client.updateOverlay(session.sessionId, { skills, mcps }).catch(() => {})
        }
        return updated
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, mcps, reportError, session, skills],
  )

  const deleteUserSkill = useCallback(
    async (id: string) => {
      try {
        await client.deleteUserSkill(id)
        setUserSkills((prev) => prev.filter((s) => s.id !== id))
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, reportError],
  )

  const importMcps = useCallback(
    async (input: File | Record<string, unknown>): Promise<MCPImportResult> => {
      setBusy(true)
      setError(null)
      try {
        const res = input instanceof File ? await client.importMCPFile(input) : await client.importMCPJSON(input)
        await refreshLibrary()
        if (session) {
          await client.updateOverlay(session.sessionId, { skills, mcps }).catch(() => {})
        }
        return res
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, mcps, refreshLibrary, reportError, session, skills],
  )

  const toggleUserMcp = useCallback(
    async (id: string, enabledDefault: boolean) => {
      try {
        const updated = await client.patchUserMCP(id, enabledDefault)
        setUserMcps((prev) => prev.map((m) => (m.id === id ? updated : m)))
        if (session) {
          await client.updateOverlay(session.sessionId, { skills, mcps }).catch(() => {})
        }
        return updated
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, mcps, reportError, session, skills],
  )

  const deleteUserMcp = useCallback(
    async (id: string) => {
      try {
        await client.deleteUserMCP(id)
        setUserMcps((prev) => prev.filter((m) => m.id !== id))
      } catch (err) {
        throw reportError(err)
      }
    },
    [client, reportError],
  )

  const send = useCallback(
    async (text: string) => {
      const trimmed = text.trim()
      if (!trimmed) return
      let active = session
      if (!active) {
        active = await ensureOrResumeSession()
      }
      if (!active) return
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
        if (receipt.title && active.title !== receipt.title) {
          const updated = { ...active, title: receipt.title }
          setSession(updated)
          setSessions((prev) => prev.map((s) => (s.sessionId === updated.sessionId ? updated : s)))
        }
        void fetchTranscript(active)
        return receipt
      } catch (err) {
        setAwaitingReply(false)
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, ensureOrResumeSession, fetchTranscript, reportError, session],
  )

  const sendCommand = useCallback(
    async (command: string) => {
      const cmd = command.trim()
      if (!cmd) return null
      setBusy(true)
      setError(null)
      try {
        const active = session ?? (await ensureOrResumeSession())
        if (!active) return null
        const receipt = await client.sendMessage(active.sessionId, cmd)
        void fetchTranscript(active)
        return receipt
      } catch (err) {
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [client, ensureOrResumeSession, fetchTranscript, reportError, session],
  )

  const activeAgentInfo = agents.find((a) => a.kind === agent)
  const activeModelSwitchMode =
    activeAgentInfo?.modelSwitchMode || (agent === 'mcode' ? 'restart' : 'slash_command')

  const changeModel = useCallback(
    async (nextModel: string) => {
      const trimmed = nextModel.trim()
      if (!trimmed) return null
      setBusy(true)
      setError(null)
      const previous = session
      try {
        const active = session ?? (await ensureOrResumeSession())
        if (!active) return null
        const optimistic: SessionRecord = { ...active, model: trimmed }
        setSession(optimistic)
        setSessions((prev) => prev.map((s) => (s.sessionId === active.sessionId ? optimistic : s)))

        if (activeModelSwitchMode === 'restart') {
          // Restart-based agents (e.g. MiniMax Code) switch models via PATCH /sessions/:id
          // relaunching with --model; never send "/model <name>" into the TUI (which triggers Add provider).
          const updated = await client.patchSession(active.sessionId, { model: trimmed })
          const merged: SessionRecord = updated?.sessionId
            ? { ...active, ...updated, model: updated.model || trimmed }
            : optimistic
          setSession(merged)
          setSessions((prev) => prev.map((s) => (s.sessionId === active.sessionId ? merged : s)))
          void fetchTranscript(merged)
          return merged
        }

        try {
          const updated = await client.patchSession(active.sessionId, { model: trimmed })
          if (updated && updated.sessionId) {
            const merged: SessionRecord = { ...active, ...updated, model: updated.model || trimmed }
            setSession(merged)
            setSessions((prev) => prev.map((s) => (s.sessionId === active.sessionId ? merged : s)))
          }
        } catch {
          // Older remote servers may ignore model in PATCH; still dispatch /model to the live CLI.
        }
        await client.sendMessage(active.sessionId, `/model ${trimmed}`)
        void fetchTranscript(optimistic)
        return optimistic
      } catch (err) {
        if (previous) {
          setSession(previous)
          setSessions((prev) => prev.map((s) => (s.sessionId === previous.sessionId ? previous : s)))
        }
        throw reportError(err)
      } finally {
        setBusy(false)
      }
    },
    [activeModelSwitchMode, client, ensureOrResumeSession, fetchTranscript, reportError, session],
  )

  const changeEffort = useCallback(
    async (nextEffort: 'default' | 'low' | 'medium' | 'high') => {
      setEffort(nextEffort)
      if (activeModelSwitchMode === 'restart') {
        return null
      }
      const cmd =
        agent === 'claude'
          ? nextEffort === 'default'
            ? '/effort medium'
            : `/effort ${nextEffort}`
          : '/model'
      return sendCommand(cmd)
    },
    [activeModelSwitchMode, agent, sendCommand],
  )

  return {
    agents,
    agentsLoaded,
    agent,
    model: session?.model || opts.defaultModel?.[agent] || activeAgentInfo?.defaultModel || '',
    effort,
    sessions,
    session,
    workspace,
    workdir: session?.workdir || (workspace.mode === 'path' ? workspace.path : ''),
    files,
    folders,
    skills,
    mcps,
    userSkills,
    userMcps,
    messages,
    awaitingReply,
    tailLines,
    tailRunning,
    busy,
    error,
    clearError: () => setError(null),
    startSession: newSession,
    newSession,
    ensureOrResumeSession,
    refreshSessions,
    selectSession,
    resetSession,
    interruptSession,
    renameSession,
    deleteSession,
    switchAgent,
    changeModel,
    changeEffort,
    sendCommand,
    setWorkdir,
    uploadDirectory,
    uploadFiles: uploadDirectory,
    refreshFiles,
    readFile,
    transcribeVoice,
    mountFolder,
    toggleSkill,
    addSkill,
    toggleMcp,
    addMcp,
    uploadSkill,
    toggleUserSkill,
    deleteUserSkill,
    importMcps,
    toggleUserMcp,
    deleteUserMcp,
    send,
  }
}
