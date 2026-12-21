import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { usePageEffect } from '../../page-activity'
import { nodeApi } from '../cluster/node-url'
import {
  addSwarmV2Member,
  controlSwarmV2MemberSession,
  createSwarmV2Cron,
  createSwarmV2Task,
  deleteSwarmV2Cron,
  getSwarmV2Snapshot,
  listSwarmV2Messages,
  normalizeSwarmV2Artifact,
  normalizeSwarmV2Cron,
  normalizeSwarmV2Member,
  normalizeSwarmV2Message,
  normalizeSwarmV2Snapshot,
  normalizeSwarmV2Summary,
  normalizeSwarmV2Task,
  removeSwarmV2Member,
  sendSwarmV2Message,
  subscribeSwarmV2Events,
  updateSwarmV2,
  updateSwarmV2Cron,
  updateSwarmV2Member,
  updateSwarmV2Task,
  type AddSwarmV2MemberRequest,
  type CreateSwarmV2CronRequest,
  type CreateSwarmV2TaskRequest,
  type SendSwarmV2MessageRequest,
  type SwarmV2Cron,
  type SwarmV2Event,
  type SwarmV2Member,
  type SwarmV2Message,
  type SwarmV2SessionAction,
  type SwarmV2Snapshot,
  type SwarmV2Task,
  type UpdateSwarmV2CronRequest,
  type UpdateSwarmV2MemberRequest,
  type UpdateSwarmV2Request,
  type UpdateSwarmV2TaskRequest,
} from './swarm-v2-api'

const INITIAL_MESSAGE_LIMIT = 50
const BACKOFF_BASE_MS = 1_000
const BACKOFF_MAX_MS = 30_000

const inflightSnapshots = new Map<string, Promise<SwarmV2Snapshot>>()

function fetchSnapshotShared(scope: string, swarmId: string): Promise<SwarmV2Snapshot> {
  let req = inflightSnapshots.get(scope)
  if (!req) {
    req = getSwarmV2Snapshot(swarmId).then(async snapshot => {
      if (snapshot.messagesLoaded) return snapshot
      try {
        const page = await listSwarmV2Messages(swarmId, { limit: INITIAL_MESSAGE_LIMIT })
        return { ...snapshot, messages: page.messages, messagesLoaded: true }
      } catch {
        return snapshot
      }
    }).finally(() => {
      inflightSnapshots.delete(scope)
    })
    inflightSnapshots.set(scope, req)
  }
  return req
}

function shallowEqualRecord(a: Record<string, unknown>, b: Record<string, unknown>): boolean {
  const keysA = Object.keys(a)
  const keysB = Object.keys(b)
  if (keysA.length !== keysB.length) return false
  for (const key of keysA) {
    const va = a[key]
    const vb = b[key]
    if (va === vb) continue
    if (Array.isArray(va) && Array.isArray(vb)) {
      if (va.length !== vb.length) return false
      for (let i = 0; i < va.length; i++) {
        if (va[i] !== vb[i]) return false
      }
      continue
    }
    return false
  }
  return true
}

function upsertById<T extends { id: string | number }>(
  list: T[],
  item: T,
  sort?: (a: T, b: T) => number,
): T[] {
  const idx = list.findIndex(existing => existing.id === item.id)
  if (idx >= 0) {
    const existing = list[idx]
    if (shallowEqualRecord(existing as Record<string, unknown>, item as Record<string, unknown>)) {
      return list
    }
    const next = list.slice()
    next[idx] = item
    return sort ? next.sort(sort) : next
  }
  const next = [...list, item]
  return sort ? next.sort(sort) : next
}

function extractEntity(payload: Record<string, unknown>, key: string): Record<string, unknown> {
  const nested = payload[key]
  if (nested && typeof nested === 'object' && !Array.isArray(nested)) {
    return nested as Record<string, unknown>
  }
  return payload
}

export function applySwarmV2Event(current: SwarmV2Snapshot, event: SwarmV2Event): SwarmV2Snapshot {
  const payload = event.payload || {}
  switch (event.type) {
    case 'snapshot': {
      const next = normalizeSwarmV2Snapshot(extractEntity(payload, 'snapshot'))
      return next.messagesLoaded ? next : { ...next, messages: current.messages, messagesLoaded: current.messagesLoaded }
    }
    case 'swarm.updated': {
      const patchRaw = extractEntity(payload, 'swarm')
      const merged = normalizeSwarmV2Summary({ ...current.swarm, ...patchRaw, id: current.swarm.id })
      if (shallowEqualRecord(current.swarm as Record<string, unknown>, merged as Record<string, unknown>)) {
        return current
      }
      return { ...current, swarm: merged }
    }
    case 'message.created': {
      const msg = normalizeSwarmV2Message(extractEntity(payload, 'message'))
      if (!msg.id) return current
      const messages = upsertById(current.messages, msg, (a, b) => a.id - b.id)
      return messages === current.messages ? current : { ...current, messages, messagesLoaded: true }
    }
    case 'member.created':
    case 'member.updated': {
      const member = normalizeSwarmV2Member(extractEntity(payload, 'member'))
      if (!member.id) return current
      const members = upsertById(current.members, member)
      return members === current.members ? current : { ...current, members }
    }
    case 'member.removed':
    case 'member.deleted': {
      const memberId = String(payload.memberId ?? payload.member_id ?? payload.id ?? '')
      if (!memberId) return current
      const existing = current.members.find(item => item.id === memberId)
      if (!existing) return current
      const members = current.members.map(item =>
        item.id === memberId ? { ...item, retired: true, state: 'offline' as const, sessionId: '' } : item,
      )
      return { ...current, members }
    }
    case 'task.created':
    case 'task.updated': {
      const task = normalizeSwarmV2Task(extractEntity(payload, 'task'))
      if (!task.id) return current
      const tasks = upsertById(current.tasks, task)
      return tasks === current.tasks ? current : { ...current, tasks }
    }
    case 'task.deleted': {
      const taskId = String(payload.taskId ?? payload.task_id ?? payload.id ?? '')
      if (!taskId || !current.tasks.some(item => item.id === taskId)) return current
      return { ...current, tasks: current.tasks.filter(item => item.id !== taskId) }
    }
    case 'artifact.created':
    case 'artifact.updated': {
      const artifact = normalizeSwarmV2Artifact(extractEntity(payload, 'artifact'))
      if (!artifact.id) return current
      const artifacts = upsertById(current.artifacts, artifact, (a, b) => b.createdMs - a.createdMs)
      return artifacts === current.artifacts ? current : { ...current, artifacts }
    }
    case 'artifact.deleted': {
      const artifactId = String(payload.artifactId ?? payload.artifact_id ?? payload.id ?? '')
      if (!artifactId || !current.artifacts.some(item => item.id === artifactId)) return current
      return { ...current, artifacts: current.artifacts.filter(item => item.id !== artifactId) }
    }
    case 'cron.created':
    case 'cron.updated':
    case 'cron.fired': {
      const cronRaw = extractEntity(payload, 'cron')
      const cronId = String(cronRaw.id ?? payload.cronId ?? payload.cron_id ?? '')
      if (!cronId) return current
      const existing = current.crons.find(item => item.id === cronId)
      const cron = normalizeSwarmV2Cron(existing ? { ...existing, ...cronRaw, id: cronId } : cronRaw)
      const crons = upsertById(current.crons, cron)
      return crons === current.crons ? current : { ...current, crons }
    }
    case 'cron.deleted': {
      const cronId = String(payload.cronId ?? payload.cron_id ?? payload.id ?? '')
      if (!cronId || !current.crons.some(item => item.id === cronId)) return current
      return { ...current, crons: current.crons.filter(item => item.id !== cronId) }
    }
    default:
      return current
  }
}

type SwarmV2StoreState = {
  scope: string
  data: SwarmV2Snapshot | null
  auditMessages: SwarmV2Message[]
  auditLoaded: boolean
  auditLoading: boolean
  loading: boolean
  error: string | null
  missing: boolean
  connected: boolean
  reconnecting: boolean
  hasMoreMessages: boolean
}

function emptyState(scope: string): SwarmV2StoreState {
  return {
    scope,
    data: null,
    auditMessages: [],
    auditLoaded: false,
    auditLoading: false,
    loading: true,
    error: null,
    missing: false,
    connected: false,
    reconnecting: false,
    hasMoreMessages: false,
  }
}

export type UseSwarmV2Result = {
  data: SwarmV2Snapshot | null
  auditMessages: SwarmV2Message[]
  auditLoaded: boolean
  auditLoading: boolean
  loading: boolean
  error: string | null
  missing: boolean
  connected: boolean
  reconnecting: boolean
  hasMoreMessages: boolean
  refresh: () => Promise<void>
  loadEarlierMessages: (recipientMemberId?: string) => Promise<void>
  loadDirectMessages: (memberId: string) => Promise<void>
  loadAuditMessages: () => Promise<SwarmV2Message[]>
  toggleTeamPause: (paused?: boolean) => Promise<void>
  updateSwarm: (patch: UpdateSwarmV2Request) => Promise<void>
  addMember: (req: AddSwarmV2MemberRequest) => Promise<SwarmV2Member>
  updateMember: (memberId: string, patch: UpdateSwarmV2MemberRequest) => Promise<SwarmV2Member>
  controlMemberSession: (memberId: string, action: SwarmV2SessionAction) => Promise<SwarmV2Member>
  removeMember: (memberId: string) => Promise<void>
  createTask: (req: CreateSwarmV2TaskRequest) => Promise<SwarmV2Task>
  updateTask: (taskId: string, patch: UpdateSwarmV2TaskRequest) => Promise<SwarmV2Task>
  sendMessage: (req: SendSwarmV2MessageRequest) => Promise<SwarmV2Message>
  createCron: (req: CreateSwarmV2CronRequest) => Promise<void>
  updateCron: (cronId: string, patch: UpdateSwarmV2CronRequest) => Promise<SwarmV2Cron>
  deleteCron: (cronId: string) => Promise<void>
}

export function useSwarmV2(swarmId: string, options?: { enabled?: boolean }): UseSwarmV2Result {
  const enabled = options?.enabled !== false && Boolean(swarmId)
  const scope = swarmId ? nodeApi('/v2/swarms/' + encodeURIComponent(swarmId)) : ''
  const [state, setState] = useState<SwarmV2StoreState>(() => emptyState(scope))
  const current = state.scope === scope ? state : emptyState(scope)
  const dataRef = useRef<SwarmV2Snapshot | null>(current.data)
  dataRef.current = current.data
  const missingRef = useRef(current.missing)
  missingRef.current = current.missing
  const scopeRef = useRef(scope)
  scopeRef.current = scope
  const auditInflightRef = useRef<Promise<SwarmV2Message[]> | null>(null)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => { mountedRef.current = false }
  }, [])

  useEffect(() => {
    setState(emptyState(scope))
    dataRef.current = null
    missingRef.current = false
    auditInflightRef.current = null
  }, [scope])

  const patchState = useCallback((updater: (prev: SwarmV2StoreState) => SwarmV2StoreState) => {
    setState(prev => {
      if (scopeRef.current !== scope) return prev
      const base = prev.scope === scope ? prev : emptyState(scope)
      const next = updater(base)
      return next === base ? prev : next
    })
  }, [scope])

  const loadSnapshot = useCallback(async (): Promise<SwarmV2Snapshot | null> => {
    if (!enabled || !swarmId) return null
    try {
      const next = await fetchSnapshotShared(scope, swarmId)
      if (!mountedRef.current || scopeRef.current !== scope) return null
      const mergedMessages = mergeMessages(dataRef.current?.messages || [], next.messages)
      const snapshot: SwarmV2Snapshot = {
        ...next,
        messages: mergedMessages,
        messagesLoaded: next.messagesLoaded || Boolean(dataRef.current?.messagesLoaded),
      }
      dataRef.current = snapshot
      missingRef.current = false
      patchState(prev => ({
        ...prev,
        data: snapshot,
        loading: false,
        error: null,
        missing: false,
        hasMoreMessages: prev.hasMoreMessages || next.messages.length >= INITIAL_MESSAGE_LIMIT,
      }))
      return snapshot
    } catch (cause) {
      if (!mountedRef.current || scopeRef.current !== scope) return null
      const status = (cause as { status?: number }).status
      const isMissing = status === 404
      if (isMissing) {
        missingRef.current = true
        dataRef.current = null
      }
      const message = cause instanceof Error ? cause.message : 'REQUEST_FAILED'
      patchState(prev => ({
        ...prev,
        loading: false,
        missing: isMissing,
        error: isMissing ? null : message,
        data: isMissing ? null : prev.data,
      }))
      return dataRef.current
    }
  }, [enabled, swarmId, scope, patchState])

  const refresh = useCallback(async () => {
    await loadSnapshot()
  }, [loadSnapshot])

  usePageEffect(() => {
    if (!enabled || !swarmId) return
    let stopped = false
    let abort: AbortController | null = null
    let reconnectTimer: ReturnType<typeof setTimeout> | undefined
    let failures = 0

    const scheduleReconnect = () => {
      if (stopped || document.hidden) return
      const delay = Math.min(BACKOFF_MAX_MS, BACKOFF_BASE_MS * Math.pow(2, failures))
      failures = Math.min(failures + 1, 6)
      clearTimeout(reconnectTimer)
      reconnectTimer = setTimeout(() => { void connect() }, delay)
    }

    const connect = async () => {
      if (stopped || document.hidden) return
      clearTimeout(reconnectTimer)
      abort?.abort()
      const controller = new AbortController()
      abort = controller
      const isAlive = () => !stopped && !document.hidden && !controller.signal.aborted && scopeRef.current === scope

      try {
        const snapshot = await loadSnapshot()
        if (!isAlive()) return
        if (!snapshot) {
          // 404 stops retrying; transient errors back off.
          if (missingRef.current) return
          patchState(prev => (prev.reconnecting ? prev : { ...prev, connected: false, reconnecting: true }))
          scheduleReconnect()
          return
        }
        failures = 0
        patchState(prev => (prev.connected && !prev.reconnecting ? prev : { ...prev, connected: true, reconnecting: false }))
        for await (const event of subscribeSwarmV2Events(swarmId, controller.signal)) {
          if (!isAlive()) return
          failures = 0
          patchState(prev => {
            if (!prev.data) return prev
            const updated = applySwarmV2Event(prev.data, event)
            let nextAudit = prev.auditMessages
            if (event.type === 'message.created') {
              const incoming = normalizeSwarmV2Message(extractEntity(event.payload || {}, 'message'))
              if (incoming.id && (incoming.kind === 'direct' || incoming.kind === 'tick' || incoming.kind === 'cron')) {
                nextAudit = upsertById(prev.auditMessages, incoming, (a, b) => a.id - b.id)
              }
            }
            if (updated === prev.data && nextAudit === prev.auditMessages) {
              return prev.connected && !prev.reconnecting ? prev : { ...prev, connected: true, reconnecting: false }
            }
            dataRef.current = updated
            return { ...prev, data: updated, auditMessages: nextAudit, connected: true, reconnecting: false, error: null }
          })
        }
        if (isAlive()) {
          patchState(prev => (!prev.connected && prev.reconnecting ? prev : { ...prev, connected: false, reconnecting: true }))
          scheduleReconnect()
        }
      } catch (cause) {
        if (!isAlive()) return
        const status = (cause as { status?: number }).status
        const terminal = status === 404 || status === 401
        patchState(prev => ({
          ...prev,
          connected: false,
          reconnecting: !terminal,
          missing: status === 404 ? true : prev.missing,
        }))
        if (terminal) return
        scheduleReconnect()
      }
    }

    const onVisibilityChange = () => {
      if (document.hidden) {
        clearTimeout(reconnectTimer)
        abort?.abort()
        patchState(prev => (!prev.connected && !prev.reconnecting ? prev : { ...prev, connected: false, reconnecting: false }))
      } else {
        failures = 0
        void connect()
      }
    }

    document.addEventListener('visibilitychange', onVisibilityChange)
    void connect()

    return () => {
      stopped = true
      clearTimeout(reconnectTimer)
      abort?.abort()
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
  }, [enabled, swarmId, scope, loadSnapshot, patchState])

  const loadEarlierMessages = useCallback(async (recipientMemberId?: string) => {
    if (!swarmId) return
    const existing = dataRef.current?.messages || []
    const relevant = recipientMemberId
      ? existing.filter(msg => msg.recipientMemberId === recipientMemberId || msg.authorMemberId === recipientMemberId)
      : existing.filter(msg => !msg.recipientMemberId)
    const oldest = relevant.reduce((min, msg) => Math.min(min, msg.id), Infinity)
    const page = await listSwarmV2Messages(swarmId, {
      recipient: recipientMemberId,
      before: Number.isFinite(oldest) ? oldest : undefined,
      limit: INITIAL_MESSAGE_LIMIT,
    })
    patchState(prev => {
      if (!prev.data) return prev
      const messages = mergeMessages(prev.data.messages, page.messages)
      const next = { ...prev.data, messages, messagesLoaded: true }
      dataRef.current = next
      return {
        ...prev,
        data: next,
        hasMoreMessages: page.hasMore ?? page.messages.length >= INITIAL_MESSAGE_LIMIT,
      }
    })
  }, [swarmId, patchState])

  const loadDirectMessages = useCallback(async (memberId: string) => {
    if (!swarmId || !memberId) return
    try {
      const page = await listSwarmV2Messages(swarmId, {
        recipient: memberId,
        limit: INITIAL_MESSAGE_LIMIT,
      })
      patchState(prev => {
        if (!prev.data) return prev
        const messages = mergeMessages(prev.data.messages, page.messages)
        if (messages === prev.data.messages) return prev
        const next = { ...prev.data, messages, messagesLoaded: true }
        dataRef.current = next
        return { ...prev, data: next }
      })
    } catch {
      // Direct thread fetch failure falls back to messages already in memory.
    }
  }, [swarmId, patchState])

  const loadAuditMessages = useCallback(async (): Promise<SwarmV2Message[]> => {
    if (!swarmId) return []
    if (auditInflightRef.current) return auditInflightRef.current
    const activeScope = scope
    patchState(prev => (prev.auditLoading ? prev : { ...prev, auditLoading: true }))
    const req = listSwarmV2Messages(swarmId, {
      kind: 'direct,tick,cron',
      limit: 100,
    }).then(page => {
      if (mountedRef.current && scopeRef.current === activeScope) {
        patchState(prev => ({
          ...prev,
          auditMessages: mergeMessages(prev.auditMessages, page.messages),
          auditLoaded: true,
          auditLoading: false,
        }))
      }
      return page.messages
    }).catch(() => {
      if (mountedRef.current && scopeRef.current === activeScope) {
        // Leave auditLoaded untouched on transient failure so later attempts can retry.
        patchState(prev => ({ ...prev, auditLoading: false }))
      }
      return []
    }).finally(() => {
      if (auditInflightRef.current === req) auditInflightRef.current = null
    })
    auditInflightRef.current = req
    return req
  }, [swarmId, scope, patchState])

  const updateSwarmAction = useCallback(async (patch: UpdateSwarmV2Request) => {
    const updated = await updateSwarmV2(swarmId, patch)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, swarm: { ...prev.data.swarm, ...updated } }
      dataRef.current = next
      return { ...prev, data: next }
    })
  }, [swarmId, patchState])

  const toggleTeamPause = useCallback(async (paused?: boolean) => {
    const target = paused ?? !dataRef.current?.swarm.paused
    await updateSwarmAction({ paused: target })
  }, [updateSwarmAction])

  const addMember = useCallback(async (req: AddSwarmV2MemberRequest) => {
    const created = await addSwarmV2Member(swarmId, req)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, members: upsertById(prev.data.members, created) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return created
  }, [swarmId, patchState])

  const updateMember = useCallback(async (memberId: string, patch: UpdateSwarmV2MemberRequest) => {
    const updated = await updateSwarmV2Member(swarmId, memberId, patch)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, members: upsertById(prev.data.members, updated) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return updated
  }, [swarmId, patchState])

  const controlMemberSession = useCallback(async (memberId: string, action: SwarmV2SessionAction) => {
    const updated = await controlSwarmV2MemberSession(swarmId, memberId, action)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, members: upsertById(prev.data.members, updated) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return updated
  }, [swarmId, patchState])

  const removeMember = useCallback(async (memberId: string) => {
    await removeSwarmV2Member(swarmId, memberId)
    patchState(prev => {
      if (!prev.data) return prev
      const next = {
        ...prev.data,
        members: prev.data.members.map(item =>
          item.id === memberId ? { ...item, retired: true, state: 'offline' as const, sessionId: '' } : item,
        ),
      }
      dataRef.current = next
      return { ...prev, data: next }
    })
  }, [swarmId, patchState])

  const createTask = useCallback(async (req: CreateSwarmV2TaskRequest) => {
    const created = await createSwarmV2Task(swarmId, req)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, tasks: upsertById(prev.data.tasks, created) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return created
  }, [swarmId, patchState])

  const updateTask = useCallback(async (taskId: string, patch: UpdateSwarmV2TaskRequest) => {
    const updated = await updateSwarmV2Task(swarmId, taskId, patch)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, tasks: upsertById(prev.data.tasks, updated) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return updated
  }, [swarmId, patchState])

  const sendMessage = useCallback(async (req: SendSwarmV2MessageRequest) => {
    const created = await sendSwarmV2Message(swarmId, req)
    patchState(prev => {
      if (!prev.data) return prev
      const next = {
        ...prev.data,
        messages: upsertById(prev.data.messages, created, (a, b) => a.id - b.id),
        messagesLoaded: true,
      }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return created
  }, [swarmId, patchState])

  const createCron = useCallback(async (req: CreateSwarmV2CronRequest) => {
    const created = await createSwarmV2Cron(swarmId, req)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, crons: upsertById(prev.data.crons, created) }
      dataRef.current = next
      return { ...prev, data: next }
    })
  }, [swarmId, patchState])

  const updateCron = useCallback(async (cronId: string, patch: UpdateSwarmV2CronRequest) => {
    const updated = await updateSwarmV2Cron(swarmId, cronId, patch)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, crons: upsertById(prev.data.crons, updated) }
      dataRef.current = next
      return { ...prev, data: next }
    })
    return updated
  }, [swarmId, patchState])

  const deleteCron = useCallback(async (cronId: string) => {
    await deleteSwarmV2Cron(swarmId, cronId)
    patchState(prev => {
      if (!prev.data) return prev
      const next = { ...prev.data, crons: prev.data.crons.filter(item => item.id !== cronId) }
      dataRef.current = next
      return { ...prev, data: next }
    })
  }, [swarmId, patchState])

  return useMemo<UseSwarmV2Result>(() => ({
    data: current.data,
    auditMessages: current.auditMessages,
    auditLoaded: current.auditLoaded,
    auditLoading: current.auditLoading,
    loading: current.loading,
    error: current.error,
    missing: current.missing,
    connected: current.connected,
    reconnecting: current.reconnecting,
    hasMoreMessages: current.hasMoreMessages,
    refresh,
    loadEarlierMessages,
    loadDirectMessages,
    loadAuditMessages,
    toggleTeamPause,
    updateSwarm: updateSwarmAction,
    addMember,
    updateMember,
    controlMemberSession,
    removeMember,
    createTask,
    updateTask,
    sendMessage,
    createCron,
    updateCron,
    deleteCron,
  }), [
    current.data,
    current.auditMessages,
    current.auditLoaded,
    current.auditLoading,
    current.loading,
    current.error,
    current.missing,
    current.connected,
    current.reconnecting,
    current.hasMoreMessages,
    refresh,
    loadEarlierMessages,
    loadDirectMessages,
    loadAuditMessages,
    toggleTeamPause,
    updateSwarmAction,
    addMember,
    updateMember,
    controlMemberSession,
    removeMember,
    createTask,
    updateTask,
    sendMessage,
    createCron,
    updateCron,
    deleteCron,
  ])
}

function mergeMessages(existing: SwarmV2Message[], incoming: SwarmV2Message[]): SwarmV2Message[] {
  if (!incoming.length) return existing
  if (!existing.length) return incoming.slice().sort((a, b) => a.id - b.id)
  const map = new Map<number, SwarmV2Message>()
  for (const item of existing) map.set(item.id, item)
  let changed = false
  for (const item of incoming) {
    const prev = map.get(item.id)
    if (!prev || !shallowEqualRecord(prev as Record<string, unknown>, item as Record<string, unknown>)) {
      map.set(item.id, item)
      changed = true
    }
  }
  if (!changed) return existing
  return [...map.values()].sort((a, b) => a.id - b.id)
}
