// @vitest-environment jsdom
import { act, cleanup, render } from '@testing-library/react'
import { createRef } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { PageActivityProvider } from '../../page-activity'
import Term, { type TermHandle } from './Terminal'

const mocks = vi.hoisted(() => ({
  terminals: [] as Array<{ disposed: boolean; refreshed: number; cols: number; rows: number }>,
  sockets: [] as Array<{ url: string; readyState: number; closed: boolean; close: () => void; onopen?: () => void; onclose?: (e: { code: number }) => void; onmessage?: (e: { data: unknown }) => void }>,
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class MockTerminal {
    cols = 100
    rows = 30
    _core = {}
    options: Record<string, unknown> = { fontSize: 13 }
    buffer = { active: { type: 'normal', viewportY: 0, baseY: 0, getLine: () => null } }
    private record: { disposed: boolean; refreshed: number; cols: number; rows: number }
    constructor() {
      this.record = { disposed: false, refreshed: 0, cols: 100, rows: 30 }
      mocks.terminals.push(this.record)
    }
    loadAddon() {}
    open(el: HTMLElement) {
      const wrap = document.createElement('div')
      wrap.className = 'xterm'
      const vp = document.createElement('div')
      vp.className = 'xterm-viewport'
      wrap.appendChild(vp)
      el.innerHTML = ''
      el.appendChild(wrap)
    }
    attachCustomKeyEventHandler() {}
    onData() { return { dispose() {} } }
    onSelectionChange() { return { dispose() {} } }
    getSelection() { return '' }
    hasSelection() { return false }
    clearSelection() {}
    selectAll() {}
    focus() {}
    scrollToBottom() {}
    scrollToLine() {}
    scrollLines() {}
    write(_data: unknown, cb?: () => void) { cb?.() }
    refresh() { this.record.refreshed++ }
    clearTextureAtlas() {}
    dispose() { this.record.disposed = true }
  },
}))

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class MockFitAddon {
    proposeDimensions() { return { cols: 100, rows: 30 } }
    fit() {}
  },
}))

vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class MockWebglAddon {
    onContextLoss() {}
    dispose() {}
  },
}))

vi.mock('@xterm/addon-web-links', () => ({
  WebLinksAddon: class MockWebLinksAddon {},
}))

vi.mock('./terminal-atlas', () => ({
  synchronizeTerminalAtlas: () => () => {},
}))

vi.mock('./terminal-ime', () => ({
  bindTerminalInput: () => () => {},
  clearTerminalInputContext: () => {},
}))

vi.mock('../../layout', () => ({
  useLayout: () => ({ size: 'large', pointer: 'fine', phone: false, desktop: true, coarse: false, keyboard: 0 }),
}))

describe('Terminal lifecycle across visibility and route transitions', () => {
  let hidden = false

  beforeEach(() => {
    vi.useFakeTimers()
    hidden = false
    mocks.terminals = []
    mocks.sockets = []
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => (hidden ? 'hidden' : 'visible'))
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
    vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
      matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(),
    }))
    Object.defineProperty(HTMLElement.prototype, 'offsetParent', { configurable: true, get() { return document.body } })
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get() { return 800 } })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get() { return 600 } })

    class MockWebSocket {
      static OPEN = 1
      static CLOSED = 3
      url: string
      binaryType = 'arraybuffer'
      readyState = 1
      closed = false
      onopen?: () => void
      onclose?: (e: { code: number }) => void
      onmessage?: (e: { data: unknown }) => void
      constructor(url: string) {
        this.url = url
        mocks.sockets.push(this)
      }
      send() {}
      close() {
        this.closed = true
        this.readyState = 3
        this.onclose?.({ code: 1000 })
      }
    }
    vi.stubGlobal('WebSocket', MockWebSocket)
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('keeps Terminal and WebSocket alive when browser tab visibility changes', async () => {
    render(
      <I18nProvider>
        <PageActivityProvider active>
          <Term name="swarm-main" fontSize={13} active restore={false} />
        </PageActivityProvider>
      </I18nProvider>,
    )

    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    expect(mocks.terminals).toHaveLength(1)
    expect(mocks.sockets).toHaveLength(1)
    expect(mocks.terminals[0].disposed).toBe(false)
    expect(mocks.sockets[0].closed).toBe(false)

    hidden = true
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    await act(async () => { await vi.advanceTimersByTimeAsync(200) })
    expect(mocks.terminals[0].disposed).toBe(false)
    expect(mocks.sockets[0].closed).toBe(false)

    hidden = false
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    await act(async () => { await vi.advanceTimersByTimeAsync(200) })
    expect(mocks.terminals).toHaveLength(1)
    expect(mocks.sockets).toHaveLength(1)
    expect(mocks.sockets[0].closed).toBe(false)
  })

  it('clears wsRef on route deactivation and reconnects cleanly on route reactivation', async () => {
    const view = (routeActive: boolean) => (
      <I18nProvider>
        <PageActivityProvider active={routeActive}>
          <Term name="swarm-main" fontSize={13} active restore={false} />
        </PageActivityProvider>
      </I18nProvider>
    )

    const { rerender } = render(view(true))
    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    expect(mocks.terminals).toHaveLength(1)
    expect(mocks.sockets).toHaveLength(1)

    // Leaving the route tears down the terminal and closes its WebSocket.
    rerender(view(false))
    expect(mocks.terminals[0].disposed).toBe(true)
    expect(mocks.sockets[0].closed).toBe(true)

    // Returning to the route must create a fresh Terminal AND open a fresh WebSocket (never blank).
    rerender(view(true))
    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    expect(mocks.terminals).toHaveLength(2)
    expect(mocks.sockets).toHaveLength(2)
    expect(mocks.terminals[1].disposed).toBe(false)
    expect(mocks.sockets[1].closed).toBe(false)
  })

  it('opens a fresh WebSocket when TermHandle.reconnect() rebuilds the terminal', async () => {
    const ref = createRef<TermHandle>()
    render(
      <I18nProvider>
        <PageActivityProvider active>
          <Term ref={ref} name="swarm-main" fontSize={13} active restore={false} />
        </PageActivityProvider>
      </I18nProvider>,
    )

    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    expect(mocks.sockets).toHaveLength(1)

    act(() => { ref.current?.reconnect() })
    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    expect(mocks.sockets[0].closed).toBe(true)
    expect(mocks.sockets).toHaveLength(2)
    expect(mocks.sockets[1].closed).toBe(false)
  })
})
