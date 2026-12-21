// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import { ChatShell } from './ChatShell'
import ExecutorSessionChat from './ExecutorSessionChat'
import { SESSION_VIEW_MODE_KEY } from './session-view-mode'

const inventory = vi.hoisted(() => ({ kinds: {} as Record<string, string>, mcodeChat: {} as Record<string, string>, antigravityChat: {} as Record<string, string> }))
vi.mock('../../agent-kind', async importOriginal => ({
  ...await importOriginal<typeof import('../../agent-kind')>(),
  useAgentKindInventory: () => ({ value: inventory, loaded: true }),
}))

vi.mock('../terminal/Terminal', () => ({
  default: ({ name, active }: { name: string; active: boolean }) => (
    <div data-testid={`terminal-${name}`} data-active={String(active)}>{name}</div>
  ),
}))

const mkMessages = (n: number) => Array.from({ length: n }, (_, i) => ({
  id: `m-${i}`,
  role: i % 2 === 0 ? 'user' as const : 'assistant' as const,
  final: true,
  blocks: [{ kind: 'text' as const, text: `message ${i}` }],
}))

beforeEach(() => {
  localStorage.clear()
  sessionStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  inventory.kinds = {}
  inventory.mcodeChat = {}
  inventory.antigravityChat = {}
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    unobserve() {}
    disconnect() {}
  })
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
    matches: false,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
  }))
  vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ data: { file: '', nextOffset: 0, messages: [] } }), {
    headers: { 'Content-Type': 'application/json' },
  })))
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe('universal session render-mode memory', () => {
  it('remembers terminal/rendered toggle globally across different sessions', async () => {
    const first = render(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ExecutorSessionChat sessionId="sess-a" executor="claude" onSend={vi.fn()} />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )

    // Starts in rendered mode by default; toggle to terminal in sess-a.
    fireEvent.click(first.getByRole('button', { name: '切换到原生终端' }))
    expect(localStorage.getItem(SESSION_VIEW_MODE_KEY)).toBe('terminal')
    expect(screen.getByTestId('terminal-sess-a').getAttribute('data-active')).toBe('true')
    first.unmount()

    // Opening a completely different session (sess-b) inherits terminal automatically.
    const second = render(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ExecutorSessionChat sessionId="sess-b" executor="codex" onSend={vi.fn()} />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )
    expect(screen.getByTestId('terminal-sess-b').getAttribute('data-active')).toBe('true')

    // Toggle back to rendered in sess-b -> sess-c opens directly in rendered mode.
    fireEvent.click(second.getByRole('button', { name: '切换到 Codex 对话' }))
    expect(localStorage.getItem(SESSION_VIEW_MODE_KEY)).toBe('chat')
    expect(screen.getByTestId('terminal-sess-b').getAttribute('data-active')).toBe('false')
    second.unmount()

    render(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ExecutorSessionChat sessionId="sess-c" executor="claude" onSend={vi.fn()} />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )
    expect(screen.queryByTestId('terminal-sess-c')).toBeNull()
  })
})

describe('ChatShell initial scroll and reading-position persistence', () => {
  it('opens at the bottom by default and restores scrolled-up reading position after remount', () => {
    const msgs = mkMessages(40)
    const mount = () => render(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ChatShell
          name="sess-scroll"
          agent="claude"
          accent="var(--accent)"
          placeholder="说点什么"
          messages={msgs}
          renderMessage={m => <div data-mid={m.id}>{m.id}</div>}
        />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )

    const view1 = mount()
    const transcript1 = view1.container.querySelector('.conversation-transcript') as HTMLDivElement
    const box1 = transcript1.parentElement as HTMLDivElement
    Object.defineProperty(box1, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(box1, 'scrollHeight', { configurable: true, value: 2400 })

    // Trigger layout with settled height -> stays pinned at bottom.
    view1.rerender(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ChatShell
          name="sess-scroll"
          agent="claude"
          accent="var(--accent)"
          placeholder="说点什么"
          messages={[...msgs]}
          renderMessage={m => <div data-mid={m.id}>{m.id}</div>}
        />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )
    expect(box1.scrollTop).toBe(2400)

    // User scrolls up to read earlier messages around top=680.
    box1.scrollTop = 680
    fireEvent.scroll(box1)
    view1.unmount()

    // Reopening the session (even with a fresh WorkspaceStateProvider, like after reload) restores top=680.
    const view2 = mount()
    const transcript2 = view2.container.querySelector('.conversation-transcript') as HTMLDivElement
    const box2 = transcript2.parentElement as HTMLDivElement
    Object.defineProperty(box2, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(box2, 'scrollHeight', { configurable: true, value: 2400 })
    view2.rerender(
      <WorkspaceStateProvider><I18nProvider><AntApp>
        <ChatShell
          name="sess-scroll"
          agent="claude"
          accent="var(--accent)"
          placeholder="说点什么"
          messages={[...msgs]}
          renderMessage={m => <div data-mid={m.id}>{m.id}</div>}
        />
      </AntApp></I18nProvider></WorkspaceStateProvider>,
    )
    expect(box2.scrollTop).toBe(680)
  })
})
