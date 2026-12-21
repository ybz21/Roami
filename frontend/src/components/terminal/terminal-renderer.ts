import type { WebglAddon } from '@xterm/addon-webgl'

type CreateRenderer = (onLost: () => void) => () => void

type PoolEntry = {
  isActive: () => boolean
  evict: () => void
}

export interface TerminalRendererPoolOptions {
  /** Idle TTL (ms) before an inactive WebGL renderer is evicted even when under capacity. 0 disables TTL. */
  idleReleaseMs?: number
  setTimer?: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>
  clearTimer?: (id: ReturnType<typeof setTimeout>) => void
}

export interface TerminalRendererPool {
  setLimit: (maxActive: number) => void
  size: () => number
  hasRoom: () => boolean
  /** Immediately evict every inactive WebGL renderer (e.g. when the browser tab becomes hidden). */
  releaseInactive: () => void
  /** @internal */
  _touch: (entry: PoolEntry) => void
  /** @internal */
  _deactivate: (entry: PoolEntry) => void
  /** @internal */
  _remove: (entry: PoolEntry) => void
  /** @internal */
  _evict: () => void
}

const DEFAULT_IDLE_RELEASE_MS = 15_000

// Bounded LRU pool for WebGL terminal renderers: keeps a small set of recently-used hidden tabs
// GPU-hot for a short idle window so rapid tab toggling is instant without hoarding GPU memory.
export function createTerminalRendererPool(
  initialLimit = 2,
  options: TerminalRendererPoolOptions = {},
): TerminalRendererPool {
  let limit = Math.max(1, initialLimit)
  const idleReleaseMs = options.idleReleaseMs ?? DEFAULT_IDLE_RELEASE_MS
  const setTimer = options.setTimer ?? ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer ?? ((id) => clearTimeout(id))
  const entries = new Set<PoolEntry>()
  const idleTimers = new Map<PoolEntry, ReturnType<typeof setTimeout>>()

  const cancelIdle = (entry: PoolEntry) => {
    const timer = idleTimers.get(entry)
    if (timer !== undefined) {
      clearTimer(timer)
      idleTimers.delete(entry)
    }
  }

  const dropEntry = (entry: PoolEntry) => {
    cancelIdle(entry)
    entries.delete(entry)
    entry.evict()
  }

  const evict = () => {
    for (const entry of [...entries]) {
      if (entries.size <= limit) break
      if (entry.isActive()) continue
      dropEntry(entry)
    }
  }

  const scheduleIdle = (entry: PoolEntry) => {
    cancelIdle(entry)
    if (idleReleaseMs <= 0 || !entries.has(entry) || entry.isActive()) return
    idleTimers.set(entry, setTimer(() => {
      idleTimers.delete(entry)
      if (!entries.has(entry) || entry.isActive()) return
      dropEntry(entry)
    }, idleReleaseMs))
  }

  return {
    setLimit(next: number) {
      limit = Math.max(1, next)
      evict()
    },
    size: () => entries.size,
    hasRoom: () => entries.size < limit,
    releaseInactive() {
      for (const entry of [...entries]) {
        if (entry.isActive()) continue
        dropEntry(entry)
      }
    },
    _touch(entry: PoolEntry) {
      cancelIdle(entry)
      entries.delete(entry)
      entries.add(entry)
      evict()
    },
    _deactivate(entry: PoolEntry) {
      evict()
      if (entries.has(entry)) scheduleIdle(entry)
    },
    _remove(entry: PoolEntry) {
      cancelIdle(entry)
      entries.delete(entry)
    },
    _evict: evict,
  }
}

export const sharedTerminalRendererPool = createTerminalRendererPool(2)

// Keep terminal buffers and connections alive while bounding active GPU renderers.
export function createTerminalRenderer(
  create: CreateRenderer,
  refresh: () => void,
  options?: { pool?: TerminalRendererPool },
) {
  const pool = options?.pool
  let active = false
  let disposed = false
  let generation = 0
  let release: (() => void) | undefined
  const entry: PoolEntry = {
    isActive: () => active,
    evict: () => drop(),
  }
  const drop = () => {
    generation++
    pool?._remove(entry)
    const previous = release
    release = undefined
    try { previous?.() } catch { /* DOM renderer remains available. */ }
  }
  const mount = (allowInactive = false) => {
    if ((!active && !allowInactive) || disposed) return
    if (release) {
      pool?._touch(entry)
      return
    }
    const current = ++generation
    try {
      const cleanup = create(() => {
        if (generation !== current || disposed) return
        drop()
        refresh()
      })
      if (generation !== current || disposed) {
        cleanup()
      } else {
        release = cleanup
        pool?._touch(entry)
      }
    } catch { /* Keep the DOM renderer when GPU allocation fails. */ }
  }
  return {
    setActive(next: boolean) {
      if (disposed) return
      active = next
      if (active) mount()
      else if (pool) pool._deactivate(entry)
      else drop()
    },
    warm() {
      if (disposed || release || !pool || !pool.hasRoom()) return
      mount(true)
    },
    rebuild() { drop(); mount() },
    dispose() { disposed = true; drop() },
  }
}

export function disposeTerminalWebgl(addon: WebglAddon) {
  // xterm 0.18 removes the canvas but leaves context reclamation to browser GC.
  const gl = (addon as unknown as { _renderer?: { _gl?: WebGL2RenderingContext } })._renderer?._gl
  try { addon.dispose() } finally {
    try { gl?.getExtension('WEBGL_lose_context')?.loseContext() } catch { /* Already lost. */ }
  }
}
