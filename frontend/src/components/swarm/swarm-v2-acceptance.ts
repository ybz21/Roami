import type { SwarmV2Artifact, SwarmV2Member, SwarmV2Message, SwarmV2Task } from './swarm-v2-api'
import { artifactBaseName, parseSwarmV2Reply } from './swarm-v2-message-format'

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
const HUMAN_MENTION_RE = /(?:^|[\s，。！？、；：,.!?;:([（【])@(?:human|人类)(?:[\s，。！？、；：,.!?;:)\]）】]|$)/i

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
 * 1) Active tasks flagged `needHuman` (not done)
 * 2) Group messages mentioning @human that have no subsequent human reply
 */
export function deriveWaitingReplies(
  tasks: SwarmV2Task[],
  messages: SwarmV2Message[],
  memberById: Map<string, SwarmV2Member>,
  systemLabel: string,
): SwarmV2WaitingReplyItem[] {
  const items: SwarmV2WaitingReplyItem[] = []

  for (const task of tasks) {
    if (!task.needHuman || task.status === 'done') continue
    const assignee = task.assigneeMemberId ? memberById.get(task.assigneeMemberId) : null
    items.push({
      id: `task:${task.id}`,
      kind: 'task',
      memberId: assignee?.id || task.assigneeMemberId || '',
      memberName: assignee?.name || systemLabel,
      text: task.title + (task.description ? ` — ${task.description}` : ''),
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

  for (const msg of groupMessages) {
    if (msg.authorKind !== 'member') continue
    if (msg.id <= latestHumanMsgId) continue
    const mentionsHuman = msg.mentions.some(m => {
      const low = m.toLowerCase()
      return low === 'human' || low === '人类'
    }) || HUMAN_MENTION_RE.test(msg.body)
    if (!mentionsHuman) continue
    const author = msg.authorMemberId ? memberById.get(msg.authorMemberId) : null
    const { content } = parseSwarmV2Reply(msg.body)
    items.push({
      id: `msg:${msg.id}`,
      kind: 'message',
      memberId: author?.id || msg.authorMemberId || '',
      memberName: author?.name || msg.authorName || systemLabel,
      text: (content || msg.body).replace(/\s+/g, ' ').trim(),
      createdMs: msg.createdMs,
      messageId: msg.id,
    })
  }

  return items.sort((a, b) => b.createdMs - a.createdMs)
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
    const clean = (content || msg.body)
      .replace(/[#*_`>~]/g, '')
      .replace(/\s+/g, ' ')
      .trim()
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
