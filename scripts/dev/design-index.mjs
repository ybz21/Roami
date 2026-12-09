#!/usr/bin/env node
/**
 * Deterministic generator & verifier for docs/design/README.md.
 *
 * Eliminates the merge-conflict hotspot where every feature PR had to hand-edit
 * line 11 of docs/design/README.md. Each docs/design/YYYYMMDD-topic/README.md is
 * the source of truth; this script synchronizes the dated archive table cleanly.
 *
 * Usage:
 *   node scripts/dev/design-index.mjs --write [--root <repoRoot>]
 *   node scripts/dev/design-index.mjs --check [--root <repoRoot>]
 *   node scripts/dev/design-index.mjs --json  [--root <repoRoot>]
 */
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'

export const BEGIN_MARKER = '<!-- BEGIN:DESIGN-INDEX -->'
export const END_MARKER = '<!-- END:DESIGN-INDEX -->'
const DATED_DIR_RE = /^(\d{8})-(.+)$/
const SUMMARY_TAG_RE = /<!--\s*design-summary\s*:\s*([\s\S]*?)\s*-->/i
const TABLE_HEADER = '| 主题 | 设计入口 | 内容 |\n| --- | --- | --- |'

function escapeCell(text) {
  return String(text || '')
    .replace(/\r?\n/g, ' ')
    .replace(/\s+/g, ' ')
    .replace(/\|/g, '\\|')
    .trim()
}

function splitMarkdownRow(line) {
  const trimmed = line.trim()
  if (!trimmed.startsWith('|') || !trimmed.endsWith('|')) return null
  const inner = trimmed.slice(1, -1)
  const cells = []
  let current = ''
  for (let i = 0; i < inner.length; i++) {
    const ch = inner[i]
    if (ch === '\\' && inner[i + 1] === '|') {
      current += '\\|'
      i++
      continue
    }
    if (ch === '|') {
      cells.push(current.trim())
      current = ''
      continue
    }
    current += ch
  }
  cells.push(current.trim())
  return cells
}

/**
 * Parse existing dated archive rows so curated historical titles, link labels,
 * and summaries are preserved across regenerations.
 */
export function parseExistingRows(readmeText) {
  const rows = new Map()
  for (const line of readmeText.split(/\r?\n/)) {
    const cells = splitMarkdownRow(line)
    if (!cells || cells.length < 3) continue
    const linkMatch = cells[1].match(/^\[([^\]]+)\]\(([^)/]+)\/README\.md\)$/)
    if (!linkMatch) continue
    const dirName = linkMatch[2]
    if (!DATED_DIR_RE.test(dirName)) continue
    if (!rows.has(dirName)) {
      rows.set(dirName, {
        title: cells[0],
        linkLabel: linkMatch[1],
        summary: cells[2],
      })
    }
  }
  return rows
}

/**
 * Extract title and optional summary from a topic README.md.
 */
export function extractTopicMetadata(dirName, content) {
  const lines = content.split(/\r?\n/)
  let title = ''
  let headingLineIndex = -1
  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^#\s+(.+?)\s*$/)
    if (m) {
      title = m[1].replace(/`/g, '').trim()
      headingLineIndex = i
      break
    }
  }
  if (!title) {
    const slugMatch = dirName.match(DATED_DIR_RE)
    title = slugMatch ? slugMatch[2] : dirName
  }

  let explicitSummary = ''
  const tagMatch = content.match(SUMMARY_TAG_RE)
  if (tagMatch) {
    explicitSummary = escapeCell(tagMatch[1])
  }

  let fallbackSummary = ''
  if (!explicitSummary) {
    const paragraph = []
    let inFence = false
    for (let i = headingLineIndex + 1; i < lines.length; i++) {
      const raw = lines[i]
      const trimmed = raw.trim()
      if (trimmed.startsWith('```')) {
        inFence = !inFence
        continue
      }
      if (inFence) continue
      if (!trimmed) {
        if (paragraph.length > 0) break
        continue
      }
      if (
        trimmed.startsWith('#') ||
        trimmed.startsWith('>') ||
        trimmed.startsWith('|') ||
        trimmed.startsWith('---') ||
        trimmed.startsWith('<!--') ||
        trimmed.startsWith('- ') ||
        trimmed.startsWith('* ')
      ) {
        if (paragraph.length > 0) break
        continue
      }
      paragraph.push(trimmed)
    }
    if (paragraph.length > 0) {
      const joined = paragraph.join(' ').replace(/\s+/g, ' ').trim()
      fallbackSummary = joined.length > 120 ? joined.slice(0, 117).trimEnd() + '…' : joined
      fallbackSummary = escapeCell(fallbackSummary)
    }
  }

  return {
    title: escapeCell(title),
    explicitSummary,
    fallbackSummary,
  }
}

function compareEntries(a, b) {
  if (a.date !== b.date) return a.date < b.date ? 1 : -1
  if (a.dir !== b.dir) return a.dir < b.dir ? 1 : -1
  return 0
}

export function collectDesignEntries(rootDir) {
  const designDir = path.join(rootDir, 'docs', 'design')
  const readmePath = path.join(designDir, 'README.md')
  const existingText = existsSync(readmePath) ? readFileSync(readmePath, 'utf8') : ''
  const existingRows = parseExistingRows(existingText)

  const dirs = readdirSync(designDir, { withFileTypes: true })
    .filter(entry => entry.isDirectory() && DATED_DIR_RE.test(entry.name))
    .map(entry => entry.name)

  const entries = []
  for (const dirName of dirs) {
    const topicReadme = path.join(designDir, dirName, 'README.md')
    if (!existsSync(topicReadme)) continue
    const content = readFileSync(topicReadme, 'utf8')
    const meta = extractTopicMetadata(dirName, content)
    const prev = existingRows.get(dirName)
    const date = dirName.slice(0, 8)
    entries.push({
      date,
      dir: dirName,
      title: prev?.title || meta.title,
      linkLabel: prev?.linkLabel || dirName,
      summary: meta.explicitSummary || (prev ? prev.summary : meta.fallbackSummary),
    })
  }

  entries.sort(compareEntries)
  return entries
}

export function renderDesignTable(entries) {
  const lines = [TABLE_HEADER]
  for (const entry of entries) {
    const summaryCell = entry.summary ? ` ${entry.summary} ` : ' '
    lines.push(`| ${entry.title} | [${entry.linkLabel}](${entry.dir}/README.md) |${summaryCell}|`)
  }
  return lines.join('\n')
}

export function syncDesignReadmeText(readmeText, entries) {
  const generatedBlock = `${BEGIN_MARKER}\n${renderDesignTable(entries)}\n${END_MARKER}`
  const beginIdx = readmeText.indexOf(BEGIN_MARKER)
  const endIdx = readmeText.indexOf(END_MARKER)
  if (beginIdx !== -1 && endIdx !== -1 && endIdx > beginIdx) {
    return (
      readmeText.slice(0, beginIdx) +
      generatedBlock +
      readmeText.slice(endIdx + END_MARKER.length)
    )
  }

  const sectionRe = /(## 按日期归档\r?\n\r?\n)\| 主题 \| 设计入口 \| 内容 \|\r?\n\| --- \| --- \| --- \|\r?\n(?:\|[^\n]*\r?\n)*/
  if (!sectionRe.test(readmeText)) {
    throw new Error('Could not locate "## 按日期归档" table or design-index markers in docs/design/README.md')
  }
  return readmeText.replace(sectionRe, `$1${generatedBlock}\n`)
}

export function runSync({ rootDir, mode }) {
  const readmePath = path.join(rootDir, 'docs', 'design', 'README.md')
  const current = readFileSync(readmePath, 'utf8')
  const entries = collectDesignEntries(rootDir)
  const next = syncDesignReadmeText(current, entries)
  const changed = current !== next

  if (mode === 'json') {
    return { ok: true, changed, count: entries.length, entries }
  }
  if (mode === 'write') {
    if (changed) writeFileSync(readmePath, next, 'utf8')
    return { ok: true, changed, count: entries.length }
  }
  if (mode === 'check') {
    return { ok: !changed, changed, count: entries.length }
  }
  throw new Error(`Unsupported mode: ${mode}`)
}

function parseArgs(argv) {
  let mode = ''
  let rootDir = process.cwd()
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === '--write') mode = 'write'
    else if (arg === '--check') mode = 'check'
    else if (arg === '--json') mode = 'json'
    else if (arg === '--root') {
      rootDir = path.resolve(argv[++i] || '')
    } else {
      throw new Error(`Unknown argument: ${arg}`)
    }
  }
  if (!mode) {
    throw new Error('Usage: node scripts/dev/design-index.mjs --write|--check|--json [--root <dir>]')
  }
  return { mode, rootDir }
}

if (import.meta.url === `file://${process.argv[1]}`) {
  try {
    const { mode, rootDir } = parseArgs(process.argv.slice(2))
    const result = runSync({ rootDir, mode })
    if (mode === 'json') {
      console.log(JSON.stringify(result.entries, null, 2))
    } else if (mode === 'write') {
      console.log(
        result.changed
          ? `Updated docs/design/README.md (${result.count} dated entries).`
          : `docs/design/README.md already up to date (${result.count} dated entries).`,
      )
    } else if (!result.ok) {
      console.error(
        `docs/design/README.md is out of sync with docs/design/YYYYMMDD-*/README.md (${result.count} entries). Run: node scripts/dev/design-index.mjs --write`,
      )
      process.exit(1)
    } else {
      console.log(`docs/design/README.md is in sync (${result.count} dated entries).`)
    }
  } catch (err) {
    console.error(err instanceof Error ? err.message : String(err))
    process.exit(1)
  }
}
