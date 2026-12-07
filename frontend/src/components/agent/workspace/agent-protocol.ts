import { mainTaskActivities } from '../tasks/main-task-activity'

export type AgentQuestion = { prompt: string; options: { label: string; description?: string }[] }
export type AgentConversation = { id: string; title: string; active_branch_id: string; updated_ms: number }
export type AgentReplyPreview = { text: string; state: 'generating' | 'checking'; clipped: boolean }
export type AgentMessage = {
  id: string; branch_id: string; role: string; status: string; seq: number; turn_id?: string; created_ms?: number; contentTruncated?: boolean; contentOffset?: number
  // Project-specific metadata rides in named fields; the shared UI never interprets them.
  content: { replyPreview?: AgentReplyPreview; question?: AgentQuestion; text?: string; tool_call_id?: string; toolState?: string; tool_calls?: unknown[]; sessionReply?: { dispatchId: string; sessionId: string; status: string; verified: boolean }; taskStatus?: { taskId: string; state: string; errorCode?: string; reportError?: string }; attachments?: { id: string; name: string; sizeBytes: number; mimeType: string; previewState?: string }[]; [field: string]: unknown }; completedEventId?: number
}
export type AgentRoutingDecision = { version: number; policyVersion: string; action: string; executor: string; complexity: 'bounded' | 'complex'; complexityBasis: Record<string, string>; routingExplanation: string; reasonCode: string; capabilityVerification?: string }
export type AgentActivityPreview = { input: { text: string; truncated: boolean }; output: { text: string; truncated: boolean } | null }
export type AgentActivityItem = { executionStarted?: boolean; preview?: AgentActivityPreview; id: string; kind: 'tool' | 'task' | 'turn'; routingDecision?: AgentRoutingDecision; name: string; summary?: string; title?: string; anchorMessageId: string; taskId?: string; parentTaskId?: string | null; state: string; target?: string; delivered?: boolean; external?: boolean; startedMs: number; updatedMs: number; errorCode?: string | null }
export type AgentTurn = { id: string; state: string }
export type AgentSnapshot = { conversation: AgentConversation; branchId: string; messages: AgentMessage[]; turns: AgentTurn[]; activities?: AgentActivityItem[]; snapshotCursor: number; page?: { hasMore: boolean; olderCursor: string | null }; compaction?: { operationId: string; state: string; snapshotId?: string; error?: string } | null }
export type AgentEvent = { id: number; kind: string; created_ms?: number; branchId?: string; message_id?: string; turn_id?: string; payload: Record<string, any> }
export type AgentNotice = { id: number; read?: boolean | number; message_id?: string; conversation_id: string; branch_id: string; title: string; content_json?: string; summary?: string | null; notice_code?: string; notice_args?: Record<string, string>; created_ms: number }
export type AgentTask = { origin_conversation_id?: string; projectId?: string | null; nativeSession?: { id: string; conversationId: string } | null; sessionClosure?: { state: string } | null; id: string; state: string; revision: number; parent_task_id?: string | null; title?: string; executor?: string; intent_json?: string; created_ms?: number; updated_ms?: number; latestAttempt?: { runId?: string; interactionCode?: string; sessionId?: string; agentConversationId?: string | null; executorKind?: string; summary?: string | null; workspace?: { directory: string; branch?: string }; state: string } | null }

export function projectAgentEvent(view: AgentSnapshot, event: AgentEvent): { view: AgentSnapshot; reload: boolean } {
  if (event.id <= view.snapshotCursor) return { view, reload: false }
  const next = { ...view, snapshotCursor: event.id }
  const data = event.payload
  if (event.kind === 'message.deleted') {
    if (event.branchId && event.branchId !== view.branchId && data.branchId !== view.branchId) return { view: next, reload: false }
    next.messages = view.messages.filter(message => message.id !== data.messageId)
    if (view.activities) next.activities = view.activities.filter(activity => activity.anchorMessageId !== data.messageId)
    return { view: next, reload: false }
  }
  if (event.branchId && event.branchId !== view.branchId) return { view: next, reload: false }
  if (event.kind === 'message.discarded') { next.messages = view.messages.filter(message => message.id !== data.messageId); return { view: next, reload: false } }
  if ((event.kind.startsWith('tool.') || event.kind.startsWith('task.')) && data.activity) {
    const item = data.activity as AgentActivityItem
    next.activities = mainTaskActivities([...(view.activities || []).filter(existing => existing.id !== item.id), item])
      .sort((a, b) => a.startedMs - b.startedMs || a.id.localeCompare(b.id))
    return { view: next, reload: event.kind === 'task.steered' }
  }
  if (event.kind === 'turn.failed' || event.kind === 'turn.interrupted' || event.kind === 'turn.deferred') {
    const deferred = event.kind === 'turn.deferred'
    const state = deferred ? 'queued' : event.kind.slice(5)
    next.turns = view.turns.map(turn => turn.id === data.turnId ? { ...turn, state } : turn)
    if (typeof data.turnId === 'string' && !next.turns.some(turn => turn.id === data.turnId)) next.turns = [...next.turns, { id: data.turnId, state }]
    next.messages = view.messages.map(message => message.turn_id === data.turnId && message.status === 'streaming' ? { ...message, status: deferred ? 'interrupted' : event.kind.slice(5), content: { ...message.content, replyPreview: undefined } } : message.turn_id === data.turnId && message.content.replyPreview ? { ...message, content: { ...message.content, replyPreview: undefined } } : message)
    if (!deferred) {
      const messages = view.messages.filter(message => message.turn_id === data.turnId)
      const anchor = messages[messages.length - 1]
      const activity: AgentActivityItem = {
        id: 'turn:' + data.turnId, kind: 'turn', name: 'reply',
        anchorMessageId: anchor?.id || '', state: event.kind.slice(5),
        startedMs: messages[0]?.created_ms ?? event.created_ms ?? 0,
        updatedMs: event.created_ms ?? messages[0]?.created_ms ?? 0,
        errorCode: typeof data.error === 'string' ? data.error : null,
      }
      next.activities = mainTaskActivities([...(view.activities || []).filter(item => item.id !== activity.id), activity])
        .sort((a, b) => a.startedMs - b.startedMs || a.id.localeCompare(b.id))
    }
    return { view: next, reload: true }
  }
  if (event.kind === 'reply.preview') {
    const message = view.messages.find(item => item.id === data.messageId && item.turn_id === data.turnId)
    if (!message) return { view: next, reload: !data.clear }
    if (data.clear) {
      next.messages = view.messages.map(item => item.id === message.id ? { ...item, content: { ...item.content, replyPreview: undefined } } : item)
      return { view: next, reload: false }
    }
    if (!view.turns.some(turn => turn.id === data.turnId && turn.state === 'running') || view.messages.some(item => item.turn_id === data.turnId && item.role === 'assistant' && item.seq > message.seq)) return { view: next, reload: false }
    const previous = message.content.replyPreview?.text || ''
    if (!data.reset && Array.from(previous).length !== data.offset) return { view: next, reload: true }
    if (typeof data.text !== 'string' || !['generating', 'checking'].includes(data.state)) return { view: next, reload: true }
    next.messages = view.messages.map(item => item.id === message.id ? { ...item, content: { ...item.content, replyPreview: { text: (data.reset ? '' : previous) + data.text, state: data.state, clipped: data.clipped === true } } } : item)
    return { view: next, reload: false }
  }
  if (event.kind === 'message.tool_calls') {
    if (!view.messages.some(message => message.id === data.messageId)) return { view: next, reload: true }
    next.messages = view.messages.map(message => message.id === data.messageId ? { ...message, status: 'completed', content: { ...message.content, tool_calls: data.calls } } : message)
    return { view: next, reload: false }
  }
  if (event.kind === 'message.started') {
    next.messages = view.messages.map(item => item.turn_id === data.turnId && item.content.replyPreview ? { ...item, content: { ...item.content, replyPreview: undefined } } : item)
    if (!view.messages.some((m) => m.id === data.messageId)) next.messages = [...next.messages, {
      id: data.messageId, branch_id: view.branchId, role: 'assistant', status: 'streaming',
      created_ms: event.created_ms, turn_id: data.turnId, seq: Math.max(0, ...view.messages.map((m) => m.seq)) + 1, content: { text: '' },
    }]
    next.turns = [...view.turns.filter((t) => t.id !== data.turnId), { id: data.turnId, state: 'running' }]
    return { view: next, reload: false }
  }
  if (event.kind === 'message.delta') {
    const message = view.messages.find((m) => m.id === data.messageId)
    if (!message || (message.contentOffset ?? Array.from(message.content.text || '').length) !== data.offset) return { view: next, reload: true }
    next.messages = view.messages.map((m) => m.id === message.id ? { ...m, contentOffset: data.offset + Array.from(data.text as string).length, content: { ...m.content, text: m.contentTruncated ? m.content.text : (m.content.text || '') + data.text } } : m)
    return { view: next, reload: false }
  }
  if (event.kind.startsWith('context.compaction.')) next.compaction = { operationId: data.operationId, state: event.kind.split('.').pop() || '', snapshotId: data.snapshotId }
  if (event.kind === 'message.completed') {
    next.messages = view.messages.map((m) => m.id === data.messageId ? { ...m, content: { ...m.content, replyPreview: undefined, ...(data.question ? { question: data.question } : {}) }, status: 'completed', completedEventId: event.id } : data.turnId && m.turn_id === data.turnId && m.content.replyPreview ? { ...m, content: { ...m.content, replyPreview: undefined } } : m)
    next.turns = view.turns.map((t) => t.id === data.turnId ? { ...t, state: 'completed' } : t)
  }
  return { view: next, reload: true }
}

export async function* agentEvents(response: Response): AsyncGenerator<AgentEvent> {
  if (!response.body) throw new Error('EVENT_STREAM_MISSING')
  const reader = response.body.getReader(), decoder = new TextDecoder()
  let buffer = ''
  try {
    while (true) {
      const { value, done } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      let match: RegExpExecArray | null
      while ((match = /\r?\n\r?\n/.exec(buffer))) {
        if (match.index > 1_000_000) throw new Error('EVENT_FRAME_TOO_LARGE')
        const frame = buffer.slice(0, match.index)
        buffer = buffer.slice(match.index + match[0].length)
        const data = frame.split(/\r?\n/).filter((line) => line.startsWith('data:')).map((line) => line.slice(5).replace(/^ /, '')).join('\n')
        if (data) yield JSON.parse(data) as AgentEvent
      }
      if (buffer.length > 1_000_000) throw new Error('EVENT_FRAME_TOO_LARGE')
      if (done) return
    }
  } finally { await reader.cancel().catch(() => {}); reader.releaseLock() }
}
