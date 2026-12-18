export type ComposerMentionCandidate = {
  id: string
  name: string
  handle: string
  hint?: string
  executor?: string
  state?: string
  isSpecial?: boolean
}

export type ActiveMentionMatch = {
  start: number
  end: number
  query: string
}

export function activeMentionAtCursor(text: string, cursor: number): ActiveMentionMatch | null {
  const safeCursor = Math.max(0, Math.min(cursor, text.length))
  const before = text.slice(0, safeCursor)
  const match = /(?:^|[\s，。！？、；：,.!?;:([（【])@([^\s@]*)$/.exec(before)
  if (!match) return null
  const query = match[1]
  const start = safeCursor - query.length - 1
  return { start, end: safeCursor, query }
}

export function filterMentionCandidates(
  candidates: ComposerMentionCandidate[],
  query: string,
): ComposerMentionCandidate[] {
  const q = query.trim().toLowerCase()
  if (!q) return candidates
  return candidates.filter(item =>
    item.handle.toLowerCase().includes(q)
    || item.name.toLowerCase().includes(q)
    || (item.hint ? item.hint.toLowerCase().includes(q) : false),
  )
}

export function applyMentionText(
  text: string,
  candidate: ComposerMentionCandidate,
  match: ActiveMentionMatch | null,
  cursor: number,
): { nextValue: string; nextCursor: number } {
  const insertion = `@${candidate.handle} `
  if (match) {
    const before = text.slice(0, match.start)
    const after = text.slice(match.end)
    const trimmedAfter = after.startsWith(' ') ? after.slice(1) : after
    const nextValue = `${before}${insertion}${trimmedAfter}`
    return { nextValue, nextCursor: before.length + insertion.length }
  }
  const safeCursor = Math.max(0, Math.min(cursor, text.length))
  const before = text.slice(0, safeCursor)
  const after = text.slice(safeCursor)
  const needsSpace = before.length > 0 && !/\s$/.test(before)
  const prefix = needsSpace ? ' ' : ''
  const nextValue = `${before}${prefix}${insertion}${after}`
  return { nextValue, nextCursor: before.length + prefix.length + insertion.length }
}
