import type { SwarmMemberChatState, SwarmWork } from './swarm-protocol'
import type { SwarmTeamMember } from './swarm-members'

export const MESSAGE_GROUP_WINDOW_MS = 3 * 60 * 1000

export function shortModelName(model?: string | null): string {
  if (!model) return ''
  const trimmed = model.trim()
  if (!trimmed) return ''
  const slash = trimmed.lastIndexOf('/')
  const base = slash >= 0 ? trimmed.slice(slash + 1) : trimmed
  return base.replace(/-\d{8}$/, '')
}

export function cleanMemberName(name: string): string {
  return name.replace(/-r\d+$/, '') || name
}

export function mainChatState(mainState?: string): SwarmMemberChatState {
  if (['queued', 'running', 'preparing'].includes(mainState || '')) return 'working'
  if (['failed', 'closed', 'closing'].includes(mainState || '')) return 'offline'
  return 'idle'
}

export function redactInternalIds(text: string, token: string): string {
  const escaped = token.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return text
    .replace(/sw-[0-9a-f]{32}/gi, token)
    .replace(/\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, token)
    .replace(/\b[0-9a-f]{16,}\b/gi, token)
    .replace(/\b[0-9a-f]{8,}(?:\.\.\.|…)/gi, token)
    .replace(new RegExp(escaped + '\\s*[0-9a-f]{6,8}\\b', 'gi'), token)
}

export function cleanSwarmMessageText(text: string, internalIdToken: string): string {
  const stripped = text.replace(/^(?:\[?执行回报\]?|\[?Execution report\]?)\s*[:：\-—]?\s*/i, '')
  return redactInternalIds(stripped, internalIdToken)
}

export type GroupableMessage = {
  authorKind: string
  authorName: string
  time: number
  result?: boolean
  replyTo?: number | null
  kind?: string
}

export function shouldGroupWithPrevious(prev: GroupableMessage | undefined, current: GroupableMessage): boolean {
  if (!prev) return false
  if (prev.result || current.result) return false
  if (prev.authorKind !== current.authorKind || prev.authorName !== current.authorName) return false
  if (current.replyTo != null) return false
  if (current.kind && current.kind !== 'progress') return false
  if (prev.time <= 0 || current.time <= 0) return false
  const delta = current.time - prev.time
  return delta >= 0 && delta <= MESSAGE_GROUP_WINDOW_MS
}

export function activeMentionAtCursor(text: string, cursor: number): { start: number; end: number; query: string } | null {
  const safeCursor = Math.max(0, Math.min(cursor, text.length))
  const before = text.slice(0, safeCursor)
  const match = /(?:^|[\s，。！？、；：,.!?;:([（【])@([^\s@]*)$/.exec(before)
  if (!match) return null
  const query = match[1]
  const start = safeCursor - query.length - 1
  return { start, end: safeCursor, query }
}

export function matchMentionInText(input: string, pool: SwarmTeamMember[]) {
  const candidates = new Map<string, SwarmTeamMember[]>()
  for (const entry of pool) {
    for (const alias of [entry.name, cleanMemberName(entry.name), entry.registered?.name]) {
      if (!alias) continue
      const list = candidates.get(alias) || []
      if (!list.includes(entry)) list.push(entry)
      candidates.set(alias, list)
    }
  }
  const ordered = [...candidates.entries()].sort((a, b) => b[0].length - a[0].length)
  const positions: number[] = []
  for (let i = 0; i < input.length; i++) {
    if (input[i] === '@' && (i === 0 || /[\s，。！？、；：,.!?;:([（【]/.test(input[i - 1]))) {
      positions.push(i)
    }
  }
  if (!positions.length) return null
  for (const index of positions) {
    const rest = input.slice(index + 1)
    const token = /^([^\s]+)(?:\s+|$)/.exec(rest)?.[1]
    if (token && ['leader', 'main'].includes(token.toLowerCase())) {
      return { addressedMain: true, matches: [] as SwarmTeamMember[] }
    }
    for (const [alias, matched] of ordered) {
      if (rest.startsWith(alias) && (rest.length === alias.length || /[\s，。！？、；：,.!?;:)\]）】]/.test(rest[alias.length]))) {
        return { addressedMain: false, matches: matched }
      }
    }
    // Only treat an unknown leading @token as an invalid mention target so email-like mid-sentence @ doesn't break sending.
    if (index === input.search(/\S/) && token) {
      return { addressedMain: false, matches: [] as SwarmTeamMember[] }
    }
  }
  return null
}

export type SwarmDeliverableItem = {
  id: string
  name: string
  mimeType: string
  workId: string
  workTitle: string
  memberName: string
}

export function collectSwarmDeliverables(workList: SwarmWork[]): SwarmDeliverableItem[] {
  const seen = new Set<string>()
  const items: SwarmDeliverableItem[] = []
  for (const work of workList) {
    for (const artifact of work.evidence?.artifacts || []) {
      if (seen.has(artifact.id)) continue
      seen.add(artifact.id)
      items.push({
        id: artifact.id,
        name: artifact.name,
        mimeType: artifact.mimeType,
        workId: work.id,
        workTitle: work.title,
        memberName: work.member_name,
      })
    }
  }
  return items
}
