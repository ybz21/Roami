import { usePageEffect } from '../../page-activity'
import { useCallback, useEffect, useRef, useState } from 'react'
import { api, openEventStream } from '../../api'
import { pollWhileVisible } from '../../visible-poll'
import { agentDataKey, invalidateAgentData, loadAgentData } from '../agent/workspace/agent-data-cache'
import { agentEvents } from '../agent/workspace/agent-protocol'
import { nodeApi } from '../cluster/node-url'
import type { SwarmPulse } from './swarm-pulse'
import type { SwarmPost, SwarmSnapshot } from './swarm-protocol'

type SwarmSnapshotState = { scope: string; data: SwarmSnapshot | null; error: boolean; missing: boolean }
const emptySnapshot = (scope: string): SwarmSnapshotState => ({ scope, data: null, error: false, missing: false })

type SnapshotDelta = {
  fields: Partial<SwarmSnapshot>
  items: Record<string, Record<string, unknown>>
  removed?: string[]
}
function applyDelta(snapshot: SwarmSnapshot, delta: SnapshotDelta): SwarmSnapshot {
  const fields: Record<string, unknown> = { ...snapshot, ...delta.fields }
  for (const key of delta.removed ?? []) delete fields[key]
  for (const [key, updates] of Object.entries(delta.items)) {
    const existing = fields[key]
    if (!Array.isArray(existing)) throw new Error('SWARM_EVENT_ITEM_MISMATCH')
    const items = [...existing]
    for (const [position, item] of Object.entries(updates)) {
      const index = Number(position)
      if (!Number.isInteger(index) || index < 0 || index >= items.length) throw new Error('SWARM_EVENT_ITEM_MISMATCH')
      items[index] = item
    }
    fields[key] = items
  }
  return fields as SwarmSnapshot
}

const inflight = new Map<string, Promise<SwarmSnapshot>>()
function load(path: string) {
  const key = nodeApi(path)
  let request = inflight.get(key)
  if (!request) {
    request = api('GET', path).then(r => r.data as SwarmSnapshot).finally(() => inflight.delete(key))
    inflight.set(key, request)
  }
  return request
}
export function useSwarmSnapshot(id: string, includePulse = false) {
  const path = `/agent/swarms/${encodeURIComponent(id)}`, scope = nodeApi(path)
  const [snapshot, setSnapshot] = useState(() => emptySnapshot(scope))
  // Children must never commit an old node's data before passive cleanup.
  const { data, error, missing } = snapshot.scope === scope ? snapshot : emptySnapshot(scope)
  const update = useCallback((patch: Partial<Omit<SwarmSnapshotState, 'scope'>>) => {
    setSnapshot(previous => ({ ...(previous.scope === scope ? previous : emptySnapshot(scope)), ...patch }))
  }, [scope])
  const dataRef = useRef(data), mounted = useRef(false)
  const currentScope = useRef(scope); currentScope.current = scope
  dataRef.current = data
  useEffect(() => { setSnapshot(emptySnapshot(scope)); dataRef.current = null }, [scope])
  const refresh = useCallback(async () => {
    if (!/^sw-[a-f0-9]{32}$/.test(id)) { update({ missing: true }); return }
    try { const next = await load(path); if (mounted.current && currentScope.current === scope) { update({ data: next, error: false, missing: false }) } }
    catch (cause) { if (mounted.current && currentScope.current === scope) { const absent = (cause as { status?: number }).status === 404; update({ missing: absent, error: !absent, ...(absent ? { data: null } : {}) }); if (absent) dataRef.current = null } }
  }, [scope, id, path])
  usePageEffect(() => {
    mounted.current = true
    if (!/^sw-[a-f0-9]{32}$/.test(id)) { update({ missing: true }); return () => { mounted.current = false } }
    let stopped = false, abort: AbortController | null = null, timer: ReturnType<typeof setTimeout> | undefined, failures = 0
    const connect = async () => {
      if (stopped || document.hidden) return
      clearTimeout(timer)
      abort?.abort()
      const currentAbort = new AbortController(); abort = currentAbort
      const current = () => !stopped && !document.hidden && !currentAbort.signal.aborted && currentScope.current === scope
      try {
        // A retained snapshot resumes from its sequence instead of refetching and flashing the studio.
        let after = dataRef.current?.sequence
        if (after === undefined) {
          const next = await load(path)
          if (!current()) return
          update({ data: next, error: false, missing: false }); dataRef.current = next; failures = 0
          after = next.sequence
        }
        const response = await openEventStream(`${path}/events?after=${after}&format=delta`, currentAbort.signal)
        if (!current()) return
        let streamed: SwarmSnapshot | null = null
        let pages: { id: number; base: number | null; chunks: string[] } | null = null
        for await (const event of agentEvents(response)) {
          if (!current()) return
          let base: number | null = null
          let payload: unknown
          if (event.kind === 'swarm.snapshot.page') {
            const { page, chunk, final } = event.payload
            base = event.payload.base
            if (page === 0) pages = { id: event.id, base, chunks: [] }
            if (!pages || pages.id !== event.id || pages.base !== base || page !== pages.chunks.length) throw new Error('SWARM_EVENT_PAGE_MISMATCH')
            pages.chunks.push(chunk)
            if (!final) continue
            payload = JSON.parse(pages.chunks.join(''))
            pages = null
          } else if (event.kind === 'swarm.delta') {
            base = event.payload.base
            payload = event.payload.patch
          } else if (event.kind === 'swarm.snapshot') {
            payload = event.payload
          } else if (event.kind === 'swarm.post' || event.kind === 'swarm.message' || event.kind === 'swarm.post.created') {
            const incoming = (event.payload?.post ?? event.payload) as SwarmPost | undefined
            const currentSnapshot = streamed ?? dataRef.current
            if (!incoming || typeof incoming.id !== 'number' || !currentSnapshot || currentSnapshot.id !== id) continue
            const exists = currentSnapshot.posts.some(item => item.id === incoming.id)
            const nextPosts = exists
              ? currentSnapshot.posts.map(item => item.id === incoming.id ? { ...item, ...incoming } : item)
              : [...currentSnapshot.posts, incoming].sort((a, b) => a.id - b.id)
            const nextSeq = typeof event.id === 'number' && event.id > currentSnapshot.sequence ? event.id : currentSnapshot.sequence
            const nextSnapshot: SwarmSnapshot = { ...currentSnapshot, sequence: nextSeq, posts: nextPosts }
            streamed = nextSnapshot
            update({ data: nextSnapshot, error: false, missing: false })
            dataRef.current = nextSnapshot
            failures = 0
            continue
          } else {
            continue
          }
          let snapshot: SwarmSnapshot
          if (base === null) {
            snapshot = payload as SwarmSnapshot
          } else {
            if (!streamed || streamed.sequence !== base) throw new Error('SWARM_EVENT_BASE_MISMATCH')
            snapshot = applyDelta(streamed, payload as SnapshotDelta)
          }
          if (snapshot.id !== id || snapshot.sequence !== event.id) throw new Error('SWARM_EVENT_ID_MISMATCH')
          streamed = snapshot
          if (snapshot.sequence <= (dataRef.current?.sequence ?? 0)) continue
          update({ data: snapshot, error: false, missing: false }); dataRef.current = snapshot; failures = 0
        }
        throw new Error('STREAM_ENDED')
      } catch (cause) {
        if (!current()) return
        const status = (cause as { status?: number }).status
        if (status === 401) return
        if (status === 404) { update({ data: null, missing: true, error: false }); dataRef.current = null; return }
        const ended = (cause as Error).message === 'STREAM_ENDED'
        if (ended) update({ error: false })
        else { failures++; update({ error: true }) }
        timer = setTimeout(connect, ended ? 1000 : Math.min(30000, 1000 * 2 ** (failures - 1)))
      }
    }
    const visible = () => { clearTimeout(timer); if (document.hidden) abort?.abort(); else { failures = 0; void connect() } }
    document.addEventListener('visibilitychange', visible); void connect()
    return () => { stopped = true; mounted.current = false; clearTimeout(timer); abort?.abort(); document.removeEventListener('visibilitychange', visible) }
  }, [scope, id, path])
  const pulsePath = includePulse && data ? path + '/pulse' : null
  const pulse = useSwarmPulse(pulsePath, data)
  return { data, error, missing, refresh, ...pulse }
}

function useSwarmPulse(path: string | null, team: SwarmSnapshot | null) {
  const scope = path ? agentDataKey(path) : ''
  const archived = team?.archived
  const [state, setState] = useState<{ scope: string; pulse?: SwarmPulse; failed: boolean }>()
  const poll = useRef<ReturnType<typeof pollWhileVisible> | null>(null)
  const force = useRef<{ scope: string; run: () => Promise<void> } | null>(null)
  usePageEffect(() => {
    if (!path) return
    let stopped = false, generation = 0
    const read = async (signal?: AbortSignal) => {
      const request = generation
      const current = () => !stopped && !document.hidden && request === generation && agentDataKey(path) === scope
      try {
        const pulse = await loadAgentData<SwarmPulse>(path)
        if (!pulse || pulse.swarmId !== team?.id) throw new Error('SWARM_PULSE_SCOPE_MISMATCH')
        if (current() && !signal?.aborted) setState(prior => prior?.scope === scope && !prior.failed && JSON.stringify(prior.pulse) === JSON.stringify(pulse) ? prior : { scope, pulse, failed: false })
      } catch (error) {
        if (current()) {
          setState(prior => ({ scope, pulse: prior?.scope === scope ? prior.pulse : undefined, failed: true }))
          throw error
        }
      }
    }
    // Keep the final snapshot available, without cadence or error retries in history.
    if (archived) {
      invalidateAgentData(scope)
      void read().catch(() => {})
      return () => { stopped = true }
    }
    const loop = pollWhileVisible(read, 15_000)
    poll.current = loop
    force.current = { scope, run: async () => {
      if (stopped || agentDataKey(path) !== scope) return
      generation++
      invalidateAgentData(scope)
      await read().catch(() => {})
    } }
    return () => { stopped = true; loop.stop(); poll.current = null; force.current = null }
  }, [path, scope, team?.id, archived])

  // Configuration and work-state deltas can change health before the next cadence read.
  const workStatus = team?.work?.map(work => work.id + ':' + work.state).join(',')
  const signature = JSON.stringify([scope, team?.revision, team?.paused, team?.workPause?.state, workStatus])
  const previous = useRef(signature)
  usePageEffect(() => {
    if (previous.current !== signature) void poll.current?.refresh()
    previous.current = signature
  }, [signature])

  const refreshPulse = useCallback(async () => {
    if (force.current?.scope === scope) await force.current.run()
  }, [scope])
  return {
    pulse: state?.scope === scope ? state.pulse : undefined,
    pulseFailed: state?.scope === scope && state.failed,
    refreshPulse,
  }
}
