import type { WebglAddon } from '@xterm/addon-webgl'

type CreateRenderer = (onLost: () => void) => () => void

type PoolEntry = {
  isActive: () => boolean
  evict: () => void
}

export interface TerminalRendererPool {
  setLimit: (maxActive: number) => void
  size: () => number
  hasRoom: () => boolean
  /** @internal */
  _touch: (entry: PoolEntry) => void
  /** @internal */
  _remove: (entry: PoolEntry) => void
  /** @internal */
  _evict: () => void
}

// Bounded LRU pool for WebGL terminal renderers: keeps recently-used hidden tabs GPU-hot so
// switching tabs is instant without exceeding browser WebGL context caps.
export function createTerminalRendererPool(initialLimit = 6): TerminalRendererPool {
  let limit = Math.max(1, initialLimit)
  const entries = new Set<PoolEntry>()
  const evict = () => {
    for (const entry of entries) {
      if (entries.size <= limit) break
      if (entry.isActive()) continue
      entries.delete(entry)
      entry.evict()
    }
  }
  return {
    setLimit(next: number) {
      limit = Math.max(1, next)
      evict()
    },
    size: () => entries.size,
    hasRoom: () => entries.size < limit,
    _touch(entry: PoolEntry) {
      entries.delete(entry)
      entries.add(entry)
      evict()
    },
    _remove(entry: PoolEntry) {
      entries.delete(entry)
    },
    _evict: evict,
  }
}

export const sharedTerminalRendererPool = createTerminalRendererPool(6)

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
      else if (pool) pool._evict()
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
