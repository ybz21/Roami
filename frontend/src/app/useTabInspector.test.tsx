// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { rememberTabInspector } from '../components/shell/tab-inspector-memory'
import { useTabInspector } from './useTabInspector'

function jsonResponse(body: unknown) {
  return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
}

async function freshWorkspaceModules() {
  vi.resetModules()
  const prefs = await import('../preferences')
  const layout = await import('../components/shell/useWorkspaceLayout')
  const tabInspector = await import('./useTabInspector')
  return { ...prefs, ...layout, ...tabInspector }
}

describe('useTabInspector', () => {
  beforeEach(() => {
    localStorage.clear()
    window.innerWidth = 1920
    vi.stubGlobal('matchMedia', vi.fn((q: string) => ({
      matches: q.includes('min-width'),
      addEventListener: vi.fn(), removeEventListener: vi.fn(),
      addListener: vi.fn(), removeListener: vi.fn(),
    })))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('defaults a newly created session to collapsed even when the previous session had the right panel open', () => {
    let collapsed = false
    const setInspectorCollapsed = vi.fn((next: boolean) => { collapsed = next })
    rememberTabInspector('s:sess-a', { collapsed: false, panel: 'git' })

    const { result, rerender } = renderHook(
      ({ active, activeFile = '', taskView = true }) => useTabInspector(
        { active, activeFile, taskView, space: { large: true, inspectorCollapsed: collapsed, setInspectorCollapsed } },
        null,
      ),
      { initialProps: { active: 'sess-a', activeFile: '', taskView: true } },
    )

    expect(collapsed).toBe(false)
    expect(result.current.panel).toBe('git')

    rerender({ active: 'sess-new', activeFile: '', taskView: true })
    expect(collapsed).toBe(true)

    rerender({ active: 'sess-a', activeFile: '', taskView: true })
    expect(collapsed).toBe(false)
    expect(result.current.panel).toBe('git')

    rerender({ active: 'sess-new', activeFile: '', taskView: true })
    expect(collapsed).toBe(true)
  })

  it('keeps the right panel open when opening a file tab from an open session, then collapses for a new session', () => {
    let collapsed = false
    const setInspectorCollapsed = vi.fn((next: boolean) => { collapsed = next })
    rememberTabInspector('s:sess-a', { collapsed: false, panel: 'files' })

    const { rerender } = renderHook(
      ({ active, activeFile }) => useTabInspector(
        { active, activeFile, taskView: true, space: { large: true, inspectorCollapsed: collapsed, setInspectorCollapsed } },
        null,
      ),
      { initialProps: { active: 'sess-a', activeFile: '' } },
    )

    expect(collapsed).toBe(false)

    rerender({ active: 'sess-a', activeFile: '/repo/README.md' })
    expect(collapsed).toBe(false)

    rerender({ active: 'sess-new', activeFile: '' })
    expect(collapsed).toBe(true)
  })

  it('defaults a newly created session to collapsed when entering from a non-task page with global inspector open', () => {
    let collapsed = false
    const setInspectorCollapsed = vi.fn((next: boolean) => { collapsed = next })

    const { rerender } = renderHook(
      ({ active, taskView }) => useTabInspector(
        { active, activeFile: '', taskView, space: { large: true, inspectorCollapsed: collapsed, setInspectorCollapsed } },
        null,
      ),
      { initialProps: { active: null as string | null, taskView: false } },
    )

    rerender({ active: 'sess-new', taskView: true })
    expect(collapsed).toBe(true)
  })

  it('keeps a new session collapsed when server preferences hydrate inspectorCollapsed as false', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
      if (String(input).includes('/api/preferences')) {
        return jsonResponse({ data: { _migrated: true, workspace: { inspectorCollapsed: false, inspectorWidth: 520 } } })
      }
      return jsonResponse({ data: {} })
    }))

    const m = await freshWorkspaceModules()
    const { result } = renderHook(() => {
      const space = m.useWorkspaceLayout(true, true)
      const inspector = m.useTabInspector({ active: 'sess-fresh', activeFile: '', taskView: true, space }, null)
      return { space, inspector }
    })

    expect(result.current.space.inspectorCollapsed).toBe(true)

    await act(async () => { await m.loadPreferences() })
    await waitFor(() => expect(result.current.space.inspectorWidth).toBe(520))
    expect(result.current.space.inspectorCollapsed).toBe(true)
  })

  it('collapses the overlay inspector on expanded layouts when opening a new session', () => {
    let collapsed = false
    const setInspectorCollapsed = vi.fn((next: boolean) => { collapsed = next })
    rememberTabInspector('s:sess-open', { collapsed: false, panel: 'git' })

    const { rerender } = renderHook(
      ({ active }) => useTabInspector(
        { active, activeFile: '', taskView: true, space: { large: false, inspectorCollapsed: collapsed, setInspectorCollapsed } },
        null,
      ),
      { initialProps: { active: 'sess-new' } },
    )

    expect(collapsed).toBe(true)

    rerender({ active: 'sess-open' })
    expect(collapsed).toBe(true)
  })
})
