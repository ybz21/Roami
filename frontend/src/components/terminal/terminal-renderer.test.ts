import { describe, expect, it, vi } from 'vitest'
import type { WebglAddon } from '@xterm/addon-webgl'
import { createTerminalRenderer, createTerminalRendererPool, disposeTerminalWebgl, type TerminalRendererPool } from './terminal-renderer'

function fixture(pool?: TerminalRendererPool) {
  const releases: ReturnType<typeof vi.fn>[] = []
  const losses: (() => void)[] = []
  const create = vi.fn((lost: () => void) => {
    const release = vi.fn()
    releases.push(release)
    losses.push(lost)
    return release
  })
  const refresh = vi.fn()
  return { renderer: createTerminalRenderer(create, refresh, pool ? { pool } : undefined), create, refresh, releases, losses }
}

describe('terminal renderer lifetime', () => {
  it('allocates only the visible renderer among 32 open terminals', () => {
    const terminals = Array.from({ length: 32 }, () => fixture())
    terminals.forEach((t, i) => t.renderer.setActive(i === 0))
    expect(terminals.reduce((n, t) => n + t.create.mock.calls.length, 0)).toBe(1)
    terminals[0].renderer.setActive(false)
    terminals[31].renderer.setActive(true)
    expect(terminals[0].releases[0]).toHaveBeenCalledTimes(1)
    expect(terminals[31].create).toHaveBeenCalledTimes(1)
    terminals.forEach(t => t.renderer.dispose())
  })

  it('does not reallocate on repeated activation or create a hidden renderer on rebuild', () => {
    const t = fixture()
    t.renderer.rebuild()
    expect(t.create).not.toHaveBeenCalled()
    t.renderer.setActive(true)
    t.renderer.setActive(true)
    expect(t.create).toHaveBeenCalledTimes(1)
    t.renderer.setActive(false)
    t.renderer.rebuild()
    expect(t.create).toHaveBeenCalledTimes(1)
  })

  it('falls back after context loss without competing to recreate GPU contexts', () => {
    const t = fixture()
    t.renderer.setActive(true)
    t.losses[0]()
    expect(t.releases[0]).toHaveBeenCalledTimes(1)
    expect(t.refresh).toHaveBeenCalledTimes(1)
    expect(t.create).toHaveBeenCalledTimes(1)
    t.renderer.rebuild()
    expect(t.create).toHaveBeenCalledTimes(2)
  })

  it('ignores delayed loss callbacks from an old renderer', () => {
    const t = fixture()
    t.renderer.setActive(true)
    t.renderer.rebuild()
    t.losses[0]()
    expect(t.releases[1]).not.toHaveBeenCalled()
    expect(t.refresh).not.toHaveBeenCalled()
    t.renderer.dispose()
    t.losses[1]()
    t.renderer.setActive(true)
    t.renderer.rebuild()
    expect(t.releases[1]).toHaveBeenCalledTimes(1)
    expect(t.create).toHaveBeenCalledTimes(2)
  })

  it('contains GPU allocation and cleanup failures', () => {
    const t = createTerminalRenderer(() => { throw new Error('GPU unavailable') }, vi.fn())
    expect(() => t.setActive(true)).not.toThrow()
    const other = createTerminalRenderer(() => () => { throw new Error('lost') }, vi.fn())
    other.setActive(true)
    expect(() => other.dispose()).not.toThrow()
  })

  it('releases a renderer that loses its context during allocation', () => {
    const release = vi.fn()
    const t = createTerminalRenderer(lost => { lost(); return release }, vi.fn())
    t.setActive(true)
    expect(release).toHaveBeenCalledTimes(1)
    t.dispose()
    expect(release).toHaveBeenCalledTimes(1)
  })
})

describe('eager WebGL reclamation', () => {
  it.each([false, true])('reclaims the context even when addon disposal throws: %s', fail => {
    const loseContext = vi.fn()
    const dispose = vi.fn(() => { if (fail) throw new Error('dispose failed') })
    const addon = { dispose, _renderer: { _gl: { getExtension: vi.fn(() => ({ loseContext })) } } }
    try { disposeTerminalWebgl(addon as unknown as WebglAddon) } catch { /* asserted below */ }
    expect(dispose).toHaveBeenCalledTimes(1)
    expect(loseContext).toHaveBeenCalledTimes(1)
    expect(dispose.mock.invocationCallOrder[0]).toBeLessThan(loseContext.mock.invocationCallOrder[0])
  })
})

describe('bounded LRU WebGL pool', () => {
  it('keeps recent hidden tabs warm across tab switches and evicts LRU beyond capacity', () => {
    const pool = createTerminalRendererPool(3)
    const tabs = Array.from({ length: 5 }, () => fixture(pool))

    // Visit tabs 0, 1, 2: all stay warm within capacity 3.
    tabs[0].renderer.setActive(true)
    tabs[0].renderer.setActive(false)
    tabs[1].renderer.setActive(true)
    tabs[1].renderer.setActive(false)
    tabs[2].renderer.setActive(true)
    expect(pool.size()).toBe(3)
    expect(tabs[0].releases[0]).not.toHaveBeenCalled()
    expect(tabs[1].releases[0]).not.toHaveBeenCalled()

    // Switching back to tab 0 reuses its warm WebGL context with zero reallocations.
    tabs[2].renderer.setActive(false)
    tabs[0].renderer.setActive(true)
    expect(tabs[0].create).toHaveBeenCalledTimes(1)
    expect(tabs[0].releases[0]).not.toHaveBeenCalled()

    // Opening tab 3 evicts LRU inactive tab 1 (tab 0 was touched more recently).
    tabs[0].renderer.setActive(false)
    tabs[3].renderer.setActive(true)
    expect(pool.size()).toBe(3)
    expect(tabs[1].releases[0]).toHaveBeenCalledTimes(1)
    expect(tabs[0].releases[0]).not.toHaveBeenCalled()
    expect(tabs[2].releases[0]).not.toHaveBeenCalled()

    // Never evicts active renderers even when multiple split panes exceed limit.
    tabs[4].renderer.setActive(true)
    expect(pool.size()).toBe(3)
    expect(tabs[2].releases[0]).toHaveBeenCalledTimes(1)
    expect(tabs[3].releases[0]).not.toHaveBeenCalled()
    expect(tabs[4].releases[0]).not.toHaveBeenCalled()

    // Lowering the limit evicts oldest inactive immediately.
    pool.setLimit(2)
    expect(pool.size()).toBe(2)
    expect(tabs[0].releases[0]).toHaveBeenCalledTimes(1)

    tabs.forEach(t => t.renderer.dispose())
    expect(pool.size()).toBe(0)
  })

  it('prewarms inactive tabs only while pool has spare capacity and never evicts existing entries', () => {
    const pool = createTerminalRendererPool(2)
    const tabs = Array.from({ length: 4 }, () => fixture(pool))

    tabs[0].renderer.setActive(true)
    tabs[1].renderer.warm()
    tabs[2].renderer.warm() // pool is full (2/2), so tab 2 stays on DOM without evicting tab 0 or 1
    expect(pool.size()).toBe(2)
    expect(tabs[0].create).toHaveBeenCalledTimes(1)
    expect(tabs[1].create).toHaveBeenCalledTimes(1)
    expect(tabs[2].create).not.toHaveBeenCalled()
    expect(tabs[0].releases[0]).not.toHaveBeenCalled()
    expect(tabs[1].releases[0]).not.toHaveBeenCalled()

    // Activating tab 1 reuses its prewarmed WebGL context immediately.
    tabs[0].renderer.setActive(false)
    tabs[1].renderer.setActive(true)
    expect(tabs[1].create).toHaveBeenCalledTimes(1)

    tabs.forEach(t => t.renderer.dispose())
  })

  it('evicts inactive renderers after idleReleaseMs and cancels eviction if reactivated in time', () => {
    vi.useFakeTimers()
    try {
      const pool = createTerminalRendererPool(2, { idleReleaseMs: 15_000 })
      const a = fixture(pool)
      const b = fixture(pool)

      a.renderer.setActive(true)
      a.renderer.setActive(false)
      b.renderer.setActive(true)
      expect(pool.size()).toBe(2)

      // Reactivating a before TTL cancels its idle timer.
      vi.advanceTimersByTime(10_000)
      b.renderer.setActive(false)
      a.renderer.setActive(true)
      vi.advanceTimersByTime(10_000)
      expect(a.releases[0]).not.toHaveBeenCalled()
      expect(b.releases[0]).not.toHaveBeenCalled()

      // b stays inactive past 15s and is evicted automatically.
      vi.advanceTimersByTime(5_000)
      expect(b.releases[0]).toHaveBeenCalledTimes(1)
      expect(pool.size()).toBe(1)

      a.renderer.dispose()
      b.renderer.dispose()
    } finally {
      vi.useRealTimers()
    }
  })

  it('releaseInactive immediately drops all inactive contexts while keeping active ones', () => {
    const pool = createTerminalRendererPool(3, { idleReleaseMs: 0 })
    const a = fixture(pool)
    const b = fixture(pool)

    a.renderer.setActive(true)
    a.renderer.setActive(false)
    b.renderer.setActive(true)
    expect(pool.size()).toBe(2)

    pool.releaseInactive()
    expect(a.releases[0]).toHaveBeenCalledTimes(1)
    expect(b.releases[0]).not.toHaveBeenCalled()
    expect(pool.size()).toBe(1)

    b.renderer.setActive(false)
    pool.releaseInactive()
    expect(b.releases[0]).toHaveBeenCalledTimes(1)
    expect(pool.size()).toBe(0)

    a.renderer.dispose()
    b.renderer.dispose()
  })
})
