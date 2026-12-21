// @vitest-environment jsdom
import { act, cleanup, render } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import Term, { BACKGROUND_WS_GRACE_MS, PAGE_HIDDEN_WS_GRACE_MS } from './Terminal'
import { sharedTerminalRendererPool } from './terminal-renderer'

const mocks = vi.hoisted(() => {
  const terminals: Array<{
    options: Record<string, any>
    cols: number
    rows: number
    textarea: HTMLTextAreaElement
    element: HTMLElement | null
    buffer: { active: { type: string; viewportY: number; baseY: number; getLine: () => undefined } }
    write: ReturnType<typeof vi.fn>
    reset: ReturnType<typeof vi.fn>
    dispose: ReturnType<typeof vi.fn>
    refresh: ReturnType<typeof vi.fn>
    focus: ReturnType<typeof vi.fn>
    scrollToBottom: ReturnType<typeof vi.fn>
    scrollToLine: ReturnType<typeof vi.fn>
    clearSelection: ReturnType<typeof vi.fn>
    getSelection: ReturnType<typeof vi.fn>
    hasSelection: ReturnType<typeof vi.fn>
    selectAll: ReturnType<typeof vi.fn>
    loadAddon: ReturnType<typeof vi.fn>
    open: ReturnType<typeof vi.fn>
    onData: ReturnType<typeof vi.fn>
    onSelectionChange: ReturnType<typeof vi.fn>
    attachCustomKeyEventHandler: ReturnType<typeof vi.fn>
    clearTextureAtlas: ReturnType<typeof vi.fn>
  }> = []
  const sockets: Array<{
    url: string
    readyState: number
    binaryType: string
    send: ReturnType<typeof vi.fn>
    close: ReturnType<typeof vi.fn>
    onopen?: () => void
    onmessage?: (e: { data: any }) => void
    onclose?: (e: { code: number }) => void
  }> = []
  return { terminals, sockets }
})

vi.mock('../../layout', () => ({
  useLayout: () => ({ size: 'large', pointer: 'fine', phone: false, desktop: true, coarse: false, keyboard: 0 }),
}))

vi.mock('../cluster/node-url', () => ({
  nodeWs: (path: string) => `ws://localhost${path}`,
}))

vi.mock('./terminal-ime', () => ({
  bindTerminalInput: () => () => {},
  clearTerminalInputContext: () => {},
}))

vi.mock('./terminal-atlas', () => ({
  synchronizeTerminalAtlas: () => () => {},
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class MockTerminal {
    options: Record<string, any>
    cols = 80
    rows = 24
    textarea = document.createElement('textarea')
    element: HTMLElement | null = null
    buffer = { active: { type: 'normal', viewportY: 0, baseY: 0, getLine: () => undefined } }
    write = vi.fn((_data: any, cb?: () => void) => { cb?.() })
    reset = vi.fn()
    dispose = vi.fn()
    refresh = vi.fn()
    focus = vi.fn()
    scrollToBottom = vi.fn()
    scrollToLine = vi.fn()
    clearSelection = vi.fn()
    getSelection = vi.fn(() => '')
    hasSelection = vi.fn(() => false)
    selectAll = vi.fn()
    loadAddon = vi.fn()
    open = vi.fn((el: HTMLElement) => { this.element = el })
    onData = vi.fn(() => ({ dispose: vi.fn() }))
    onSelectionChange = vi.fn(() => ({ dispose: vi.fn() }))
    attachCustomKeyEventHandler = vi.fn()
    clearTextureAtlas = vi.fn()
    constructor(opts: Record<string, any>) {
      this.options = { ...opts }
      mocks.terminals.push(this as any)
    }
  },
}))

vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class MockFitAddon {
    proposeDimensions = () => ({ cols: 80, rows: 24 })
    fit = vi.fn()
  },
}))

vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class MockWebglAddon {
    onContextLoss = vi.fn()
    dispose = vi.fn()
  },
}))

vi.mock('@xterm/addon-web-links', () => ({
  WebLinksAddon: class MockWebLinksAddon {},
}))

class FakeWebSocket {
  static CONNECTING = 0
  static OPEN = 1
  static CLOSING = 2
  static CLOSED = 3
  readyState = FakeWebSocket.OPEN
  binaryType = 'arraybuffer'
  send = vi.fn()
  close = vi.fn(() => {
    this.readyState = FakeWebSocket.CLOSED
    this.onclose?.({ code: 1000 })
  })
  onopen?: () => void
  onmessage?: (e: { data: any }) => void
  onclose?: (e: { code: number }) => void
  constructor(public url: string) {
    mocks.sockets.push(this)
  }
}

let hiddenState = false
const originalHidden = Object.getOwnPropertyDescriptor(Document.prototype, 'hidden')
const originalVisibility = Object.getOwnPropertyDescriptor(Document.prototype, 'visibilityState')
const originalOffsetParent = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetParent')
const originalClientWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')
const originalClientHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
const originalWS = globalThis.WebSocket
const originalRO = globalThis.ResizeObserver

beforeEach(() => {
  vi.useFakeTimers()
  mocks.terminals.length = 0
  mocks.sockets.length = 0
  hiddenState = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hiddenState })
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => (hiddenState ? 'hidden' : 'visible') })
  Object.defineProperty(HTMLElement.prototype, 'offsetParent', { configurable: true, get: () => document.body })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 800 })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })
  ;(globalThis as any).WebSocket = FakeWebSocket
  ;(globalThis as any).ResizeObserver = class {
    observe() {}
    disconnect() {}
  }
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  if (originalHidden) Object.defineProperty(Document.prototype, 'hidden', originalHidden)
  if (originalVisibility) Object.defineProperty(Document.prototype, 'visibilityState', originalVisibility)
  if (originalOffsetParent) Object.defineProperty(HTMLElement.prototype, 'offsetParent', originalOffsetParent)
  if (originalClientWidth) Object.defineProperty(HTMLElement.prototype, 'clientWidth', originalClientWidth)
  if (originalClientHeight) Object.defineProperty(HTMLElement.prototype, 'clientHeight', originalClientHeight)
  globalThis.WebSocket = originalWS
  globalThis.ResizeObserver = originalRO
})

describe('Terminal background hibernation and GPU release', () => {
  it('defers WebSocket connection and WebGL allocation while mounted hidden, then connects when visible', () => {
    const onStatus = vi.fn()
    const { rerender } = render(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active={false} viewportActive={false} onStatus={onStatus} />
      </I18nProvider>,
    )

    act(() => { vi.advanceTimersByTime(500) })
    expect(mocks.sockets).toHaveLength(0)
    expect(sharedTerminalRendererPool.size()).toBe(0)
    expect(mocks.terminals[0].options.cursorBlink).toBe(false)

    rerender(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active viewportActive onStatus={onStatus} />
      </I18nProvider>,
    )
    act(() => { vi.advanceTimersByTime(100) })
    expect(mocks.sockets).toHaveLength(1)
    expect(sharedTerminalRendererPool.size()).toBe(1)
    expect(mocks.terminals[0].options.cursorBlink).toBe(true)
  })

  it('hibernates WebSocket cleanly after BACKGROUND_WS_GRACE_MS and resets before first frame on wake', () => {
    const onStatus = vi.fn()
    const { rerender } = render(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active viewportActive onStatus={onStatus} />
      </I18nProvider>,
    )
    act(() => { vi.advanceTimersByTime(100) })
    expect(mocks.sockets).toHaveLength(1)
    mocks.sockets[0].onopen?.()
    onStatus.mockClear()

    // Hide terminal: cursorBlink pauses immediately, WS stays alive during grace window.
    rerender(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active={false} viewportActive={false} onStatus={onStatus} />
      </I18nProvider>,
    )
    expect(mocks.terminals[0].options.cursorBlink).toBe(false)
    act(() => { vi.advanceTimersByTime(BACKGROUND_WS_GRACE_MS - 1000) })
    expect(mocks.sockets[0].close).not.toHaveBeenCalled()

    // Past grace window: WS closes cleanly without triggering error 'closed' status.
    act(() => { vi.advanceTimersByTime(1500) })
    expect(mocks.sockets[0].close).toHaveBeenCalledTimes(1)
    expect(onStatus).not.toHaveBeenCalledWith('closed')

    // Returning to visible wakes and reconnects; first snapshot resets old buffer.
    rerender(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active viewportActive onStatus={onStatus} />
      </I18nProvider>,
    )
    act(() => { vi.advanceTimersByTime(100) })
    expect(mocks.sockets).toHaveLength(2)
    expect(mocks.terminals[0].options.cursorBlink).toBe(true)
    mocks.sockets[1].onmessage?.({ data: new TextEncoder().encode('fresh frame').buffer })
    expect(mocks.terminals[0].reset).toHaveBeenCalledTimes(1)
  })

  it('immediately releases WebGL contexts on document.hidden and hibernates WS after PAGE_HIDDEN_WS_GRACE_MS', () => {
    render(
      <I18nProvider>
        <Term name="sess-1" paneId="p-1" fontSize={13} active viewportActive />
      </I18nProvider>,
    )
    act(() => { vi.advanceTimersByTime(100) })
    expect(mocks.sockets).toHaveLength(1)
    expect(sharedTerminalRendererPool.size()).toBe(1)

    hiddenState = true
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(sharedTerminalRendererPool.size()).toBe(0)
    expect(mocks.terminals[0].options.cursorBlink).toBe(false)
    expect(mocks.sockets[0].close).not.toHaveBeenCalled()

    act(() => { vi.advanceTimersByTime(PAGE_HIDDEN_WS_GRACE_MS + 100) })
    expect(mocks.sockets[0].close).toHaveBeenCalledTimes(1)
  })
})
