import { usePageEffect } from '../../../page-activity'
import { useCallback, useRef, useState } from 'react'
import { api, openEventStream } from '../../../api'
import { agentCacheEpoch, agentDataKey, invalidateAgentData, loadAgentData, peekAgentData, storeAgentData } from '../workspace/agent-data-cache'
import { MODEL_SETTINGS_CHANGED } from './agent-models'
import { publishMemoryEvent } from '../memory/agent-memory-events'
import { publishTaskEvent } from '../tasks/agent-task-events'
import { agentEvents, projectAgentEvent, type AgentSnapshot, type AgentMessage } from '../workspace/agent-protocol'

export function useAgentThread(cid: string, branch = '', node: string | null = null, focus = '') {
  const path = `/agent/conversations/${encodeURIComponent(cid)}`
  const pagePath = path + '/messages?limit=50' + (branch ? '&branch=' + encodeURIComponent(branch) : '')
  const messages = pagePath + (focus ? '&anchor=' + encodeURIComponent(focus) : '')
  const scope = agentDataKey(messages)
  const cached = () => cid ? peekAgentData<AgentSnapshot>(scope) || null : null
  const [state, setState] = useState<{ scope: string; view: AgentSnapshot | null; loading: boolean; connected: boolean; failed: boolean; loadingOlder?: boolean; olderFailed?: boolean }>(() => ({ scope, view: cached(), loading: !!cid && !cached(), connected: false, failed: false }))
  const retained = useRef(state); retained.current = state
  const refreshRef = useRef<() => void>(() => {})
  const removeRef = useRef<(messageId: string) => void>(() => {})
  const olderRef = useRef<() => Promise<void>>(async () => {})
  const acceptedRef = useRef<(receipt: any, text: string, context?: AgentMessage['content']['okrContext']) => void>(() => {})
  usePageEffect(() => {
    if (scope !== agentDataKey(messages)) return
    const previous = retained.current.scope === scope ? retained.current.view : cached()
    setState({ scope, view: previous, loading: !!cid && !previous, connected: false, failed: false })
    if (!cid) { refreshRef.current = () => {}; removeRef.current = () => {}; acceptedRef.current = () => {}; return }
    const abort = new AbortController()
    const owner = agentCacheEpoch()
    let stopped = false, view: AgentSnapshot | null = previous, connected = false
    let timer: ReturnType<typeof setTimeout> | undefined, retryTimer: ReturnType<typeof setTimeout> | undefined
    let loading = false, again = false, loadingOlder = false, olderFailed = false
    let olderAbort: AbortController | undefined, streamAbort: AbortController | undefined
    let connecting = false, failures = 0, streamEpoch = 0, reconnectAfterSnapshot = false, foregroundRefresh = false
    const visibility = () => {
      if (document.hidden) {
        reconnectAfterSnapshot = false
        foregroundRefresh = false
        clearTimeout(retryTimer); retryTimer = undefined
        olderAbort?.abort(); streamAbort?.abort()
        return
      }
      foregroundRefresh = true
      invalidateAgentData(scope); schedule(true)
      clearTimeout(retryTimer); retryTimer = undefined
      streamAbort?.abort()
    }
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('pageshow', visibility)
    const publish = () => { if (!stopped && owner === agentCacheEpoch() && scope === agentDataKey(messages)) setState({ scope, view, loading: !view, connected, failed: false, loadingOlder, olderFailed }) }
    const snapshot = async (freshFor = 0) => {
      if (loading) { again = true; return }
      loading = true
      try {
        const data = { ...await loadAgentData<AgentSnapshot>(messages, freshFor) }
        if (stopped) return
        if (!view || data.snapshotCursor >= view.snapshotCursor) {
          if (view && scope === agentDataKey(messages)) for (const item of data.activities || []) {
            const previous = view.activities?.find(old => old.id === item.id)
            if (item.kind === 'task' && (!previous || previous.updatedMs !== item.updatedMs)) publishTaskEvent({ id: data.snapshotCursor, kind: 'task.snapshot', payload: { activity: item } })
          }
          if (view && data.page && view.branchId === data.branchId) {
            const boundary = view.messages.findIndex(item => item.id === data.messages[0]?.id)
            if (boundary >= 0) {
              data.messages = [...view.messages.slice(0, boundary), ...data.messages]
              const latest = new Map((data.activities || []).map(item => [item.id, item]))
              data.activities = [...(view.activities || []).filter(item => !latest.has(item.id)), ...latest.values()]
              data.page = view.page || data.page
            }
          }
          view = data; publish()
        } else again = true
      } finally {
        loading = false
        if (again && !stopped) { again = false; schedule() }
      }
    }
    const schedule = (thenConnect = false) => {
      if (thenConnect) reconnectAfterSnapshot = true
      if (timer) return
      timer = setTimeout(async () => {
        timer = undefined
        await snapshot().catch(() => {})
        if (reconnectAfterSnapshot && !stopped && !document.hidden) { reconnectAfterSnapshot = false; void connect(true) }
      }, 60)
    }
    refreshRef.current = () => { invalidateAgentData(scope); schedule() }
    removeRef.current = (messageId: string) => {
      if (!view) return
      view = {
        ...view,
        messages: view.messages.filter(item => item.id !== messageId),
        activities: view.activities?.filter(item => item.anchorMessageId !== messageId),
      }
      storeAgentData(scope, view, owner)
      publish()
    }
    acceptedRef.current = (receipt, text, context) => {
      if (receipt.kind === 'compaction' && receipt.operationId) {
        if (!view) { schedule(); return }
        // Completion can arrive over SSE before the command receipt.
        if (view.compaction?.operationId !== receipt.operationId) {
          view = { ...view, compaction: { operationId: receipt.operationId, state: receipt.state } }
          publish()
        }
        return
      }
      if (!view || !receipt.messageId || view.messages.some((m) => m.id === receipt.messageId)) { schedule(); return }
      const first = view.messages.findIndex(message => message.turn_id === receipt.turnId)
      const index = first < 0 ? view.messages.length : first
      const seq = view.messages[index]?.seq ?? Math.max(0, ...view.messages.map(message => message.seq)) + 1
      const started = view.messages[index]?.created_ms ?? view.activities?.find(activity => activity.id === 'turn:' + receipt.turnId)?.startedMs
      const accepted = { id: receipt.messageId, branch_id: view.branchId, role: 'user', status: 'completed', seq, created_ms: started ?? Date.now(), turn_id: receipt.turnId, content: { text, ...(context ? { okrContext: { version: context.version, revision: context.revision } } : {}) } }
      // SSE can settle this turn before the POST receipt reaches the client.
      view = { ...view,
        messages: [...view.messages.slice(0, index), accepted, ...view.messages.slice(index).map(message => ({ ...message, seq: message.seq + 1 }))],
        turns: view.turns.some(turn => turn.id === receipt.turnId) ? view.turns : [...view.turns, { id: receipt.turnId, state: 'queued' }],
      }
      publish()
    }
    olderRef.current = async () => {
      const before = view?.page?.olderCursor
      if (!view || !before || loadingOlder || document.hidden) return
      const controller = new AbortController(); olderAbort = controller
      const cancel = () => controller.abort()
      abort.signal.addEventListener('abort', cancel, { once: true })
      const timeout = setTimeout(cancel, 15_000)
      loadingOlder = true; olderFailed = false; publish()
      try {
        const { data } = await api('GET', pagePath + '&before=' + encodeURIComponent(before) + (!branch ? '&branch=' + encodeURIComponent(view.branchId) : ''), undefined, { signal: controller.signal })
        if (stopped || controller.signal.aborted || !view || owner !== agentCacheEpoch()) return
        const existing = new Set(view.messages.map(item => item.id))
        const activities = new Map((view.activities || []).map(item => [item.id, item]))
        view = { ...view, messages: [...data.messages.filter((item: AgentSnapshot['messages'][number]) => !existing.has(item.id)), ...view.messages],
          activities: [...(data.activities || []).filter((item: any) => !activities.has(item.id)), ...activities.values()],
          page: data.page?.olderCursor === before ? { hasMore: false, olderCursor: null } : data.page }
      } catch { if (!stopped && !abort.signal.aborted && !document.hidden) olderFailed = true }
      finally { clearTimeout(timeout); abort.signal.removeEventListener('abort', cancel); if (olderAbort === controller) olderAbort = undefined; loadingOlder = false; if (!stopped) publish() }
    }
    const connect = async (force = false) => {
      if (stopped || document.hidden || (connecting && !force)) return
      clearTimeout(retryTimer); retryTimer = undefined
      // A forced foreground reconnect replaces the current stream; never leave its controller alive.
      streamAbort?.abort()
      foregroundRefresh = false
      const epoch = ++streamEpoch
      connecting = true
      const controller = new AbortController()
      streamAbort = controller
      const cancel = () => controller.abort()
      abort.signal.addEventListener('abort', cancel, { once: true })
      let failed = false, fatal = false
      try {
        if (!view) await snapshot(5000)
        if (stopped || document.hidden || !view) return
        const response = await openEventStream(path + '/events?after=' + view.snapshotCursor + '&summaries=true', controller.signal)
        if (stopped || controller.signal.aborted) return
        connected = true; failures = 0; publish()
        void snapshot(5000).catch(() => {})
        for await (const event of agentEvents(response)) {
          if (stopped || !view) break
          if (event.id > view.snapshotCursor && scope === agentDataKey(messages)) { publishTaskEvent(event); publishMemoryEvent(event) }
          if (event.kind === 'model.changed' && event.id > view.snapshotCursor && scope === agentDataKey(messages)) window.dispatchEvent(new Event(MODEL_SETTINGS_CHANGED))
          const projected = projectAgentEvent(view, event)
          view = projected.view; publish()
          if (event.kind === 'memory.forgotten') {
            olderAbort?.abort()
            view = { ...view, messages: [], activities: [], page: undefined }
            storeAgentData(scope, view, owner); invalidateAgentData(scope); publish()
          }
          if (projected.reload) schedule()
        }
      } catch (cause) {
        if (epoch !== streamEpoch) return
        const status = (cause as { status?: number }).status
        fatal = status === 401 || status === 404 || (cause as Error)?.message === 'UNAUTHORIZED'
        failed = !fatal && !stopped && !document.hidden && !controller.signal.aborted
        if (!stopped && fatal) setState({ scope, view, loading: false, connected: false, failed: true })
      } finally {
        abort.signal.removeEventListener('abort', cancel)
        if (streamAbort === controller) streamAbort = undefined
        if (epoch !== streamEpoch) return
        connecting = false
        connected = false
        if (!stopped && !document.hidden && !fatal && !foregroundRefresh) {
          failures = failed ? failures + 1 : 0
          if (failed) setState({ scope, view, loading: false, connected: false, failed: true })
          else publish()
          // A quiet EOF is an idle server, not an error: reconnect without turning the thread red.
          retryTimer = setTimeout(() => { retryTimer = undefined; void connect() }, failed ? Math.min(30000, 1000 * 2 ** (failures - 1)) : 1000)
        }
      }
    }
    void connect()
    return () => { olderRef.current = async () => {}; if (view) storeAgentData(scope, view, owner); stopped = true; abort.abort(); olderAbort?.abort(); document.removeEventListener('visibilitychange', visibility); window.removeEventListener('pageshow', visibility); clearTimeout(timer); clearTimeout(retryTimer) }
  }, [cid, branch, node, scope, focus])
  return { ...(state.scope === scope ? state : { view: cached(), loading: !!cid && !cached(), connected: false, failed: false, loadingOlder: false, olderFailed: false }), loadOlder: useCallback(() => olderRef.current(), []), refresh: useCallback(() => refreshRef.current(), []), remove: useCallback((messageId: string) => removeRef.current(messageId), []), accepted: useCallback((receipt: any, text: string, context?: AgentMessage['content']['okrContext']) => acceptedRef.current(receipt, text, context), []) }
}
