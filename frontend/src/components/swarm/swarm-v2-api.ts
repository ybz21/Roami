import { api, openEventStream } from '../../api'

export const SWARM_V2_EXECUTORS = [
  'claude',
  'codex',
  'mcode',
  'opencode',
  'pi',
  'antigravity',
  'native',
] as const

export type SwarmV2KnownExecutor = (typeof SWARM_V2_EXECUTORS)[number]
export type SwarmV2Executor = SwarmV2KnownExecutor | (string & {})

export type SwarmV2RuntimeState = 'offline' | 'idle' | 'working' | 'switching'
export type SwarmV2SwitchMode = 'immediate' | 'after_turn'
export type SwarmV2MemberRole = 'main' | 'member'
export type SwarmV2TaskStatus = 'todo' | 'doing' | 'done' | 'blocked'
export type SwarmV2MessageKind = 'group' | 'direct' | 'system' | 'tick' | 'cron'
export type SwarmV2AuthorKind = 'human' | 'member' | 'system'
export type SwarmV2SessionAction = 'start' | 'restart' | 'stop'
export type SwarmV2CronDeliveryMode = 'direct' | 'group'
export type SwarmV2ArtifactKind = 'deliverable' | 'evidence'
export type SwarmV2ArtifactKindFilter = 'all' | SwarmV2ArtifactKind
export type SwarmV2ArtifactArchivedFilter = 'active' | 'archived' | 'all'
export type SwarmV2MemoryScope = 'team' | 'member'

export type SwarmV2Summary = {
  id: string
  slug?: string
  name: string
  projectId: string
  projectDir: string
  paused: boolean
  archived: boolean
  createdMs: number
  updatedMs: number
  memberCount?: number
  onlineCount?: number
  workingCount?: number
  sessionIds?: string[]
}

export type SwarmV2Member = {
  id: string
  slug?: string
  name: string
  role: SwarmV2MemberRole
  mission: string
  missionVersion: number
  executor: SwarmV2Executor
  model: string
  sessionId: string
  paused: boolean
  retired: boolean
  lastError: string
  state: SwarmV2RuntimeState
  pendingExecutor?: string
  pendingModel?: string
  switchStep?: number
  unreadCount?: number
  lastActivityMs?: number
  createdMs: number
  updatedMs: number
}

export type SwarmV2Task = {
  id: string
  title: string
  description: string
  assigneeMemberId: string
  status: SwarmV2TaskStatus
  needHuman: boolean
  version: number
  createdBy: string
  createdMs: number
  updatedMs: number
}

export type SwarmV2Message = {
  id: number
  kind: SwarmV2MessageKind
  authorKind: SwarmV2AuthorKind
  authorMemberId: string
  authorName: string
  authorExecutor?: string
  authorModel?: string
  recipientMemberId: string
  body: string
  mentions: string[]
  hopCount: number
  createdMs: number
}

export type SwarmV2Artifact = {
  id: string
  taskId: string
  memberId: string
  memberName: string
  path: string
  summary: string
  sha256: string
  bytes: number
  createdMs: number
  kind?: SwarmV2ArtifactKind
  revision?: number
  archived?: boolean
  updatedMs?: number
  updatedByMemberId?: string
  updatedByMemberName?: string
}

export type SwarmV2MemoryStatusItem = {
  scopeKey: string
  scope: SwarmV2MemoryScope
  memberSlug?: string
  path: string
  exists: boolean
  bytes: number
  lines: number
  limitBytes: number
  limitLines: number
  drifted: boolean
  overLimit: boolean
}

export type SwarmV2MemoryStatus = {
  items: SwarmV2MemoryStatusItem[]
}

export type SwarmV2Cron = {
  id: string
  name: string
  targetMemberId: string
  schedule: string
  timezone: string
  runAtMs: number
  prompt: string
  deliveryMode?: SwarmV2CronDeliveryMode
  enabled: boolean
  lastRunMs: number
  nextRunMs: number
  createdBy: string
  createdMs: number
}

export type SwarmV2Snapshot = {
  swarm: SwarmV2Summary
  members: SwarmV2Member[]
  tasks: SwarmV2Task[]
  artifacts: SwarmV2Artifact[]
  crons: SwarmV2Cron[]
  messages: SwarmV2Message[]
  messagesLoaded: boolean
}

export type SwarmV2MessagesResult = {
  messages: SwarmV2Message[]
  unreadCount?: number
  hasMore?: boolean
}

export type SwarmV2EventType =
  | 'message.created'
  | 'member.created'
  | 'member.updated'
  | 'member.removed'
  | 'member.deleted'
  | 'task.created'
  | 'task.updated'
  | 'task.deleted'
  | 'artifact.created'
  | 'artifact.updated'
  | 'artifact.deleted'
  | 'cron.created'
  | 'cron.updated'
  | 'cron.deleted'
  | 'cron.fired'
  | 'swarm.updated'
  | 'snapshot'
  | (string & {})

export type SwarmV2Event = {
  type: SwarmV2EventType
  payload: Record<string, unknown>
  id?: string | number
  timestampMs?: number
}

export type CreateSwarmV2Request = {
  name: string
  projectId?: string
  projectDir: string
  members?: AddSwarmV2MemberRequest[]
}

export type UpdateSwarmV2Request = {
  name?: string
  paused?: boolean
  archived?: boolean
}

export type AddSwarmV2MemberRequest = {
  name: string
  role?: SwarmV2MemberRole
  mission: string
  executor: SwarmV2Executor
  model?: string
  startNow?: boolean
}

export type UpdateSwarmV2MemberRequest = {
  name?: string
  role?: SwarmV2MemberRole
  mission?: string
  executor?: SwarmV2Executor
  model?: string
  paused?: boolean
  restart?: boolean
  switchMode?: SwarmV2SwitchMode
}

export type CreateSwarmV2TaskRequest = {
  title: string
  description?: string
  assigneeMemberId?: string
  status?: SwarmV2TaskStatus
}

export type UpdateSwarmV2TaskRequest = {
  title?: string
  description?: string
  assigneeMemberId?: string
  status?: SwarmV2TaskStatus
  needHuman?: boolean
}

export type SendSwarmV2MessageRequest = {
  body: string
  recipientMemberId?: string
  authorMemberId?: string
}

export type SubmitSwarmV2ArtifactRequest = {
  taskId?: string
  memberId?: string
  path: string
  summary: string
  kind?: SwarmV2ArtifactKind
}

export type CreateSwarmV2CronRequest = {
  name?: string
  targetMemberId: string
  schedule?: string
  afterSeconds?: number
  timezone?: string
  prompt: string
  deliveryMode?: SwarmV2CronDeliveryMode
}

export type UpdateSwarmV2CronRequest = {
  enabled?: boolean
  name?: string
  targetMemberId?: string
  schedule?: string
  timezone?: string
  prompt?: string
  deliveryMode?: SwarmV2CronDeliveryMode
}

type RawRecord = Record<string, unknown>

function asRecord(value: unknown): RawRecord {
  return value && typeof value === 'object' && !Array.isArray(value) ? (value as RawRecord) : {}
}

function asString(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback
}

function asBool(value: unknown): boolean {
  return value === true || value === 1
}

function asState(value: unknown): SwarmV2RuntimeState {
  if (value === 'working' || value === 'idle' || value === 'offline' || value === 'switching') return value
  return 'offline'
}

function asTaskStatus(value: unknown): SwarmV2TaskStatus {
  if (value === 'todo' || value === 'doing' || value === 'done' || value === 'blocked') return value
  return 'todo'
}

function asMessageKind(value: unknown): SwarmV2MessageKind {
  if (value === 'group' || value === 'direct' || value === 'system' || value === 'tick' || value === 'cron') return value
  return 'group'
}

function asAuthorKind(value: unknown): SwarmV2AuthorKind {
  if (value === 'human' || value === 'member' || value === 'system') return value
  return 'system'
}

function parseMentions(raw: RawRecord): string[] {
  const direct = raw.mentions
  if (Array.isArray(direct)) return direct.filter((item): item is string => typeof item === 'string')
  const jsonText = asString(raw.mentionsJson ?? raw.mentions_json)
  if (!jsonText) return []
  try {
    const parsed = JSON.parse(jsonText)
    return Array.isArray(parsed) ? parsed.filter((item): item is string => typeof item === 'string') : []
  } catch {
    return []
  }
}

export function normalizeSwarmV2Summary(value: unknown): SwarmV2Summary {
  const raw = asRecord(value)
  const summary: SwarmV2Summary = {
    id: asString(raw.id),
    name: asString(raw.name),
    projectId: asString(raw.projectId ?? raw.project_id),
    projectDir: asString(raw.projectDir ?? raw.project_dir),
    paused: asBool(raw.paused),
    archived: asBool(raw.archived),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
    updatedMs: asNumber(raw.updatedMs ?? raw.updated_ms),
  }
  const slug = asString(raw.slug)
  if (slug) summary.slug = slug
  const memberCount = raw.memberCount ?? raw.member_count
  const onlineCount = raw.onlineCount ?? raw.online_count
  const workingCount = raw.workingCount ?? raw.working_count
  if (typeof memberCount === 'number') summary.memberCount = memberCount
  if (typeof onlineCount === 'number') summary.onlineCount = onlineCount
  if (typeof workingCount === 'number') summary.workingCount = workingCount
  return summary
}

export function normalizeSwarmV2Member(value: unknown): SwarmV2Member {
  const raw = asRecord(value)
  const member: SwarmV2Member = {
    id: asString(raw.id),
    name: asString(raw.name),
    role: raw.role === 'main' ? 'main' : 'member',
    mission: asString(raw.mission),
    missionVersion: asNumber(raw.missionVersion ?? raw.mission_version, 1),
    executor: asString(raw.executor, 'claude'),
    model: asString(raw.model),
    sessionId: asString(raw.sessionId ?? raw.session_id),
    paused: asBool(raw.paused),
    retired: asBool(raw.retired),
    lastError: asString(raw.lastError ?? raw.last_error),
    state: asState(raw.runtimeState ?? raw.runtime_state ?? raw.state),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
    updatedMs: asNumber(raw.updatedMs ?? raw.updated_ms),
  }
  const unreadCount = raw.unreadCount ?? raw.unread_count
  const lastActivityMs = raw.lastActivityMs ?? raw.last_activity_ms
  const slug = asString(raw.slug)
  const pendingExecutor = asString(raw.pendingExecutor ?? raw.pending_executor)
  const pendingModel = asString(raw.pendingModel ?? raw.pending_model)
  const switchStep = raw.switchStep ?? raw.switch_step
  if (slug) member.slug = slug
  if (pendingExecutor) member.pendingExecutor = pendingExecutor
  if (pendingModel) member.pendingModel = pendingModel
  if (typeof switchStep === 'number' && Number.isFinite(switchStep) && switchStep > 0) {
    member.switchStep = switchStep
  }
  if (typeof unreadCount === 'number') member.unreadCount = unreadCount
  if (typeof lastActivityMs === 'number') member.lastActivityMs = lastActivityMs
  return member
}

export function normalizeSwarmV2Task(value: unknown): SwarmV2Task {
  const raw = asRecord(value)
  return {
    id: asString(raw.id),
    title: asString(raw.title),
    description: asString(raw.description),
    assigneeMemberId: asString(raw.assigneeMemberId ?? raw.assignee_member_id),
    status: asTaskStatus(raw.status),
    needHuman: asBool(raw.needHuman ?? raw.need_human),
    version: asNumber(raw.version, 1),
    createdBy: asString(raw.createdBy ?? raw.created_by, 'human'),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
    updatedMs: asNumber(raw.updatedMs ?? raw.updated_ms),
  }
}

export function normalizeSwarmV2Message(value: unknown): SwarmV2Message {
  const raw = asRecord(value)
  const authorExecutor = asString(raw.authorExecutor ?? raw.author_executor)
  const authorModel = asString(raw.authorModel ?? raw.author_model)
  const msg: SwarmV2Message = {
    id: asNumber(raw.id),
    kind: asMessageKind(raw.kind),
    authorKind: asAuthorKind(raw.authorKind ?? raw.author_kind),
    authorMemberId: asString(raw.authorMemberId ?? raw.author_member_id),
    authorName: asString(raw.authorName ?? raw.author_name),
    recipientMemberId: asString(raw.recipientMemberId ?? raw.recipient_member_id),
    body: asString(raw.body),
    mentions: parseMentions(raw),
    hopCount: asNumber(raw.hopCount ?? raw.hop_count),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
  }
  if (authorExecutor) msg.authorExecutor = authorExecutor
  if (authorModel) msg.authorModel = authorModel
  return msg
}

export function normalizeSwarmV2Artifact(value: unknown): SwarmV2Artifact {
  const raw = asRecord(value)
  const artifact: SwarmV2Artifact = {
    id: asString(raw.id),
    taskId: asString(raw.taskId ?? raw.task_id),
    memberId: asString(raw.memberId ?? raw.member_id),
    memberName: asString(raw.memberName ?? raw.member_name),
    path: asString(raw.path),
    summary: asString(raw.summary),
    sha256: asString(raw.sha256),
    bytes: asNumber(raw.bytes),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
  }
  const rawKind = asString(raw.kind)
  if (rawKind === 'deliverable' || rawKind === 'evidence') artifact.kind = rawKind
  const revision = raw.revision
  if (typeof revision === 'number' && Number.isFinite(revision) && revision > 0) {
    artifact.revision = revision
  }
  if (raw.archived !== undefined) artifact.archived = asBool(raw.archived)
  const updatedMs = raw.updatedMs ?? raw.updated_ms
  if (typeof updatedMs === 'number' && Number.isFinite(updatedMs) && updatedMs > 0) {
    artifact.updatedMs = updatedMs
  }
  const updatedByMemberId = asString(raw.updatedByMemberId ?? raw.updated_by_member_id)
  if (updatedByMemberId) artifact.updatedByMemberId = updatedByMemberId
  const updatedByMemberName = asString(raw.updatedByMemberName ?? raw.updated_by_member_name)
  if (updatedByMemberName) artifact.updatedByMemberName = updatedByMemberName
  return artifact
}

export function normalizeSwarmV2MemoryStatusItem(value: unknown): SwarmV2MemoryStatusItem {
  const raw = asRecord(value)
  const item: SwarmV2MemoryStatusItem = {
    scopeKey: asString(raw.scopeKey ?? raw.scope_key),
    scope: raw.scope === 'member' ? 'member' : 'team',
    path: asString(raw.path),
    exists: asBool(raw.exists),
    bytes: asNumber(raw.bytes),
    lines: asNumber(raw.lines),
    limitBytes: asNumber(raw.limitBytes ?? raw.limit_bytes),
    limitLines: asNumber(raw.limitLines ?? raw.limit_lines),
    drifted: asBool(raw.drifted),
    overLimit: asBool(raw.overLimit ?? raw.over_limit),
  }
  const memberSlug = asString(raw.memberSlug ?? raw.member_slug)
  if (memberSlug) item.memberSlug = memberSlug
  return item
}

export function normalizeSwarmV2Cron(value: unknown): SwarmV2Cron {
  const raw = asRecord(value)
  const rawDelivery = asString(raw.deliveryMode ?? raw.delivery_mode)
  const deliveryMode: SwarmV2CronDeliveryMode | undefined =
    rawDelivery === 'group' ? 'group' : rawDelivery === 'direct' ? 'direct' : undefined
  const cron: SwarmV2Cron = {
    id: asString(raw.id),
    name: asString(raw.name),
    targetMemberId: asString(raw.targetMemberId ?? raw.target_member_id),
    schedule: asString(raw.schedule),
    timezone: asString(raw.timezone),
    runAtMs: asNumber(raw.runAtMs ?? raw.run_at_ms),
    prompt: asString(raw.prompt),
    enabled: raw.enabled === undefined ? true : asBool(raw.enabled),
    lastRunMs: asNumber(raw.lastRunMs ?? raw.last_run_ms),
    nextRunMs: asNumber(raw.nextRunMs ?? raw.next_run_ms),
    createdBy: asString(raw.createdBy ?? raw.created_by, 'human'),
    createdMs: asNumber(raw.createdMs ?? raw.created_ms),
  }
  if (deliveryMode) cron.deliveryMode = deliveryMode
  return cron
}

export function normalizeSwarmV2Snapshot(value: unknown): SwarmV2Snapshot {
  const raw = asRecord(value)
  const swarmRaw = raw.swarm && typeof raw.swarm === 'object' ? raw.swarm : raw
  const hasMessages = Array.isArray(raw.messages)
  const messages = hasMessages
    ? (raw.messages as unknown[]).map(normalizeSwarmV2Message).sort((a, b) => a.id - b.id)
    : []
  return {
    swarm: normalizeSwarmV2Summary(swarmRaw),
    members: Array.isArray(raw.members) ? raw.members.map(normalizeSwarmV2Member) : [],
    tasks: Array.isArray(raw.tasks) ? raw.tasks.map(normalizeSwarmV2Task) : [],
    artifacts: Array.isArray(raw.artifacts)
      ? raw.artifacts.map(normalizeSwarmV2Artifact).sort((a, b) => b.createdMs - a.createdMs)
      : [],
    crons: Array.isArray(raw.crons) ? raw.crons.map(normalizeSwarmV2Cron) : [],
    messages,
    messagesLoaded: hasMessages,
  }
}

function swarmPath(swarmId: string, suffix = ''): string {
  return '/v2/swarms/' + encodeURIComponent(swarmId) + suffix
}

function withQuery(path: string, params: Record<string, string | number | boolean | undefined>): string {
  const query = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== '') query.set(key, String(value))
  }
  const encoded = query.toString()
  return encoded ? `${path}?${encoded}` : path
}

export async function listSwarmsV2(
  params?: { projectId?: string; includeArchived?: boolean },
  signal?: AbortSignal,
): Promise<SwarmV2Summary[]> {
  const path = withQuery('/v2/swarms', {
    projectId: params?.projectId,
    includeArchived: params?.includeArchived ? 'true' : undefined,
  })
  const res = await api('GET', path, undefined, signal ? { signal } : undefined)
  const list = Array.isArray(res?.data) ? res.data : Array.isArray(res?.data?.swarms) ? res.data.swarms : []
  return list.map(normalizeSwarmV2Summary)
}

export async function createSwarmV2(req: CreateSwarmV2Request): Promise<SwarmV2Snapshot> {
  const res = await api('POST', '/v2/swarms', req)
  return normalizeSwarmV2Snapshot(res?.data)
}

export async function getSwarmV2Snapshot(swarmId: string, signal?: AbortSignal): Promise<SwarmV2Snapshot> {
  const res = await api('GET', swarmPath(swarmId), undefined, signal ? { signal } : undefined)
  return normalizeSwarmV2Snapshot(res?.data)
}

export async function probeSwarmV2(swarmId: string, signal?: AbortSignal): Promise<boolean> {
  if (!swarmId) return false
  try {
    const res = await api('GET', swarmPath(swarmId), undefined, signal ? { signal } : undefined)
    const data = asRecord(res?.data)
    const swarm = asRecord(data.swarm)
    return typeof swarm.id === 'string' && swarm.id === swarmId
  } catch {
    return false
  }
}

export async function updateSwarmV2(swarmId: string, patch: UpdateSwarmV2Request): Promise<SwarmV2Summary> {
  const res = await api('PATCH', swarmPath(swarmId), patch)
  const payload = asRecord(res?.data)
  return normalizeSwarmV2Summary(payload.swarm ?? payload)
}

export async function deleteSwarmV2(swarmId: string): Promise<void> {
  await api('DELETE', swarmPath(swarmId))
}

export async function addSwarmV2Member(swarmId: string, req: AddSwarmV2MemberRequest): Promise<SwarmV2Member> {
  const res = await api('POST', swarmPath(swarmId, '/members'), req)
  return normalizeSwarmV2Member(res?.data)
}

export async function updateSwarmV2Member(
  swarmId: string,
  memberId: string,
  patch: UpdateSwarmV2MemberRequest,
): Promise<SwarmV2Member> {
  const res = await api('PATCH', swarmPath(swarmId, '/members/' + encodeURIComponent(memberId)), patch)
  return normalizeSwarmV2Member(res?.data)
}

export async function controlSwarmV2MemberSession(
  swarmId: string,
  memberId: string,
  action: SwarmV2SessionAction,
): Promise<SwarmV2Member> {
  const res = await api('POST', swarmPath(swarmId, '/members/' + encodeURIComponent(memberId) + '/session'), { action })
  return normalizeSwarmV2Member(res?.data)
}

export async function removeSwarmV2Member(swarmId: string, memberId: string): Promise<void> {
  await api('DELETE', swarmPath(swarmId, '/members/' + encodeURIComponent(memberId)))
}

export async function listSwarmV2Tasks(
  swarmId: string,
  params?: { assignee?: string; status?: string },
  signal?: AbortSignal,
): Promise<SwarmV2Task[]> {
  const path = withQuery(swarmPath(swarmId, '/tasks'), {
    assignee: params?.assignee,
    status: params?.status,
  })
  const res = await api('GET', path, undefined, signal ? { signal } : undefined)
  const list = Array.isArray(res?.data) ? res.data : Array.isArray(res?.data?.tasks) ? res.data.tasks : []
  return list.map(normalizeSwarmV2Task)
}

export async function createSwarmV2Task(swarmId: string, req: CreateSwarmV2TaskRequest): Promise<SwarmV2Task> {
  const res = await api('POST', swarmPath(swarmId, '/tasks'), req)
  return normalizeSwarmV2Task(res?.data)
}

export async function updateSwarmV2Task(
  swarmId: string,
  taskId: string,
  patch: UpdateSwarmV2TaskRequest,
): Promise<SwarmV2Task> {
  const res = await api('PATCH', swarmPath(swarmId, '/tasks/' + encodeURIComponent(taskId)), patch)
  return normalizeSwarmV2Task(res?.data)
}

export async function listSwarmV2Messages(
  swarmId: string,
  params?: { recipient?: string; kind?: string; after?: number; before?: number; limit?: number },
  signal?: AbortSignal,
): Promise<SwarmV2MessagesResult> {
  const path = withQuery(swarmPath(swarmId, '/messages'), {
    recipient: params?.recipient,
    kind: params?.kind,
    after: params?.after,
    before: params?.before,
    limit: params?.limit,
  })
  const res = await api('GET', path, undefined, signal ? { signal } : undefined)
  const data = res?.data
  const rawList = Array.isArray(data) ? data : Array.isArray(data?.messages) ? data.messages : []
  const messages = rawList.map(normalizeSwarmV2Message).sort((a: SwarmV2Message, b: SwarmV2Message) => a.id - b.id)
  const unreadCount = typeof data?.unreadCount === 'number'
    ? data.unreadCount
    : typeof data?.unread_count === 'number'
      ? data.unread_count
      : undefined
  const hasMore = typeof data?.hasMore === 'boolean'
    ? data.hasMore
    : typeof data?.has_more === 'boolean'
      ? data.has_more
      : undefined
  return { messages, unreadCount, hasMore }
}

export async function sendSwarmV2Message(
  swarmId: string,
  req: SendSwarmV2MessageRequest,
): Promise<SwarmV2Message> {
  const res = await api('POST', swarmPath(swarmId, '/messages'), req)
  return normalizeSwarmV2Message(res?.data)
}

export async function pullSwarmV2Inbox(
  swarmId: string,
  memberId: string,
  params?: { unreadOnly?: boolean; markRead?: boolean },
  signal?: AbortSignal,
): Promise<SwarmV2Message[]> {
  const path = withQuery(swarmPath(swarmId, '/members/' + encodeURIComponent(memberId) + '/inbox'), {
    unreadOnly: params?.unreadOnly === undefined ? undefined : String(params.unreadOnly),
    markRead: params?.markRead === undefined ? undefined : String(params.markRead),
  })
  const res = await api('GET', path, undefined, signal ? { signal } : undefined)
  const list = Array.isArray(res?.data) ? res.data : Array.isArray(res?.data?.messages) ? res.data.messages : []
  return list.map(normalizeSwarmV2Message)
}

export async function listSwarmV2Artifacts(
  swarmId: string,
  params?: {
    taskId?: string
    kind?: SwarmV2ArtifactKindFilter
    archived?: SwarmV2ArtifactArchivedFilter
    limit?: number
  },
  signal?: AbortSignal,
): Promise<SwarmV2Artifact[]> {
  const path = withQuery(swarmPath(swarmId, '/artifacts'), {
    task: params?.taskId,
    kind: params?.kind,
    archived: params?.archived,
    limit: params?.limit,
  })
  const res = await api('GET', path, undefined, signal ? { signal } : undefined)
  const list = Array.isArray(res?.data) ? res.data : Array.isArray(res?.data?.artifacts) ? res.data.artifacts : []
  return list.map(normalizeSwarmV2Artifact)
}

export async function submitSwarmV2Artifact(
  swarmId: string,
  req: SubmitSwarmV2ArtifactRequest,
): Promise<SwarmV2Artifact> {
  const res = await api('POST', swarmPath(swarmId, '/artifacts'), req)
  return normalizeSwarmV2Artifact(res?.data)
}

export async function archiveSwarmV2Artifact(
  swarmId: string,
  artifactId: string,
  archived: boolean,
): Promise<SwarmV2Artifact> {
  const res = await api('PATCH', swarmPath(swarmId, '/artifacts/' + encodeURIComponent(artifactId)), { archived })
  return normalizeSwarmV2Artifact(res?.data)
}

export async function deleteSwarmV2Artifact(swarmId: string, artifactId: string): Promise<void> {
  await api('DELETE', swarmPath(swarmId, '/artifacts/' + encodeURIComponent(artifactId)))
}

export async function getSwarmV2MemoryStatus(
  swarmId: string,
  signal?: AbortSignal,
): Promise<SwarmV2MemoryStatus> {
  const res = await api('GET', swarmPath(swarmId, '/memory/status'), undefined, signal ? { signal } : undefined)
  const rawList = Array.isArray(res?.data?.items)
    ? res.data.items
    : Array.isArray(res?.data)
      ? res.data
      : []
  return { items: rawList.map(normalizeSwarmV2MemoryStatusItem) }
}

export async function compactSwarmV2Memory(
  swarmId: string,
  scope: SwarmV2MemoryScope,
  member?: string,
): Promise<unknown> {
  const body = member ? { scope, member } : { scope }
  const res = await api('POST', swarmPath(swarmId, '/memory/compact'), body)
  return res?.data
}

export async function listSwarmV2Crons(swarmId: string, signal?: AbortSignal): Promise<SwarmV2Cron[]> {
  const res = await api('GET', swarmPath(swarmId, '/crons'), undefined, signal ? { signal } : undefined)
  const list = Array.isArray(res?.data) ? res.data : Array.isArray(res?.data?.crons) ? res.data.crons : []
  return list.map(normalizeSwarmV2Cron)
}

export async function createSwarmV2Cron(swarmId: string, req: CreateSwarmV2CronRequest): Promise<SwarmV2Cron> {
  const res = await api('POST', swarmPath(swarmId, '/crons'), req)
  return normalizeSwarmV2Cron(res?.data)
}

export async function updateSwarmV2Cron(
  swarmId: string,
  cronId: string,
  patch: UpdateSwarmV2CronRequest,
): Promise<SwarmV2Cron> {
  const res = await api('PATCH', swarmPath(swarmId, '/crons/' + encodeURIComponent(cronId)), patch)
  return normalizeSwarmV2Cron(res?.data)
}

export async function deleteSwarmV2Cron(swarmId: string, cronId: string): Promise<void> {
  await api('DELETE', swarmPath(swarmId, '/crons/' + encodeURIComponent(cronId)))
}

export async function* parseSwarmV2EventStream(response: Response): AsyncGenerator<SwarmV2Event> {
  if (!response.body) throw new Error('EVENT_STREAM_MISSING')
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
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
        const parsed = parseSseFrame(frame)
        if (parsed) yield parsed
      }
      if (buffer.length > 1_000_000) throw new Error('EVENT_FRAME_TOO_LARGE')
      if (done) {
        if (buffer.trim()) {
          const tail = parseSseFrame(buffer)
          if (tail) yield tail
        }
        return
      }
    }
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}

function parseSseFrame(frame: string): SwarmV2Event | null {
  let eventName = ''
  let eventId: string | undefined
  const dataLines: string[] = []
  for (const line of frame.split(/\r?\n/)) {
    if (!line || line.startsWith(':')) continue
    if (line.startsWith('event:')) eventName = line.slice(6).trim()
    else if (line.startsWith('id:')) eventId = line.slice(3).trim()
    else if (line.startsWith('data:')) dataLines.push(line.slice(5).replace(/^ /, ''))
  }
  const dataText = dataLines.join('\n').trim()
  if (!dataText) return null
  try {
    const raw = asRecord(JSON.parse(dataText))
    const type = eventName || asString(raw.type ?? raw.kind ?? raw.event)
    if (!type) return null
    const payload = raw.payload && typeof raw.payload === 'object' && !Array.isArray(raw.payload)
      ? (raw.payload as Record<string, unknown>)
      : raw.data && typeof raw.data === 'object' && !Array.isArray(raw.data)
        ? (raw.data as Record<string, unknown>)
        : raw
    return {
      type,
      payload,
      id: eventId ?? (typeof raw.id === 'string' || typeof raw.id === 'number' ? raw.id : undefined),
      timestampMs: asNumber(raw.timestampMs ?? raw.timestamp_ms ?? raw.createdMs ?? raw.created_ms) || undefined,
    }
  } catch {
    return null
  }
}

export async function* subscribeSwarmV2Events(
  swarmId: string,
  signal: AbortSignal,
): AsyncGenerator<SwarmV2Event> {
  const response = await openEventStream(swarmPath(swarmId, '/events'), signal)
  yield* parseSwarmV2EventStream(response)
}
