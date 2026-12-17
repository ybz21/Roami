import { isAgentKind, type AgentKind } from '../../agent-kind'
import type { OverviewItem } from '../../session-overview'
import { taskExecutor, type TaskDetail } from '../agent/tasks/agent-task-protocol'
import type { SwarmTeamMember } from './swarm-members'
import type { SwarmSnapshot } from './swarm-protocol'

export type MemberSession = { kind: 'native'; id: string; taskId: string; projectId?: string } | { kind: AgentKind | 'terminal'; id: string; taskId?: never; projectId?: never }

const closedSession = new Set(['closing', 'closed', 'unknown'])

export function memberSessionIdentity(data: SwarmSnapshot, member: SwarmTeamMember) {
  return JSON.stringify([data.id, data.target.projectId, data.mainConversationId, member.id, member.executor, member.work?.id, member.work?.task_id, member.work?.revision, member.work?.attempt?.runId, member.registered?.instance, member.registered?.provider?.sessionId])
}

export function memberSession(data: SwarmSnapshot, member: SwarmTeamMember, detail: TaskDetail | undefined, sessions: OverviewItem[]): {
  target?: MemberSession; recoverable?: boolean
} {
  const { work, registered, executor } = member
  const { instance, provider } = registered || {}
  const project = data.target.projectId
  const attempt = detail?.attempts?.[0]
  // The attempt remains historical when the same conversation moves to a new terminal.
  const currentSession = executor === 'native' ? attempt?.sessionId : provider?.sessionId || attempt?.sessionId
  const matches = currentSession ? sessions.filter(session => session.name === currentSession) : []
  const matched = matches.length === 1 ? matches[0] : undefined
  const live = matched && !matched.dormant && !matched.exited && matched.agent === executor ? matched : undefined
  const missing = !matches.length || matched?.dormant && matched.agent === executor && !matched.lifecycle
    && (!project || !matched.projectKey || matched.projectKey === project)
  const canRecover = !data.archived && isAgentKind(executor) && !registered?.retiredAtMs && !!currentSession && !!missing
    && !closedSession.has(instance?.state || '')
  if (!work?.task_id) {
    // A registered provider can be repaired while the member has no assigned task.
    const unassigned = !registered?.taskId && !instance?.taskId && (!registered?.workId || registered.workId === work?.id)
    return { recoverable: canRecover && unassigned && !!provider?.sessionId }
  }
  if (!detail || !work.revision || work.executor !== executor || instance && (instance.state !== 'assigned' || instance.taskId !== work.task_id || !instance.conversationId || instance.conversationId === data.mainConversationId || !instance.branchId)) return {}
  const { task } = detail
  if (!task || task.id !== work.task_id || task.revision !== work.revision || taskExecutor(task) !== executor || !attempt || attempt.id !== work.attempt?.runId || attempt.revision !== task.revision || closedSession.has(detail.sessionClosure?.state || '')) return {}
  const taskMatchesProject = !project || task.projectId === project
  const legacyProject = task.projectId == null && !task.nativeSession && task.origin_conversation_id === data.mainConversationId
  if (project && live?.projectKey && live.projectKey !== project) return {}
  if (executor === 'native') {
    if (!taskMatchesProject || !instance || !task.nativeSession || instance.nativeSessionId !== task.nativeSession.id || instance.conversationId !== task.nativeSession.conversationId) return {}
    return { target: { kind: 'native', id: task.nativeSession.id, taskId: task.id, projectId: project } }
  }
  if (task.nativeSession || work.attempt?.sessionId !== attempt.sessionId) return {}
  if (attempt.state === 'failed' && attempt.result?.executionStarted === false) return {}
  if (!live) {
    return { recoverable: canRecover && (taskMatchesProject || legacyProject && !!provider?.sessionId) }
  }
  if (!taskMatchesProject && !(legacyProject && live.projectKey === project)) return {}
  return { target: { kind: isAgentKind(executor) ? executor : 'terminal', id: live.name } }
}
