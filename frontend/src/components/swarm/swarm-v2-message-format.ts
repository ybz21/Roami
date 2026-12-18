import type { SwarmV2Artifact, SwarmV2Message } from './swarm-v2-api'

export type SwarmV2ReplyTarget = {
  messageId: number
  authorName: string
  excerpt: string
}

export type ParsedSwarmV2Reply = {
  quote: SwarmV2ReplyTarget | null
  content: string
}

const QUOTE_HEADER_RE = /^>\s*@([^\s(#]+)\s*(?:\(#(\d+)\))?:\s*(.+?)(?:\r?\n\r?\n|\r?\n)([\s\S]*)$/

export function formatReplyQuotePrefix(target: SwarmV2ReplyTarget): string {
  const cleanExcerpt = target.excerpt.replace(/\s+/g, ' ').trim().slice(0, 120)
  return `> @${target.authorName} (#${target.messageId}): ${cleanExcerpt}\n\n`
}

export function parseSwarmV2Reply(body: string): ParsedSwarmV2Reply {
  const match = QUOTE_HEADER_RE.exec(body)
  if (!match) return { quote: null, content: body }
  const authorName = match[1].trim()
  const messageId = match[2] ? Number.parseInt(match[2], 10) : 0
  const excerpt = match[3].trim()
  const content = match[4]
  if (!authorName || !excerpt) return { quote: null, content: body }
  return {
    quote: {
      messageId: Number.isFinite(messageId) ? messageId : 0,
      authorName,
      excerpt,
    },
    content,
  }
}

export function hasRichMarkdown(text: string): boolean {
  if (!text) return false
  return /(?:^|\n)(?:#{1,6}\s|```|>\s|[-*+]\s|\d+\.\s|\|.+\|)|\*\*[^*]+\*\*|`[^`\n]+`|!\[[^\]]*\]\([^)]+\)|\[[^\]]+\]\([^)]+\)/.test(text)
}

/**
 * Strips lightweight inline Markdown formatting for single-line plain-text previews
 * (system lines, sidebar latest message, inbox summaries, stage handoffs).
 */
export function stripInlineMarkdown(text: string): string {
  if (!text) return ''
  return text
    .replace(/(^|\r?\n)\s*(?:#{1,6}\s+|>\s*)+/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/```[^\n`]*\n?([\s\S]*?)```/g, '$1')
    .replace(/`([^`\n]+)`/g, '$1')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/(^|[^\w])__([^_]+)__(?=[^\w]|$)/g, '$1$2')
    .replace(/~~([^~]+)~~/g, '$1')
    .replace(/(^|[^\w*])\*([^*\n]+)\*(?=[^\w*]|$)/g, '$1$2')
    .replace(/\s+/g, ' ')
    .trim()
}

export function extractMentionTokens(body: string, knownHandles: Set<string>): string[] {
  const regex = /(^|[\s，。！？、；：,.!?;:([（【])(@[^\s@，。！？、；：,.!?;:)\]）】]+)/g
  const found: string[] = []
  const seen = new Set<string>()
  let match: RegExpExecArray | null
  while ((match = regex.exec(body)) !== null) {
    const token = match[2]
    const handle = token.slice(1).toLowerCase()
    const known = handle === 'all'
      || handle === 'human'
      || handle === 'main'
      || handle === '人类'
      || handle === '所有人'
      || knownHandles.has(handle)
    if (known && !seen.has(token)) {
      seen.add(token)
      found.push(token)
    }
  }
  return found
}

export function formatArtifactBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

export function resolveSwarmArtifactPath(artifactPath: string, projectDir: string): string {
  const raw = artifactPath.trim()
  if (!raw) return ''
  if (raw.startsWith('/') || /^[A-Za-z]:[\\/]/.test(raw)) return raw
  const base = projectDir.trim().replace(/\/+$/, '')
  if (!base) return raw
  return `${base}/${raw.replace(/^\/+/, '')}`
}

function normalizePosixPath(raw: string): string {
  const isAbs = raw.startsWith('/')
  const parts: string[] = []
  for (const part of raw.split('/')) {
    if (!part || part === '.') continue
    if (part === '..') {
      if (parts.length > 0 && parts[parts.length - 1] !== '..') {
        parts.pop()
      } else if (!isAbs) {
        parts.push('..')
      }
    } else {
      parts.push(part)
    }
  }
  return (isAbs ? '/' : '') + parts.join('/')
}

/**
 * Normalizes a file path to a project-relative path for `onOpenFile(relPath, projectDir)`.
 * Returns null if the target points outside `projectDir` to avoid double-joining `baseDir + '/' + absPath`.
 */
export function toProjectRelativePath(targetPath: string, projectDir: string): string | null {
  const cleaned = targetPath.trim().split('#')[0].split('?')[0].replace(/\\/g, '/')
  if (!cleaned) return null
  const normalized = normalizePosixPath(cleaned)
  if (!normalized || normalized === '/') return null

  const base = normalizePosixPath(projectDir.trim().replace(/\\/g, '/')).replace(/\/+$/, '')

  if (normalized.startsWith('/')) {
    if (!base) return null
    if (normalized === base) return null
    if (normalized.startsWith(`${base}/`)) {
      return normalized.slice(base.length + 1) || null
    }
    return null
  }

  if (normalized === '..' || normalized.startsWith('../')) return null
  return normalized.replace(/^\/+/, '') || null
}

export function artifactBaseName(artifactPath: string): string {
  const normalized = artifactPath.replace(/\\/g, '/')
  const idx = normalized.lastIndexOf('/')
  return idx >= 0 ? normalized.slice(idx + 1) || normalized : normalized
}

export function matchArtifactsForMessage(
  msg: SwarmV2Message,
  artifacts: SwarmV2Artifact[],
): SwarmV2Artifact[] {
  if (!artifacts.length || !msg.body) return []
  const body = msg.body
  const matched: SwarmV2Artifact[] = []
  for (const artifact of artifacts) {
    if (!artifact.path) continue
    if (body.includes(artifact.path)) {
      matched.push(artifact)
      continue
    }
    const base = artifactBaseName(artifact.path)
    if (base.length >= 6 && body.includes(base) && (!artifact.memberId || artifact.memberId === msg.authorMemberId)) {
      matched.push(artifact)
    }
  }
  return matched
}

export function isDirectRelayMessage(msg: SwarmV2Message): boolean {
  return msg.kind === 'direct' || Boolean(msg.recipientMemberId)
}

export function isCompactSystemMessage(msg: SwarmV2Message): boolean {
  return msg.kind === 'tick' || msg.kind === 'cron' || msg.kind === 'system'
}

export function memberInitial(name: string): string {
  const trimmed = name.trim()
  if (!trimmed) return '?'
  return trimmed.slice(0, 1).toUpperCase()
}
