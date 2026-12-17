import { readPersisted, writePersisted, type ViewStateScope } from '../../workspace-state'

const KEY_PREFIX = 'roami.files.page:'
const MAX_HISTORY = 50
const MAX_TABS = 50
const SORT_KEYS = new Set(['name', 'kind', 'mtime', 'ctime', 'size'] as const)

type SortKey = 'name' | 'kind' | 'mtime' | 'ctime' | 'size'
type Group = 'A' | 'B'

export interface FilesPageMemory {
  path?: string
  history?: string[]
  histIdx?: number
  showHidden?: boolean
  sortKey?: SortKey
  view?: string | null
  mobileFile?: string | null
  treeOpen?: boolean
  filesA?: string[]
  filesB?: string[]
  activeA?: string | null
  activeB?: string | null
  focus?: Group
  swapped?: boolean
}

const TRACKED_SCOPE_KEYS = [
  'browser.path',
  'browser.history',
  'browser.histIdx',
  'browser.showHidden',
  'browser.sortKey',
  'browser.view',
  'mobileFile',
  'workspace.treeOpen',
  'workspace.filesA',
  'workspace.filesB',
  'workspace.activeA',
  'workspace.activeB',
  'workspace.focus',
  'workspace.swapped',
] as const

export function filesPageMemoryKey(nodeId: string | null): string {
  return `${KEY_PREFIX}${JSON.stringify(nodeId)}`
}

function uniquePaths(value: unknown): string[] | undefined {
  if (!Array.isArray(value)) return undefined
  const out: string[] = []
  const seen = new Set<string>()
  for (const item of value) {
    if (typeof item !== 'string' || !item || seen.has(item)) continue
    seen.add(item)
    out.push(item)
    if (out.length >= MAX_TABS) break
  }
  return out
}

function sanitizeHistory(rawHistory: unknown, rawIdx: unknown): { history: string[]; histIdx: number } | null {
  if (!Array.isArray(rawHistory) || rawHistory.length === 0) return null
  const entries = rawHistory.filter((item): item is string => typeof item === 'string')
  if (entries.length === 0) return null
  let idx = typeof rawIdx === 'number' && Number.isInteger(rawIdx) ? rawIdx : entries.length - 1
  idx = Math.max(0, Math.min(entries.length - 1, idx))
  if (entries.length > MAX_HISTORY) {
    const drop = entries.length - MAX_HISTORY
    const trimmed = entries.slice(drop)
    return { history: trimmed, histIdx: Math.max(0, Math.min(trimmed.length - 1, idx - drop)) }
  }
  return { history: entries, histIdx: idx }
}

function sanitizeMemory(raw: unknown): FilesPageMemory | null {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null
  const rec = raw as Record<string, unknown>
  const out: FilesPageMemory = {}

  if (typeof rec.path === 'string') out.path = rec.path
  const hist = sanitizeHistory(rec.history, rec.histIdx)
  if (hist) {
    out.history = hist.history
    out.histIdx = hist.histIdx
  }
  if (typeof rec.showHidden === 'boolean') out.showHidden = rec.showHidden
  if (typeof rec.sortKey === 'string' && SORT_KEYS.has(rec.sortKey as SortKey)) out.sortKey = rec.sortKey as SortKey
  if (rec.view === null || typeof rec.view === 'string') out.view = typeof rec.view === 'string' ? rec.view : null
  if (rec.mobileFile === null || typeof rec.mobileFile === 'string') out.mobileFile = typeof rec.mobileFile === 'string' ? rec.mobileFile : null
  if (typeof rec.treeOpen === 'boolean') out.treeOpen = rec.treeOpen

  const filesA = uniquePaths(rec.filesA)
  if (filesA) {
    out.filesA = filesA
    const activeA = typeof rec.activeA === 'string' && filesA.includes(rec.activeA) ? rec.activeA : (filesA[0] ?? null)
    out.activeA = rec.activeA === null ? null : activeA
  }
  const filesB = uniquePaths(rec.filesB)
  if (filesB) {
    out.filesB = filesB
    const activeB = typeof rec.activeB === 'string' && filesB.includes(rec.activeB) ? rec.activeB : (filesB[0] ?? null)
    out.activeB = rec.activeB === null ? null : activeB
  }
  if (rec.focus === 'A' || rec.focus === 'B') {
    out.focus = rec.focus === 'B' && (out.filesB?.length ?? 0) > 0 ? 'B' : 'A'
  }
  if (typeof rec.swapped === 'boolean') out.swapped = rec.swapped

  return out
}

export function loadFilesPageMemory(persistKey: string): FilesPageMemory | null {
  const raw = readPersisted(persistKey)
  if (!raw) return null
  try {
    return sanitizeMemory(JSON.parse(raw))
  } catch {
    return null
  }
}

export function hydrateFilesPageScope(scope: ViewStateScope, persistKey: string): void {
  const saved = loadFilesPageMemory(persistKey)
  if (!saved) return
  if (saved.path !== undefined) scope.initialize('browser.path', saved.path)
  if (saved.history !== undefined) scope.initialize('browser.history', saved.history)
  if (saved.histIdx !== undefined) scope.initialize('browser.histIdx', saved.histIdx)
  if (saved.showHidden !== undefined) scope.initialize('browser.showHidden', saved.showHidden)
  if (saved.sortKey !== undefined) scope.initialize('browser.sortKey', saved.sortKey)
  if (saved.view !== undefined) scope.initialize('browser.view', saved.view)
  if (saved.mobileFile !== undefined) scope.initialize('mobileFile', saved.mobileFile)
  if (saved.treeOpen !== undefined) scope.initialize('workspace.treeOpen', saved.treeOpen)
  if (saved.filesA !== undefined) scope.initialize('workspace.filesA', saved.filesA)
  if (saved.filesB !== undefined) scope.initialize('workspace.filesB', saved.filesB)
  if (saved.activeA !== undefined) scope.initialize('workspace.activeA', saved.activeA)
  if (saved.activeB !== undefined) scope.initialize('workspace.activeB', saved.activeB)
  if (saved.focus !== undefined) scope.initialize('workspace.focus', saved.focus)
  if (saved.swapped !== undefined) scope.initialize('workspace.swapped', saved.swapped)
}

function readScopeSnapshot(scope: ViewStateScope): FilesPageMemory | null {
  let hasAny = false
  const raw: Record<string, unknown> = {}
  const pick = (scopeKey: (typeof TRACKED_SCOPE_KEYS)[number], field: keyof FilesPageMemory) => {
    if (!scope.has(scopeKey)) return
    hasAny = true
    raw[field] = scope.get(scopeKey)
  }
  pick('browser.path', 'path')
  pick('browser.history', 'history')
  pick('browser.histIdx', 'histIdx')
  pick('browser.showHidden', 'showHidden')
  pick('browser.sortKey', 'sortKey')
  pick('browser.view', 'view')
  pick('mobileFile', 'mobileFile')
  pick('workspace.treeOpen', 'treeOpen')
  pick('workspace.filesA', 'filesA')
  pick('workspace.filesB', 'filesB')
  pick('workspace.activeA', 'activeA')
  pick('workspace.activeB', 'activeB')
  pick('workspace.focus', 'focus')
  pick('workspace.swapped', 'swapped')
  if (!hasAny) return null
  return sanitizeMemory(raw)
}

function hasNonDefaultState(snapshot: FilesPageMemory): boolean {
  return Boolean(
    snapshot.path ||
    (snapshot.history && snapshot.history.some(Boolean)) ||
    snapshot.showHidden ||
    (snapshot.sortKey && snapshot.sortKey !== 'name') ||
    snapshot.view ||
    snapshot.mobileFile ||
    snapshot.treeOpen === false ||
    (snapshot.filesA && snapshot.filesA.length > 0) ||
    (snapshot.filesB && snapshot.filesB.length > 0) ||
    snapshot.swapped,
  )
}

export function subscribeFilesPageMemory(scope: ViewStateScope, persistKey: string): () => void {
  let lastSerialized = readPersisted(persistKey)
  const sync = (forceIfExisting: boolean) => {
    const snapshot = readScopeSnapshot(scope)
    if (!snapshot) return
    if (!forceIfExisting && lastSerialized === null && !hasNonDefaultState(snapshot)) return
    const serialized = JSON.stringify(snapshot)
    if (serialized === lastSerialized) return
    lastSerialized = serialized
    writePersisted(persistKey, serialized)
  }
  // Flush any state mutations produced during child mount effects (e.g. OPEN_FILE_INTENT).
  sync(false)
  const stops = TRACKED_SCOPE_KEYS.map((key) => scope.subscribe(key, () => sync(true)))
  return () => {
    for (const stop of stops) stop()
  }
}
