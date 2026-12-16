export type SwarmState = 'planning' | 'queued' | 'preparing' | 'running' | 'verifying' | 'waiting_user' | 'review' | 'blocked' | 'failed' | 'succeeded' | 'done' | 'unknown' | 'cancelled' | 'interrupted' | 'cancelling'
export type SwarmWork = {
  id: string; member_name: string; executor: string; title: string; goal: string; acceptance: string; integration: number
  task_id: string | null; revision: number | null; state: SwarmState; dispatch_error: string | null
  dependencies: { upstreamId: string; revision: number; artifactId?: string }[]
  deliverables?: { kind: 'artifact' | 'external_action'; description: string; mimeType?: string }[]
  evidence?: { artifacts: { id: string; name: string; mimeType: string; sizeBytes: number; sha256: string; downloadUrl: string }[]; verification: { kind?: string; state?: string; externalAction?: string | null; receiptAvailability?: 'verified' | 'unavailable'; receipt?: { artifactId: string; target: string; state: string }; [key: string]: unknown } | null }
  attempt: { runId: string; state: string; interactionCode?: string; sessionId?: string; finishedMs?: number; summary?: string } | null
  memberId?: string
}
export type SwarmMemberChatState = 'idle' | 'working' | 'offline' | 'retired'
export type SwarmMember = {
  id: string; swarm_id: string; name: string; executor: string; dutyPreview: string; workId: string | null
  taskId: string | null; taskRevision: number | null; state: string; memoryPath: string; roundCount: number
  chatState?: SwarmMemberChatState
  model?: string | null
  modelSelection?: { state: string; model: string; commandKey?: string }
  retiredAtMs?: number | null
  intakePaused?: boolean
  provider?: { generation: number; model: string | null; sessionId: string }
  instance?: { id: string; conversationId: string; branchId: string; taskId: string | null; nativeSessionId: string | null; state: 'idle' | 'assigned' | 'closing' | 'closed' | 'unknown' } | null
}
export type SwarmPostKind = 'progress' | 'question' | 'blocker' | 'handoff' | 'reply'
export type SwarmPost = {
  id: number; author: string; text: string; taskId?: string | null; createdMs: number
  deliveryState?: 'accepted' | 'pending'
  audience?: 'member' | 'group'
  authorKind?: 'human' | 'main' | 'member'
  kind?: SwarmPostKind
  replyTo?: number | null
  recipientMemberId?: string | null
  sourceRevision?: number | null
  sourceRunId?: string | null
  mainTurn?: { id: string; conversationId: string; state: string }
}
export type SwarmPostPage = { posts: SwarmPost[]; hasMore: boolean }
export type SwarmLogo = 'initial' | 'swarm' | 'broadcast' | 'target'

export type SwarmSessionOwner =
  | { role: 'main' }
  | { role: 'member'; memberId?: string; memberName?: string }

export type SwarmDirectMessage = {
  id: number
  author: string
  authorKind: 'main' | 'member'
  authorMemberId: string | null
  recipientMemberId: string
  recipientName: string
  text: string
  createdMs: number
}
export type SwarmSnapshot = {
  logo?: SwarmLogo
  id: string; name: string; goal: string; mainConversationId: string; revision: number; sequence: number
  autoWakePaused?: boolean
  workPause?: { state: 'stopping' | 'paused' | 'blocked'; errorCode?: string } | null
  mainModelWait?: { retryAtMs: number } | null
  mainState?: string; paused: boolean; archived: boolean; state: SwarmState; target: { kind?: string; projectId?: string; directory?: string }
  scope?: { kind: 'project'; projectId: string } | { kind: 'general' | 'unbound' }
  sessionIds?: string[]
  sessionOwners?: Record<string, SwarmSessionOwner>
  currentMemberIds?: string[] | null
  currentWorkIds?: string[] | null
  teamMemory?: { available: boolean; content?: string; sha256?: string; source: string; updatedMs?: number | null; author?: string | null; errorCode?: string }
  memberProtocol?: number; members?: SwarmMember[]; retiredMembers?: SwarmMember[]
  work: SwarmWork[]; posts: SwarmPost[]
  recentDirectMessages?: SwarmDirectMessage[]
  mainMessages: { id: string; role: string; text: string; createdMs: number }[]
}
export function matchesSwarmProject(group: SwarmSnapshot, projectId: string) {
  return group.target.projectId === projectId
    && (group.target.kind === undefined || group.target.kind === 'project')
    && (group.scope === undefined || (group.scope.kind === 'project' && group.scope.projectId === projectId))
}

export type StudioNode = {
  id: string
  name: string
  executor: string
  state: string
  chatState?: SwarmMemberChatState
  activity?: string
  main?: boolean
}
export type StudioTraffic = {
  id: string
  fromId: string
  toId: string
  audience: 'member' | 'group'
  createdMs: number
}
export function swarmColumn(state: string) {
  if (state === 'succeeded' || state === 'done') return 'done'
  if (['failed', 'blocked', 'unknown', 'interrupted', 'cancelled'].includes(state)) return 'blocked'
  if (['waiting_user', 'verifying', 'review'].includes(state)) return 'review'
  if (['running', 'preparing', 'cancelling'].includes(state)) return 'doing'
  return 'backlog'
}
export function swarmStateToken(state: string) {
  if (['running', 'succeeded', 'done', 'healthy'].includes(state)) return '--ok'
  if (['waiting_user', 'waiting_model', 'blocked', 'verifying', 'review', 'waiting_approval', 'degraded'].includes(state)) return '--warn'
  if (state === 'failed' || state === 'stalled') return '--danger'
  if (['preparing', 'queued', 'planning'].includes(state)) return '--accent'
  return '--text-dim'
}
