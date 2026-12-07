// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import ExecutorSessionChat from './ExecutorSessionChat'

vi.mock('../terminal/Terminal', () => ({ default: ({ name, active }: { name: string; active: boolean }) =>
  <div data-testid="terminal" data-active={active}>{name}</div>,
}))

const historyFile = '/fixture/claude/history.jsonl'
const reply = (id: string, text: string) => ({ id, role: 'assistant', final: true, blocks: [{ kind: 'text', text }] })

beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
    matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(),
  }))
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals() })

function mountChat(actionsContainer?: HTMLElement) {
  return render(<WorkspaceStateProvider><I18nProvider><AntApp>
    <ExecutorSessionChat sessionId="qa-member" sessionIdentity="native:host:qa-member" executor="claude" storageKey="qa-member-view" onSend={vi.fn()} actionsContainer={actionsContainer} />
  </AntApp></I18nProvider></WorkspaceStateProvider>)
}

function stubTranscript(transcript: (query: URLSearchParams) => unknown) {
  vi.stubGlobal('fetch', vi.fn(async (resource: string | URL | Request) => {
    const url = new URL(String(resource), 'http://fixture')
    const data = url.pathname.endsWith('/qa-member/transcript') ? transcript(url.searchParams) : {}
    return new Response(JSON.stringify({ data }), { headers: { 'Content-Type': 'application/json' } })
  }))
}

it('offers a direct return to the terminal when Claude has no history', async () => {
  stubTranscript(() => ({ file: '', nextOffset: 0, messages: [] }))
  mountChat()
  const hint = await screen.findByText('暂无对话记录。')
  const empty = hint.closest('.conversation-transcript-empty') as HTMLElement
  fireEvent.click(within(empty).getByRole('button', { name: '切换到原生终端' }))
  expect(screen.getByTestId('terminal').getAttribute('data-active')).toBe('true')
  expect(screen.queryByText('暂无对话记录。')).toBeNull()
  expect(localStorage.getItem('qa-member-view')).toBe('terminal')
})

it('closes the phone action disclosure after switching views', async () => {
  stubTranscript(() => ({ file: '', nextOffset: 0, messages: [] }))
  const menu = document.createElement('details')
  const actions = document.createElement('div')
  menu.open = true
  menu.append(actions)
  document.body.append(menu)
  try {
    mountChat(actions)
    fireEvent.click(within(actions).getByRole('button', { name: '切换到原生终端' }))
    expect(menu.open).toBe(false)
    expect(screen.getByTestId('terminal').getAttribute('data-active')).toBe('true')
  } finally {
    menu.remove()
  }
})

it('renders history and new output when switching modes while retaining the terminal', async () => {
  vi.useFakeTimers()
  localStorage.setItem('qa-member-view', 'terminal')
  const transcript = vi.fn((query: URLSearchParams) => Number(query.get('offset')) === 0
    ? { file: historyFile, nextOffset: 100, messages: [reply('old', 'Recovered member history')] }
    : { file: historyFile, nextOffset: 180, messages: [reply('new', 'Next member reply')] })
  stubTranscript(transcript)
  const { container } = mountChat()
  const terminal = screen.getByTestId('terminal')
  const toggle = () => fireEvent.click(container.querySelector('.agent-view-toggle') as HTMLElement)
  expect(transcript).not.toHaveBeenCalled()
  toggle()
  await act(async () => {})
  expect(screen.getByText('Recovered member history')).toBeTruthy()
  expect(terminal.getAttribute('data-active')).toBe('false')
  toggle()
  expect(screen.getByTestId('terminal')).toBe(terminal)
  expect(terminal.getAttribute('data-active')).toBe('true')
  await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
  expect(transcript).toHaveBeenCalledTimes(1)
  toggle()
  await act(async () => {})
  expect(transcript.mock.calls[1][0].get('file')).toBe(historyFile)
  expect(transcript.mock.calls[1][0].get('offset')).toBe('100')
  expect(screen.getByText('Recovered member history')).toBeTruthy()
  expect(screen.getByText('Next member reply')).toBeTruthy()
})
