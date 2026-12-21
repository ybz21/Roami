// @vitest-environment jsdom
import { App as AntApp } from 'antd'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import { setSessionLabels } from '../sessions/session-label'
import { setSessionProjects } from '../sessions/session-project'
import { resetInspector } from '../shell/inspector'
import { rememberTabInspector } from '../shell/tab-inspector-memory'
import SoloTerminal from './SoloTerminal'

const session = '2026-1123-1751-2r6z'
const otherSession = '2026-1123-1751-5s8w'
const mocks = vi.hoisted(() => ({
  api: vi.fn(),
  layout: { size: 'large' as 'large' | 'expanded' | 'compact', phone: false, desktop: true, coarse: false, orient: 'landscape' as const, keyboard: 0 },
  inspectorCollapsed: false,
  setInspectorCollapsed: vi.fn(),
  openPalette: vi.fn(),
  agent: 'antigravity',
  antigravityChat: '',
  probed: false,
}))

vi.mock('../../api', () => ({
  api: mocks.api,
  makeClipboardImageFile: vi.fn(),
  upload: vi.fn(),
  uploadedPathOf: vi.fn(),
}))
vi.mock('../../layout', () => ({ useLayout: () => mocks.layout }))
vi.mock('../../agent-kind', () => ({
  useAgentKindInventory: () => ({
    value: { kinds: { [session]: mocks.agent, [otherSession]: mocks.agent }, alternatives: {}, antigravityChat: { [session]: mocks.antigravityChat } },
    loaded: true, failed: false,
  }),
  agentName: (kind: string) => ({ claude: 'Claude', codex: 'Codex', opencode: 'OpenCode', pi: 'Pi', antigravity: 'Antigravity CLI' })[kind] || kind,
}))
vi.mock('../../agent-registry', () => ({ useRegisteredAgents: () => [] }))
vi.mock('../../app/useTerminalRuntime', () => {
  const probe = (kind: string) => mocks.probed && mocks.agent === kind
    ? { [session]: { running: true }, [otherSession]: { running: true } } : {}
  function useTerminalRuntime() {
    return {
      fontSize: 13,
      setFontSize: vi.fn(),
      statusMap: { [session]: 'connected' },
      setStatus: vi.fn(),
      activityMap: {},
      termRefs: { current: {} },
      claudeMap: probe('claude'),
      codexMap: probe('codex'),
      openCodeMap: probe('opencode'),
      rename: vi.fn(),
    }
  }
  return { useTerminalRuntime }
})
vi.mock('../../app/useBrowserEnvironment', () => ({
  useBrowserEnvironment: () => ({ online: true, offline: false, roamVersion: '1.0.0', isFs: false, fsSupported: true, toggleFs: vi.fn() }),
}))
vi.mock('../../app/useClusterNavigation', () => ({
  useClusterNavigation: () => ({ clusterNodes: [], curNodeId: '', curNode: null, hubHealth: { level: 'ok' }, nodeItems: [] }),
}))
vi.mock('../../p2p/transport', () => ({
  startControlLink: vi.fn(),
  stopControlLink: vi.fn(),
}))
vi.mock('../../p2p/use-link-status', () => ({
  useLinkStatus: () => null,
}))
vi.mock('../UpdateBanner', () => ({ default: () => null }))
vi.mock('../sessions/native-session-list', () => ({
  useNativeSessionList: () => ({ value: [], loaded: true }),
  refreshSessionLists: vi.fn(),
}))
vi.mock('../sessions/session-lifecycle', () => ({
  useSessionLifecycle: () => ({ value: [] }),
  blockingLifecycle: () => null,
  lifecycleInitialTask: () => '',
  lifecycleStartupPrompt: () => undefined,
}))
vi.mock('../sessions/SessionMemoryControl', () => ({
  SessionMemoryAlerts: () => null,
  SessionMemoryBanner: () => null,
}))
vi.mock('../sessions/SessionReviewStatus', () => ({ default: () => null }))
vi.mock('../shell/palette', () => ({
  GlobalSearch: () => null,
  openPalette: mocks.openPalette,
}))
vi.mock('../shell/useWorkspaceLayout', () => ({
  useWorkspaceLayout: () => ({
    mode: 'focus',
    dockVisible: true,
    focus: 'none',
    navCollapsed: false,
    large: mocks.layout.size === 'large',
    overlayCapable: false,
    toggleDock: vi.fn(),
    setDockOpen: vi.fn(),
    setFocus: vi.fn(),
    toggleFocus: vi.fn(),
    setNavCollapsed: vi.fn(),
    inspectorWidth: 350,
    inspectorBounds: { min: 280, max: 1200 },
    setInspectorWidth: vi.fn(),
    resetInspectorWidth: vi.fn(),
    canvasFitsInspector: true,
    inspectorCollapsed: mocks.inspectorCollapsed,
    setInspectorCollapsed: mocks.setInspectorCollapsed,
    toggleInspectorCollapsed: vi.fn(),
  }),
}))
vi.mock('../shell/InspectorPanels', () => ({
  InspectorPanels: ({ open, dir, scope, onOpenFile }: any) => open ? (
    <div data-testid="solo-inspector" data-dir={dir} data-scope={scope}>
      <button type="button" onClick={() => onOpenFile?.('/repo/.worktrees/task-a/acceptance.md')}>open-file</button>
      <button type="button" onClick={() => onOpenFile?.('/repo/.worktrees/task-a/docs/acceptance.md')}>open-other-file</button>
    </div>
  ) : null,
}))
vi.mock('./Terminal', async () => {
  const { forwardRef } = await import('react')
  return {
    default: forwardRef(function MockTerm() { return <div data-testid="xterm-canvas" /> }),
  }
})
vi.mock('../files/fileview', () => ({
  FileView: ({ path }: { path: string }) => <div data-testid="solo-file-view">{path}</div>,
}))
vi.mock('../chat/VoiceInput', () => ({ VoiceInput: () => null }))
vi.mock('../chat/ClaudeChat', () => ({ default: () => <div data-testid="rendered-chat" /> }))
vi.mock('../chat/CodexChat', () => ({ default: () => <div data-testid="rendered-chat" /> }))
vi.mock('../chat/OpenCodeChat', () => ({ default: () => <div data-testid="rendered-chat" /> }))
vi.mock('../chat/PiChat', () => ({ default: () => <div data-testid="rendered-chat" /> }))
vi.mock('../chat/AntigravityChat', () => ({ default: () => <div data-testid="rendered-chat" /> }))
vi.mock('../prompt', () => ({ PromptDialog: () => null }))
vi.mock('../cluster/node-url', () => ({
  currentNodeId: () => '',
  useCurrentNodeId: () => '',
  nodeApi: (path: string) => `/api${path}`,
}))
vi.mock('../../preferences', () => ({
  usePreferences: () => [{ workspace: { dpadOn: false, dpadSide: 'right', dpadHintSeen: true }, keybindings: {}, statusBar: { enabled: true, hidden: [], optIn: [] } }],
  savePreferences: vi.fn(),
  saveWorkspace: vi.fn(),
}))

function solo(name = session) {
  return (
    <I18nProvider>
      <AntApp>
        <WorkspaceStateProvider>
          <SoloTerminal name={name} />
        </WorkspaceStateProvider>
      </AntApp>
    </I18nProvider>
  )
}

function renderSolo(name = session) {
  return render(solo(name))
}

function setPhoneLayout() {
  mocks.layout.size = 'compact'
  mocks.layout.phone = true
  mocks.layout.desktop = false
  mocks.layout.coarse = true
}

beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  history.replaceState(null, '', '#/term/2026-1123-1751-2r6z')
  setSessionLabels({})
  setSessionProjects({})
  resetInspector()
  mocks.inspectorCollapsed = false
  mocks.agent = 'antigravity'
  mocks.antigravityChat = ''
  mocks.probed = false
  mocks.layout.size = 'large'
  mocks.layout.phone = false
  mocks.layout.desktop = true
  mocks.layout.coarse = false
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({ matches: false, addListener: vi.fn(), removeListener: vi.fn() }))
  mocks.api.mockImplementation((_method: string, path: string) => {
    if (path === '/sessions') {
      return Promise.resolve([{ name: '2026-1123-1751-2r6z', label: '原生终端选型-antigravity' }])
    }
    if (path === '/projects') {
      return Promise.resolve({ data: { projects: [{ key: 'roami', name: 'Roami', dir: '/repo', git: true }] } })
    }
    if (path === '/sessions/annotations') {
      return Promise.resolve({
        data: { '2026-1123-1751-2r6z': { primary: { repo: '/repo', worktree: '/repo/.worktrees/task-a', branch: 'feat/demo' } } },
      })
    }
    if (path.endsWith('/cwd')) {
      return Promise.resolve({ data: { dir: '/repo/.worktrees/task-a' } })
    }
    if (path.startsWith('/git/status')) {
      return Promise.resolve({ data: { repo: true, branch: 'feat/demo', ahead: 0, behind: 0, files: ['a.ts'], state: '', conflicts: [] } })
    }
    if (path === '/plugins') {
      return Promise.resolve({ data: [] })
    }
    return Promise.resolve({ data: {} })
  })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

describe('SoloTerminal', () => {
  it('switches between the session and open files in the content bar on desktop', async () => {
    rememberTabInspector(`s:${session}`, { collapsed: false, panel: 'files' })
    const { container } = renderSolo()

    await waitFor(() => {
      expect(container.querySelector('.tt-global-tabs .tt-tabs-wrap')).not.toBeNull()
      expect(screen.getByTestId('solo-inspector').getAttribute('data-scope')).toBe('Roami · 原生终端选型-antigravity')
      expect(screen.getByTestId('solo-inspector').getAttribute('data-dir')).toBe('/repo/.worktrees/task-a')
    })

    const brand = container.querySelector<HTMLAnchorElement>('.tt-solo-brand')
    expect(brand?.getAttribute('href')).toBe('#/home')
    expect(container.querySelector('.tt-session-toolbar')).not.toBeNull()
    expect(screen.getByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeTruthy()
    expect(container.querySelector('.tt-statusbar')).not.toBeNull()
    await waitFor(() => {
      expect(container.querySelector('.tt-statusbar')?.textContent).toContain('feat/demo')
    })

    fireEvent.click(screen.getByRole('button', { name: '搜索' }))
    expect(mocks.openPalette).toHaveBeenCalledOnce()

    fireEvent.click(screen.getByRole('button', { name: '右栏' }))
    expect(mocks.setInspectorCollapsed).toHaveBeenCalledWith(true)

    const first = '/repo/.worktrees/task-a/acceptance.md'
    const second = '/repo/.worktrees/task-a/docs/acceptance.md'
    fireEvent.click(screen.getByRole('button', { name: 'open-file' }))
    fireEvent.click(screen.getByRole('button', { name: 'open-other-file' }))
    const content = within(await screen.findByRole('group', { name: /的对话和文件$/ }))
    expect(content.getByRole('button', { name: second }).getAttribute('aria-current')).toBe('page')
    expect(container.querySelector('.tt-global-tabs .tt-tab-file')).toBeNull()
    expect(screen.queryByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeNull()

    fireEvent.click(content.getByRole('button', { name: first }))
    expect(content.getByRole('button', { name: first }).getAttribute('aria-current')).toBe('page')
    fireEvent.click(screen.getByRole('button', { name: '源码' }))
    expect(screen.getByRole('button', { name: '源码' }).getAttribute('aria-pressed')).toBe('true')

    fireEvent.click(content.getByRole('button', { name: '对话' }))
    expect(content.getByRole('button', { name: '对话' }).getAttribute('aria-current')).toBe('page')
    expect(container.querySelector('.tt-session-toolbar')).not.toBeNull()

    fireEvent.click(content.getByRole('button', { name: second }))
    fireEvent.click(content.getByRole('button', { name: `关闭${second}` }))
    expect(content.getByRole('button', { name: 'acceptance.md' }).getAttribute('aria-current')).toBe('page')
    fireEvent.click(content.getByRole('button', { name: '关闭acceptance.md' }))
    await waitFor(() => {
      expect(screen.queryByRole('group', { name: /的对话和文件$/ })).toBeNull()
      expect(container.querySelector('.tt-session-toolbar')).not.toBeNull()
    })
  })

  it('uses the mobile session header without desktop inspector on phones', async () => {
    setPhoneLayout()

    const { container } = renderSolo()

    await waitFor(() => {
      expect(container.querySelector('.tt-sesshead')).not.toBeNull()
    })
    expect(screen.queryByTestId('solo-inspector')).toBeNull()
    expect(container.querySelector('.tt-solo-brand')).toBeNull()
    expect(container.querySelector('.tt-statusbar')).toBeNull()
    expect(screen.getByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '更多' }))
    const menu = within(screen.getByRole('dialog', { name: '更多' }))
    expect(menu.queryByRole('button', { name: /切换到/ })).toBeNull()
    fireEvent.click(menu.getByRole('button', { name: '关闭' }))

    fireEvent.click(screen.getByRole('button', { name: '收起' }))
    expect(location.hash).toBe('#/home')
  })

  it('remembers rendered chat mode globally across sessions once toggled', async () => {
    mocks.agent = 'claude'
    mocks.probed = true
    const { unmount } = renderSolo()
    const toggle = () => screen.getByRole('button', { name: /切换到(?: Claude 对话|原生终端)/ })
    expect(toggle().getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByTestId('rendered-chat')).toBeNull()

    fireEvent.click(toggle())
    expect(await screen.findByTestId('rendered-chat')).toBeTruthy()
    unmount()

    const other = renderSolo(otherSession)
    expect(toggle().getAttribute('aria-pressed')).toBe('true')
    expect(await screen.findByTestId('rendered-chat')).toBeTruthy()
    fireEvent.click(toggle())
    expect(toggle().getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByTestId('rendered-chat')).toBeNull()
    other.unmount()

    renderSolo()
    expect(toggle().getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByTestId('rendered-chat')).toBeNull()
  })

  it.each([
    ['claude', 'Claude'], ['codex', 'Codex'], ['opencode', 'OpenCode'], ['pi', 'Pi'], ['antigravity', 'Antigravity CLI'],
  ])('puts %s in the same phone menu position and toggles the displayed view on the first tap', async (kind, name) => {
    setPhoneLayout()
    mocks.agent = kind
    mocks.antigravityChat = kind === 'antigravity' ? 'fixture-chat' : ''
    const { rerender, unmount } = renderSolo()

    const openMenu = () => {
      fireEvent.click(screen.getByRole('button', { name: '更多' }))
      return within(screen.getByRole('dialog', { name: '更多' }))
    }
    expect(await screen.findByTestId('rendered-chat')).toBeTruthy()
    const menu = openMenu()
    const toTerminal = menu.getByRole('button', { name: `${name} 切换到原生终端` })
    expect(menu.getAllByRole('button')[1]).toBe(toTerminal)
    expect(menu.queryByRole('button', { name: /^恢复 Codex 会话/ }) !== null).toBe(kind === 'codex')

    fireEvent.click(toTerminal)
    expect(screen.queryByRole('dialog', { name: '更多' })).toBeNull()
    expect(screen.queryByTestId('rendered-chat')).toBeNull()
    mocks.probed = true
    rerender(solo())
    expect(screen.queryByTestId('rendered-chat')).toBeNull()
    unmount()
    renderSolo()
    expect(screen.queryByTestId('rendered-chat')).toBeNull()

    fireEvent.click(openMenu().getByRole('button', { name: `${name} 切换到 ${name} 对话` }))
    expect(await screen.findByTestId('rendered-chat')).toBeTruthy()
  })

  it('omits the Antigravity notice for a different terminal', async () => {
    renderSolo('shell')
    expect(await screen.findByTestId('xterm-canvas')).toBeTruthy()
    expect(screen.queryByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeNull()
  })

  it('shows the Antigravity CLI toggle and rendered chat overlay on desktop once bound, and stays terminal-only when unbound', async () => {
    mocks.agent = 'antigravity'
    mocks.antigravityChat = ''
    const { container, rerender } = renderSolo()
    expect(screen.getByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /切换到 Antigravity CLI 对话/ })).toBeNull()
    expect(screen.queryByTestId('rendered-chat')).toBeNull()

    mocks.antigravityChat = 'linux:42:99'
    rerender(solo())
    expect(screen.queryByText('暂时无法显示当前 Antigravity 对话，可在终端中继续。')).toBeNull()
    const toggle = screen.getByRole('button', { name: /切换到 Antigravity CLI 对话/ })
    expect(toggle.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(toggle)
    const rendered = await screen.findByTestId('rendered-chat')
    expect(rendered).toBeTruthy()
    expect(rendered.parentElement?.className).toBe('tt-chat-overlay')
    expect(container.querySelector('.tt-chat-overlay')).not.toBeNull()
  })

  it('defaults a newly opened unrecorded session to collapsed inspector on desktop', () => {
    mocks.inspectorCollapsed = false
    renderSolo('2026-1215-1400-fresh')
    expect(mocks.setInspectorCollapsed).toHaveBeenCalledWith(true)
  })
})
