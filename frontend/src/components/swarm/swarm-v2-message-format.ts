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

// Matches Windows drive paths (e.g. C:\new or C:\Users\notes.txt), escaped \\r\\n / \\n, or literal \r\n / \n.
const LITERAL_NEWLINE_TOKEN_RE =
  /(?<![A-Za-z0-9_])[A-Za-z]:\\[^\s\\]+(?:\\(?![rn](?:[\s\u4e00-\u9fff]|$))[^\s\\]+)*|\\\\r\\\\n|\\\\n|\\r\\n|\\n/g

function parseFenceOpening(trimmedLine: string): { char: string; len: number } | null {
  const match = /^(`{3,}|~{3,})(.*)$/.exec(trimmedLine)
  if (!match) return null
  const fence = match[1]
  const fenceChar = fence[0]
  const rest = match[2]
  // CommonMark: backtick fence info strings cannot contain backticks (so ```foo``` is inline code).
  // Likewise treat single-line closed tilde spans (~~~foo~~~) as non-fenced.
  if (fenceChar === '`' && rest.includes('`')) return null
  if (fenceChar === '~' && rest.includes(fence)) return null
  return { char: fenceChar, len: fence.length }
}

function replaceLiteralNewlinesInPlain(segment: string): string {
  if (!segment.includes('\\')) return segment
  return segment.replace(LITERAL_NEWLINE_TOKEN_RE, token => {
    if (token === '\\r\\n' || token === '\\n') return '\n'
    return token
  })
}

/**
 * Normalizes Swarm message bodies by restoring literal `\n` / `\r\n` escape sequences
 * (commonly passed through CLI flags) into real newlines, while preserving fenced code blocks,
 * inline backtick code spans, escaped `\\n`, and Windows drive paths such as `C:\new`.
 */
export function normalizeSwarmMessageBody(raw: string): string {
  if (!raw) return ''
  const unified = raw.replace(/\r\n?/g, '\n')
  if (!unified.includes('\\')) return unified

  const out: string[] = []
  let i = 0
  let plainStart = 0
  const len = unified.length

  const flushPlain = (end: number) => {
    if (end > plainStart) {
      out.push(replaceLiteralNewlinesInPlain(unified.slice(plainStart, end)))
    }
  }

  while (i < len) {
    // Check for fenced code block at start of line: ``` or ~~~
    const atLineStart = i === 0 || unified[i - 1] === '\n'
    if (atLineStart) {
      let lineEnd = unified.indexOf('\n', i)
      const openLine = lineEnd === -1 ? unified.slice(i) : unified.slice(i, lineEnd)
      const fence = parseFenceOpening(openLine.trim())
      if (fence) {
        if (lineEnd === -1) {
          flushPlain(i)
          out.push(unified.slice(i))
          plainStart = len
          break
        }
        // Scan subsequent lines for matching closing fence
        let scan = lineEnd + 1
        let blockEnd = len
        while (scan < len) {
          let nextNl = unified.indexOf('\n', scan)
          if (nextNl === -1) nextNl = len
          const line = unified.slice(scan, nextNl)
          const trimmed = line.trim()
          if (
            trimmed.length >= fence.len
            && trimmed[0] === fence.char
            && trimmed.split('').every(ch => ch === fence.char)
          ) {
            blockEnd = nextNl < len ? nextNl + 1 : len
            break
          }
          scan = nextNl + 1
        }
        flushPlain(i)
        out.push(unified.slice(i, blockEnd))
        i = blockEnd
        plainStart = blockEnd
        continue
      }
    }

    // Check for inline code span (`...` or ``...``); terminate matching at paragraph break (\n\n)
    if (unified[i] === '`') {
      let tickLen = 1
      while (i + tickLen < len && unified[i + tickLen] === '`') tickLen++
      const closingNeedle = '`'.repeat(tickLen)
      const paraBreak = unified.indexOf('\n\n', i + tickLen)
      const searchLimit = paraBreak === -1 ? len : paraBreak
      let searchFrom = i + tickLen
      let closeIdx = -1
      while (searchFrom < searchLimit) {
        const idx = unified.indexOf(closingNeedle, searchFrom)
        if (idx === -1 || idx + tickLen > searchLimit) break
        const beforeOk = idx === i + tickLen || unified[idx - 1] !== '`'
        const afterOk = idx + tickLen >= len || unified[idx + tickLen] !== '`'
        if (beforeOk && afterOk) {
          closeIdx = idx
          break
        }
        searchFrom = idx + 1
      }
      if (closeIdx !== -1) {
        flushPlain(i)
        const spanEnd = closeIdx + tickLen
        out.push(unified.slice(i, spanEnd))
        i = spanEnd
        plainStart = spanEnd
        continue
      }
      i += tickLen
      continue
    }

    i++
  }

  flushPlain(len)
  return out.join('')
}

function isMarkdownStructuralLine(line: string): boolean {
  const trimmed = line.trim()
  if (!trimmed) return true
  if (parseFenceOpening(trimmed)) return true
  if (/^#{1,6}\s/.test(trimmed)) return true
  if (/^>/.test(trimmed)) return true
  if (/^(?:[-*+]|\d+\.)\s/.test(trimmed)) return true
  if (/^\|/.test(trimmed) || /^:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)+$/.test(trimmed)) return true
  if (/^(?:[-*_]\s*){3,}$/.test(trimmed)) return true
  return false
}

/**
 * Prepares Swarm Markdown text for `<Markdown>` rendering:
 * 1) Restores literal `\n` escapes via `normalizeSwarmMessageBody`.
 * 2) Preserves single line breaks in regular prose paragraphs by adding GFM hard-break
 *    trailing spaces (`  \n`), without touching fenced code blocks, tables, headings,
 *    lists, or blockquotes.
 */
export function formatSwarmMarkdownForDisplay(raw: string): string {
  const normalized = normalizeSwarmMessageBody(raw)
  if (!normalized.includes('\n')) return normalized

  const lines = normalized.split('\n')
  const result: string[] = []
  let activeFence: { char: string; len: number } | null = null

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()

    if (activeFence) {
      result.push(line)
      if (
        trimmed.length >= activeFence.len
        && trimmed[0] === activeFence.char
        && trimmed.split('').every(ch => ch === activeFence.char)
      ) {
        activeFence = null
      }
      continue
    }

    const fence = parseFenceOpening(trimmed)
    if (fence) {
      activeFence = fence
      result.push(line)
      continue
    }

    const nextLine = i + 1 < lines.length ? lines[i + 1] : null
    const shouldHardBreak =
      nextLine !== null
      && !isMarkdownStructuralLine(line)
      && !isMarkdownStructuralLine(nextLine)
      && !line.endsWith('  ')
      && !line.endsWith('\\')

    result.push(shouldHardBreak ? `${line}  ` : line)
  }

  return result.join('\n')
}

export function formatReplyQuotePrefix(target: SwarmV2ReplyTarget): string {
  const cleanExcerpt = target.excerpt.replace(/\s+/g, ' ').trim().slice(0, 120)
  return `> @${target.authorName} (#${target.messageId}): ${cleanExcerpt}\n\n`
}

export function parseSwarmV2Reply(body: string): ParsedSwarmV2Reply {
  const normalized = normalizeSwarmMessageBody(body)
  const match = QUOTE_HEADER_RE.exec(normalized)
  if (!match) return { quote: null, content: normalized }
  const authorName = match[1].trim()
  const messageId = match[2] ? Number.parseInt(match[2], 10) : 0
  const excerpt = match[3].trim()
  const content = match[4]
  if (!authorName || !excerpt) return { quote: null, content: normalized }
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
  return normalizeSwarmMessageBody(text)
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
