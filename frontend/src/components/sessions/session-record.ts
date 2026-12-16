import type { AgentKind } from '../../agent-kind'

export type SessionAgent = AgentKind | 'native'
export type NativeSessionRecord = {
  nativeSessionId: string; taskId: string; title: string; taskState: string
  projectId?: string; parentNativeSessionId?: string; directory?: string; branch?: string; createdAt?: string
  lastActivity?: number; lifecycle?: string; closureError?: string
}

export const nativeSessionName = (id: string) => 'roami:' + id
export const nativeSessionId = (name: string) => name.startsWith('roami:') ? name.slice(6) : null

export function unmanagedNativeSessions(
  native: NativeSessionRecord[],
  owned: Iterable<{ nativeSessionId?: string | null }>,
): NativeSessionRecord[] {
  const managed = new Set<string>()
  for (const item of owned) {
    if (item.nativeSessionId) managed.add(item.nativeSessionId)
  }
  return managed.size ? native.filter(record => !managed.has(record.nativeSessionId)) : native
}

export function nativeSessionRecord(session: NativeSessionRecord) {
  return {
    name: nativeSessionName(session.nativeSessionId), label: session.title,
    parent: session.parentNativeSessionId ? nativeSessionName(session.parentNativeSessionId) : undefined,
    nativeSessionId: session.nativeSessionId, taskId: session.taskId, agent: 'native' as const,
    projectKey: session.projectId, cwd: session.directory || '', branch: session.branch,
    lastActivity: session.lastActivity || Date.parse(session.createdAt || '') / 1000 || 0,
    running: ['queued', 'preparing', 'running', 'verifying', 'cancelling'].includes(session.taskState),
    waiting: session.taskState === 'waiting_user', dormant: false, state: 'live' as const,
    lifecycle: session.closureError ? 'attention' as const : session.lifecycle === 'closing' ? 'closing' as const : undefined,
  }
}
