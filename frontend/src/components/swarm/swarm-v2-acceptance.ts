import type { SwarmV2Artifact, SwarmV2Member, SwarmV2Message, SwarmV2Task } from './swarm-v2-api'
import {
  artifactBaseName,
  parseSwarmV2Reply,
  stripInlineMarkdown,
  toProjectRelativePath,
} from './swarm-v2-message-format'

export type ArtifactAcceptanceRecord = {
  verified: boolean
  confirmedMessage?: SwarmV2Message
  confirmedBy?: string
  confirmedMs?: number
}

export type SwarmV2WaitingReplyItem = {
  id: string
  kind: 'task' | 'message'
  memberId: string
  memberName: string
  text: string
  createdMs: number
  taskId?: string
  messageId?: number
}

const ACCEPT_POSITIVE_RE = /(?:验收通过|确认通过|可以[，,\s]*通过|(?<![不未没])通过(?:了|。|！|!|$|\s)|approved\b|lgtm\b|looks good\b)/i
const ACCEPT_NEGATIVE_RE = /(?:不通过|未通过|没有通过|退回|打回|修改意见|需要修改|重做|not approved|changes requested|reject(?:ed)?)/i
const HUMAN_MENTION_RE = /(?:^|[\s，。！？、；：,.!?;:([（【])@(?:human|人类|你)(?:[\s，。！？、；：,.!?;:)\]）】]|$)/i

function messageReferencesArtifact(body: string, artifact: SwarmV2Artifact): boolean {
  if (!body) return false
  if (artifact.path && body.includes(artifact.path)) return true
  const base = artifactBaseName(artifact.path)
  if (base && base.length >= 5 && body.includes(base)) return true
  if (artifact.id && artifact.id.length >= 6 && body.includes(artifact.id)) return true
  return false
}

/**
 * Derives artifact acceptance purely from chat message history.
 * There is intentionally no approval state table — confirmation lives in chat.
 */
export function deriveArtifactAcceptance(
  artifact: SwarmV2Artifact,
  messages: SwarmV2Message[],
  memberById: Map<string, SwarmV2Member>,
  youLabel: string,
): ArtifactAcceptanceRecord {
  let latest: ArtifactAcceptanceRecord = { verified: false }

  for (const msg of messages) {
    if (msg.kind === 'system' || msg.kind === 'tick' || msg.kind === 'cron') continue
    if (artifact.createdMs > 0 && msg.createdMs > 0 && msg.createdMs < artifact.createdMs) continue
    const { content } = parseSwarmV2Reply(msg.body)
    const text = content || msg.body
    if (!messageReferencesArtifact(text, artifact)) continue

    if (ACCEPT_NEGATIVE_RE.test(text)) {
      latest = { verified: false }
      continue
    }
    if (ACCEPT_POSITIVE_RE.test(text)) {
      const member = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
      const confirmedBy = msg.authorKind === 'human'
        ? youLabel
        : member?.name || msg.authorName || youLabel
      latest = {
        verified: true,
        confirmedMessage: msg,
        confirmedBy,
        confirmedMs: msg.createdMs,
      }
    }
  }

  return latest
}

export function deriveAllArtifactAcceptance(
  artifacts: SwarmV2Artifact[],
  messages: SwarmV2Message[],
  memberById: Map<string, SwarmV2Member>,
  youLabel: string,
): Map<string, ArtifactAcceptanceRecord> {
  const result = new Map<string, ArtifactAcceptanceRecord>()
  for (const artifact of artifacts) {
    result.set(artifact.id, deriveArtifactAcceptance(artifact, messages, memberById, youLabel))
  }
  return result
}

/**
 * Derives items waiting on a human reply from:
 * 1) Active tasks flagged `needHuman` or `blocked` (not done)
 * 2) Group messages mentioning @human / @人类 / @你 that have no subsequent human reply,
 *    deduplicated to the latest unanswered message per member
 */
export function deriveWaitingReplies(
  tasks: SwarmV2Task[],
  messages: SwarmV2Message[],
  memberById: Map<string, SwarmV2Member>,
  systemLabel: string,
): SwarmV2WaitingReplyItem[] {
  const items: SwarmV2WaitingReplyItem[] = []

  for (const task of tasks) {
    if ((!task.needHuman && task.status !== 'blocked') || task.status === 'done') continue
    const assignee = task.assigneeMemberId ? memberById.get(task.assigneeMemberId) : null
    items.push({
      id: `task:${task.id}`,
      kind: 'task',
      memberId: assignee?.id || task.assigneeMemberId || '',
      memberName: assignee?.name || systemLabel,
      text: stripInlineMarkdown(task.title + (task.description ? ` — ${task.description}` : '')),
      createdMs: task.updatedMs || task.createdMs,
      taskId: task.id,
    })
  }

  const groupMessages = messages.filter(msg => !msg.recipientMemberId && msg.kind === 'group')
  let latestHumanMsgId = -1
  for (const msg of groupMessages) {
    if (msg.authorKind === 'human' && msg.id > latestHumanMsgId) {
      latestHumanMsgId = msg.id
    }
  }

  const latestByMember = new Map<string, SwarmV2WaitingReplyItem>()
  for (const msg of groupMessages) {
    if (msg.authorKind !== 'member') continue
    if (msg.id <= latestHumanMsgId) continue
    const mentionsHuman = msg.mentions.some(m => {
      const low = m.toLowerCase()
      return low === 'human' || low === '人类' || low === '你'
    }) || HUMAN_MENTION_RE.test(msg.body)
    if (!mentionsHuman) continue
    const author = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
    const memberId = author?.id || msg.authorMemberId || ''
    const memberName = author?.name || msg.authorName || systemLabel
    const memberKey = memberId || memberName || `msg:${msg.id}`
    const { content } = parseSwarmV2Reply(msg.body)
    const candidate: SwarmV2WaitingReplyItem = {
      id: `msg:${msg.id}`,
      kind: 'message',
      memberId,
      memberName,
      text: stripInlineMarkdown(content || msg.body),
      createdMs: msg.createdMs,
      messageId: msg.id,
    }
    const prev = latestByMember.get(memberKey)
    if (
      !prev
      || candidate.createdMs > prev.createdMs
      || (candidate.createdMs === prev.createdMs && (candidate.messageId || 0) > (prev.messageId || 0))
    ) {
      latestByMember.set(memberKey, candidate)
    }
  }

  items.push(...latestByMember.values())
  return items.sort((a, b) => b.createdMs - a.createdMs)
}

function normalizeArtifactKey(artifact: SwarmV2Artifact, projectDir: string): string {
  const rel = toProjectRelativePath(artifact.path, projectDir)
  if (rel) return rel
  const trimmed = artifact.path.trim().replace(/\\/g, '/').replace(/^\/+|\/+$/g, '')
  return trimmed || artifact.id
}

/**
 * Deduplicates artifacts by (taskId, normalizedPath), retaining only the newest entry per pair
 * so distinct tasks submitting the same path are never collapsed into one row.
 */
export function dedupeArtifactsByPath(
  artifacts: SwarmV2Artifact[],
  projectDir = '',
): SwarmV2Artifact[] {
  const sorted = artifacts.slice().sort((a, b) => {
    const aTime = a.updatedMs || a.createdMs
    const bTime = b.updatedMs || b.createdMs
    if (bTime !== aTime) return bTime - aTime
    if (b.createdMs !== a.createdMs) return b.createdMs - a.createdMs
    return b.id.localeCompare(a.id)
  })
  const seen = new Set<string>()
  const result: SwarmV2Artifact[] = []
  for (const artifact of sorted) {
    const key = `${artifact.taskId || ''}::${normalizeArtifactKey(artifact, projectDir)}`
    if (seen.has(key)) continue
    seen.add(key)
    result.push(artifact)
  }
  return result
}

/**
 * Splits artifacts into local-today (expanded by default) and earlier (collapsed by default).
 */
export function partitionArtifactsByRecency(
  artifacts: SwarmV2Artifact[],
  nowMs = Date.now(),
): { today: SwarmV2Artifact[]; earlier: SwarmV2Artifact[] } {
  const now = new Date(nowMs)
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const today: SwarmV2Artifact[] = []
  const earlier: SwarmV2Artifact[] = []
  for (const artifact of artifacts) {
    if (artifact.createdMs >= startOfToday) {
      today.push(artifact)
    } else {
      earlier.push(artifact)
    }
  }
  return { today, earlier }
}

export function formatLatestGroupPreview(
  messages: SwarmV2Message[],
  memberById: Map<string, SwarmV2Member>,
  youLabel: string,
  systemLabel: string,
): { text: string; createdMs: number } | null {
  for (let i = messages.length - 1; i >= 0; i--) {
    const msg = messages[i]
    if (msg.recipientMemberId || msg.kind === 'direct' || msg.kind === 'tick' || msg.kind === 'cron') continue
    const { content } = parseSwarmV2Reply(msg.body)
    const clean = stripInlineMarkdown(content || msg.body)
    if (!clean) continue
    if (msg.authorKind === 'system' || msg.kind === 'system') {
      return { text: clean, createdMs: msg.createdMs }
    }
    const member = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
    const who = msg.authorKind === 'human'
      ? youLabel
      : member?.name || msg.authorName || systemLabel
    return { text: `${who}: ${clean}`, createdMs: msg.createdMs }
  }
  return null
}

export function isImageArtifactPath(path: string): boolean {
  return /\.(?:png|jpe?g|gif|webp|svg|bmp|avif)$/i.test(path.trim())
}
