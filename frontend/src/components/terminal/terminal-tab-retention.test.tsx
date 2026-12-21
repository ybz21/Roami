// @vitest-environment jsdom
import { act, cleanup, render, waitFor } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { forwardRef, useEffect, useImperativeHandle } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import TerminalPane, { BACKGROUND_TAB_IDLE_MS } from './TerminalPane'

const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  lifecycleOps: [] as any[],
  layout: { size: 'large' as 'large' | 'compact', pointer: 'fine' as 'fine' | 'coarse', phone: false, desktop: true, coarse: false, keyboard: 0 },
  termMounts: [] as Array<{ name: string; paneId?: string }>,
  termUnmounts: [] as Array<{ name: string; paneId?: string }>,
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  makeClipboardImageFile: vi.fn(),
  upload: vi.fn(),
  uploadedPathOf: vi.fn(),
}))
vi.mock('../../layout', () => ({ useLayout: () => mocks.layout }))
vi.mock('../../preferences', () => ({ usePreferences: () => [{ workspace: {}, quickCommands: [] }], savePreferences: vi.fn(), saveWorkspace: vi.fn() }))
vi.mock('../../agent-registry', () => ({ useRegisteredAgents: () => [], agentDefinition: () => undefined }))
vi.mock('../cluster/node-url', () => ({ currentNodeId: () => null, useCurrentNodeId: () => null }))
vi.mock('../sessions/session-lifecycle', async importOriginal => ({
  ...(await importOriginal<typeof import('../sessions/session-lifecycle')>()),
  useSessionLifecycle: () => ({ value: mocks.lifecycleOps }),
}))
vi.mock('../sessions/SessionLifecyclePanel', () => ({ PendingSessionLifecycle: () => null, SessionInitialTaskBanner: () => null, SessionLifecycleDraftNotice: () => null }))
vi.mock('../sessions/SessionReviewStatus', () => ({ default: () => null }))
vi.mock('../sessions/SessionMemoryControl', () => ({ SessionMemoryBanner: () => null }))
vi.mock('../sessions/session-label', () => ({ TabName: ({ name }: { name: string }) => <span>{name}</span>, sessionDisplay: (n: string) => n, sessionLabel: (n: string) => n, sessionNativeId: (n?: string | null) => n?.startsWith('roami:') ? n.slice(6) : null, useSessionLabel: (n: string | null) => n || '', useSessionLabelRevision: () => '0:en' }))
vi.mock('../sessions/session-project', () => ({ sessionProject: () => undefined, useSessionProject: () => undefined }))
vi.mock('./session-screen', () => ({ readSessionScreen: vi.fn(), useSessionScreen: () => ({ raw: '' }) }))
vi.mock('../prompt', () => ({ PromptDialog: () => null }))
vi.mock('../chat/VoiceInput', () => ({ VoiceInput: () => null }))
vi.mock('../chat/ClaudeChat', () => ({ default: () => null }))
vi.mock('../chat/CodexChat', () => ({ default: () => null }))
vi.mock('../chat/OpenCodeChat', () => ({ default: () => null }))
vi.mock('../chat/PiChat', () => ({ default: () => null }))
vi.mock('../chat/AntigravityChat', () => ({ default: () => null }))
vi.mock('../agent/native/NativeSession', () => ({ default: ({ id }: { id: string }) => <div data-testid={`native-session-${id}`} /> }))
vi.mock('../files/FileBrowser', () => ({ default: () => null }))
vi.mock('../files/fileview', () => ({ FileView: () => null }))
vi.mock('../git/GitPanel', () => ({ default: () => null }))
vi.mock('../shell/AdaptivePanel', () => ({ default: () => null }))
vi.mock('../mobile/MobileSessionSwitch', () => ({ MobileSessionSwitch: () => null }))
vi.mock('../sessions/RenameSessionModal', () => ({ default: () => null }))
vi.mock('../sessions/SessionProcesses', () => ({ SessionProcesses: () => null }))
vi.mock('./Terminal', () => ({
  default: forwardRef(function MockTerm(props: any, ref: any) {
    useEffect(() => {
      mocks.termMounts.push({ name: props.name, paneId: props.paneId })
      return () => {
        mocks.termUnmounts.push({ name: props.name, paneId: props.paneId })
      }
    }, [props.name, props.paneId])
    useImperativeHandle(ref, () => ({
      send: vi.fn(),
      fit: vi.fn(),
      copy: () => false,
      selection: () => '',
      selectAll: vi.fn(),
      clearSelection: vi.fn(),
      focus: vi.fn(),
      reconnect: vi.fn(),
      scroll: vi.fn(),
      toBottom: vi.fn(),
      selectPaneAt: vi.fn(),
      paneScreenRect: () => null,
      containerRect: () => ({ x: 0, y: 0, width: 800, height: 600 }),
      gridSize: () => ({ cols: 80, rows: 24 }),
      redraw: vi.fn(),
      beginVisualHandoff: vi.fn(),
    }))
    return <div data-testid={`term-${props.name}-${props.paneId || 'single'}`} data-viewport-active={String(!!props.viewportActive)} />
  }),
}))

function layoutFor(paneId: string) {
  return {
    data: {
      backend: 'native',
      activeWindowId: 'w-1',
      activePaneId: paneId,
      panesInWindow: 1,
      windows: [{ id: 'w-1', index: 1, name: 'main', active: true, panes: 1, activePaneId: paneId, version: 1, layout: { id: 'n-1', kind: 'pane', paneId } }],
    },
  }
}

function paneEl(props: { terms: string[]; active: string; agentKinds?: Record<string, any>; claudeMap?: Record<string, any>; activityMap?: Record<string, any> }) {
  return (
    <I18nProvider>
      <WorkspaceStateProvider>
        <AntApp>
          <TerminalPane
            terms={props.terms}
            active={props.active}
            setActive={vi.fn()}
            closeTerm={vi.fn()}
            fontSize={13}
            setFontSize={vi.fn()}
            statusMap={{}}
            setStatus={vi.fn()}
            activityMap={props.activityMap}
            termRefs={{ current: {} }}
            sendKey={vi.fn()}
            claudeMap={props.claudeMap || {}}
            codexMap={{}}
            openCodeMap={{}}
            agentKinds={props.agentKinds || {}}
            onRename={vi.fn()}
          />
        </AntApp>
      </WorkspaceStateProvider>
    </I18nProvider>
  )
}

beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  mocks.termMounts = []
  mocks.termUnmounts = []
  mocks.lifecycleOps = []
  mocks.layout = { size: 'large', pointer: 'fine', phone: false, desktop: true, coarse: false, keyboard: 0 }
  mocks.api.mockImplementation((_method: string, path: string) => {
    if (path === '/sessions/tab-a/windows') return Promise.resolve(layoutFor('p-a'))
    if (path === '/sessions/tab-b/windows') return Promise.resolve(layoutFor('p-b'))
    if (path === '/sessions/tab-c/windows') return Promise.resolve(layoutFor('p-c'))
    if (path === '/sessions/tab-d/windows') return Promise.resolve(layoutFor('p-d'))
    return Promise.resolve({ data: {} })
  })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('TerminalPane tab preloading and banner isolation', () => {
  it('mounts only visited tabs up to desktop LRU cap, lazily fetches layouts, and isolates banners', async () => {
    const terms = ['tab-a', 'tab-b', 'tab-c', 'tab-d']
    const { getByTestId, queryByTestId, rerender } = render(paneEl({ terms, active: 'tab-a', agentKinds: { 'tab-a': 'antigravity' } }))

    await waitFor(() => {
      expect(getByTestId('term-tab-a-p-a')).toBeTruthy()
      expect(mocks.termMounts).toEqual([{ name: 'tab-a', paneId: 'p-a' }])
    })

    // Unvisited background tabs are not mounted or layout-prefetched upfront.
    expect(queryByTestId('term-tab-b-p-b')).toBeNull()
    expect(queryByTestId('term-tab-c-p-c')).toBeNull()
    expect(mocks.api).not.toHaveBeenCalledWith('GET', '/sessions/tab-b/windows')

    // Switching to tab-b mounts tab-b while retaining tab-a in the LRU working set.
    rerender(paneEl({ terms, active: 'tab-b', agentKinds: { 'tab-a': 'antigravity' } }))
    await waitFor(() => expect(getByTestId('term-tab-b-p-b')).toBeTruthy())
    expect(getByTestId('term-tab-a-p-a')).toBeTruthy()
    expect(getByTestId('term-tab-a-p-a').getAttribute('data-viewport-active')).toBe('false')
    expect(getByTestId('term-tab-b-p-b').getAttribute('data-viewport-active')).toBe('true')

    // Antigravity notice lives inside tab-a's own flex layer, not shared above tab-b.
    const tabALayer = getByTestId('term-tab-a-p-a').closest('[aria-hidden]')!
    const tabBLayer = getByTestId('term-tab-b-p-b').closest('[aria-hidden]')!
    expect(tabALayer.querySelector('.tt-terminal-only-bar')).toBeTruthy()
    expect(tabBLayer.querySelector('.tt-terminal-only-bar')).toBeNull()

    // Visiting tab-c and tab-d evicts LRU tab-a once the 3-tab desktop cap is exceeded.
    rerender(paneEl({ terms, active: 'tab-c', agentKinds: { 'tab-a': 'antigravity' } }))
    await waitFor(() => expect(getByTestId('term-tab-c-p-c')).toBeTruthy())
    rerender(paneEl({ terms, active: 'tab-d', agentKinds: { 'tab-a': 'antigravity' } }))
    await waitFor(() => expect(getByTestId('term-tab-d-p-d')).toBeTruthy())
    expect(queryByTestId('term-tab-a-p-a')).toBeNull()
    expect(getByTestId('term-tab-b-p-b')).toBeTruthy()
    expect(getByTestId('term-tab-c-p-c')).toBeTruthy()
  })

  it('evicts idle background tabs after BACKGROUND_TAB_IDLE_MS', async () => {
    vi.useFakeTimers()
    try {
      const terms = ['tab-a', 'tab-b']
      const { queryByTestId, rerender } = render(paneEl({ terms, active: 'tab-a' }))
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      expect(queryByTestId('term-tab-a-p-a')).toBeTruthy()

      rerender(paneEl({ terms, active: 'tab-b' }))
      await act(async () => { await Promise.resolve(); await Promise.resolve() })
      expect(queryByTestId('term-tab-a-p-a')).toBeTruthy()
      expect(queryByTestId('term-tab-b-p-b')).toBeTruthy()

      await act(async () => { vi.advanceTimersByTime(BACKGROUND_TAB_IDLE_MS + 50) })
      expect(queryByTestId('term-tab-a-p-a')).toBeNull()
      expect(queryByTestId('term-tab-b-p-b')).toBeTruthy()
    } finally {
      vi.useRealTimers()
    }
  })

  it('unmounts underlying terminal when rendered chat overlay is active', async () => {
    localStorage.setItem('roami.session.viewMode', 'chat')
    const { queryByTestId } = render(paneEl({
      terms: ['tab-a'],
      active: 'tab-a',
      claudeMap: { 'tab-a': { running: true } },
    }))
    await act(async () => { await Promise.resolve(); await Promise.resolve() })
    expect(queryByTestId('term-tab-a-p-a')).toBeNull()
  })

  it('keeps calm status dot from activityMap for unmounted live background tabs', async () => {
    const { container } = render(paneEl({
      terms: ['tab-a', 'tab-b'],
      active: 'tab-a',
      activityMap: { 'tab-a': { running: false, waiting: false }, 'tab-b': { running: false, waiting: false } },
    }))
    await waitFor(() => expect(container.querySelectorAll('.tt-tab-session')).toHaveLength(2))
    const tabBDot = container.querySelectorAll('.tt-tab-session')[1].querySelector('i') as HTMLElement
    expect(tabBDot.style.background).toBe('var(--text-dimmer)')
  })

  it('retains up to 3 recently visited tabs on mobile instead of destroying tabs on every switch', async () => {
    mocks.layout = { size: 'compact', pointer: 'coarse', phone: true, desktop: false, coarse: true, keyboard: 0 }
    const terms = ['tab-a', 'tab-b', 'tab-c', 'tab-d']
    const { getByTestId, queryByTestId, rerender } = render(paneEl({ terms, active: 'tab-a' }))

    await waitFor(() => expect(getByTestId('term-tab-a-p-a')).toBeTruthy())
    expect(queryByTestId('term-tab-b-p-b')).toBeNull()

    rerender(paneEl({ terms, active: 'tab-b' }))
    await waitFor(() => expect(getByTestId('term-tab-b-p-b')).toBeTruthy())
    expect(getByTestId('term-tab-a-p-a')).toBeTruthy()
    expect(mocks.termUnmounts).toEqual([])

    rerender(paneEl({ terms, active: 'tab-c' }))
    await waitFor(() => expect(getByTestId('term-tab-c-p-c')).toBeTruthy())
    expect(getByTestId('term-tab-a-p-a')).toBeTruthy()
    expect(getByTestId('term-tab-b-p-b')).toBeTruthy()

    // Visiting a 4th tab evicts LRU tab-a while keeping tab-b, tab-c, tab-d mounted.
    rerender(paneEl({ terms, active: 'tab-d' }))
    await waitFor(() => expect(getByTestId('term-tab-d-p-d')).toBeTruthy())
    expect(queryByTestId('term-tab-a-p-a')).toBeNull()
    expect(getByTestId('term-tab-b-p-b')).toBeTruthy()
    expect(getByTestId('term-tab-c-p-c')).toBeTruthy()
  })

  it('mounts a live session after a cancelled close and keeps hidden sibling tab windows hidden', async () => {
    mocks.lifecycleOps = [
      {
        operationId: 'close-cancelled',
        resourceId: 'tab-b',
        requestKey: 'k1',
        kind: 'close',
        intent: { name: 'review' },
        state: 'cancelled',
        stage: 'inspect',
        revision: 2,
        cancelRequested: false,
        receipts: {},
        acceptedAt: 1,
        updatedAt: 2,
      },
    ]

    const { getByTestId, rerender } = render(paneEl({ terms: ['tab-a', 'tab-b'], active: 'tab-a' }))
    await waitFor(() => expect(getByTestId('term-tab-a-p-a')).toBeTruthy())

    rerender(paneEl({ terms: ['tab-a', 'tab-b'], active: 'tab-b' }))
    await waitFor(() => expect(getByTestId('term-tab-b-p-b')).toBeTruthy())

    const hiddenWindow = getByTestId('term-tab-a-p-a').closest('[data-window-id]') as HTMLElement
    const activeWindow = getByTestId('term-tab-b-p-b').closest('[data-window-id]') as HTMLElement
    expect(hiddenWindow.style.visibility).toBe('hidden')
    expect(hiddenWindow.style.pointerEvents).toBe('none')
    expect(activeWindow.style.visibility).toBe('inherit')
    expect(activeWindow.style.pointerEvents).toBe('inherit')
  })
})
