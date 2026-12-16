import type { SwarmMemberChatState, SwarmWork } from './swarm-protocol'
import type { SwarmTeamMember } from './swarm-members'

export const MESSAGE_GROUP_WINDOW_MS = 3 * 60 * 1000

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const LONG_HEX_ID_RE = /^(?:sw-)?[0-9a-f]{16,}$/i
const HEX_SEGMENT_ID_RE = /^[0-9a-f]{8,}(?:-[0-9a-f]{4,}){2,}$/i

export function shortModelName(model?: string | null): string {
  if (!model) return ''
  const trimmed = model.trim()
  if (!trimmed) return ''
  const slash = trimmed.lastIndexOf('/')
  const base = slash >= 0 ? trimmed.slice(slash + 1) : trimmed
  const cleaned = base.replace(/-\d{8}$/, '')
  if (!cleaned || UUID_RE.test(cleaned) || LONG_HEX_ID_RE.test(cleaned) || HEX_SEGMENT_ID_RE.test(cleaned)) {
    return ''
  }
  return cleaned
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
  const stripped = text.replace(/^(?:\[?执行(?:器报告|回报)\]?|\[?Execut(?:ion|or) report\]?)\s*[:：\-—]?\s*/i, '')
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

const ALL_MENTION_ALIASES = new Set(['all', 'everyone', '所有人', '大家', '全体', '全体成员'])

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
  let addressedMain = false
  let addressedAll = false
  let firstMatches: SwarmTeamMember[] | null = null
  const uniqueMembers: SwarmTeamMember[] = []
  let unknownLeading = false
  for (const index of positions) {
    const rest = input.slice(index + 1)
    const token = /^([^\s，。！？、；：,.!?;:)\]）】]+)(?:[\s，。！？、；：,.!?;:)\]）】]|$)/.exec(rest)?.[1]
    if (token && ALL_MENTION_ALIASES.has(token.toLowerCase())) {
      addressedMain = true
      addressedAll = true
      continue
    }
    if (token && ['leader', 'main'].includes(token.toLowerCase())) {
      addressedMain = true
      continue
    }
    let matchedHere: SwarmTeamMember[] | null = null
    for (const [alias, matched] of ordered) {
      if (rest.startsWith(alias) && (rest.length === alias.length || /[\s，。！？、；：,.!?;:)\]）】]/.test(rest[alias.length]))) {
        matchedHere = matched
        break
      }
    }
    if (matchedHere) {
      if (!firstMatches) firstMatches = matchedHere
      for (const m of matchedHere) {
        if (!uniqueMembers.includes(m)) uniqueMembers.push(m)
      }
      continue
    }
    // Only treat an unknown leading @token as an invalid mention target so email-like mid-sentence @ doesn't break sending.
    if (index === input.search(/\S/) && token) {
      unknownLeading = true
    }
  }
  if (addressedAll) return { addressedMain: true, addressedAll: true, multi: false, matches: [] as SwarmTeamMember[] }
  if (uniqueMembers.length > 0) {
    const multi = addressedMain || (firstMatches !== null && uniqueMembers.length > firstMatches.length)
    return { addressedMain, addressedAll: false, multi, matches: multi ? uniqueMembers : firstMatches! }
  }
  if (addressedMain) return { addressedMain: true, addressedAll: false, multi: false, matches: [] as SwarmTeamMember[] }
  if (unknownLeading) return { addressedMain: false, addressedAll: false, multi: false, matches: [] as SwarmTeamMember[] }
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
