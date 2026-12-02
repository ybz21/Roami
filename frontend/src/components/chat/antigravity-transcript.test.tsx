// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { App as AntApp } from 'antd'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider } from '../../view-state'
import AntigravityChat from './AntigravityChat'
import { useTranscript } from './useTranscript'
import type { ReactNode } from 'react'

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const api = vi.hoisted(() => vi.fn())
vi.mock('../../api', () => ({ api: (...args: unknown[]) => api(...args), upload: vi.fn(), makeClipboardImageFile: vi.fn() }))
beforeEach(() => {
  localStorage.clear()
  localStorage.setItem('ttmux-locale', 'zh-CN')
  vi.stubGlobal('CSS', { escape: (s: string) => s })
  vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  vi.stubGlobal('matchMedia', vi.fn().mockReturnValue({
    matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(), addListener: vi.fn(), removeListener: vi.fn(),
  }))
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

const Wrapper = ({ children }: { children: ReactNode }) => <I18nProvider><AntApp><WorkspaceStateProvider>{children}</WorkspaceStateProvider></AntApp></I18nProvider>
const result = (file: string, id: string) => ({ data: { file, nextOffset: file ? 100 : 0, replace: true,
  messages: id ? [{ id, role: 'assistant', blocks: [{ kind: 'text', text: id }] }] : [] } })

it('replaces the active conversation and revalidates when reopened', async () => {
  api.mockReset().mockResolvedValueOnce(result('stream-a', 'first')).mockResolvedValueOnce(result('stream-b', 'second'))
    .mockResolvedValue({ data: { file: 'stream-b', nextOffset: 100, messages: [] } })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.map(m => m.id)).toEqual(['second']))
  expect(api.mock.calls[0][1]).toContain('binding=launch')
  api.mockResolvedValue(result('', ''))
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  // 切回先显示缓存（不闪屏/不落顶），重校验到达后再清掉失效绑定
  expect(hook.result.current.msgs.map(m => m.id)).toEqual(['second'])
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe(''))
  expect(hook.result.current.msgs).toEqual([])
})

it('clears a visible snapshot when the next poll times out', async () => {
  vi.useFakeTimers()
  try {
    api.mockReset().mockResolvedValueOnce(result('stream-a', 'first'))
      .mockImplementation((_method, _path, _body, { signal }) => new Promise((_, reject) => {
        signal.addEventListener('abort', () => reject(new Error('aborted')), { once: true })
      }))
    const hook = renderHook(() => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', interval: 30 }),
      { wrapper: Wrapper })
    await act(async () => { await vi.advanceTimersByTimeAsync(1) })
    expect(hook.result.current.msgs.map(m => m.id)).toEqual(['first'])
    await act(async () => { await vi.advanceTimersByTimeAsync(15_030) })
    expect(api).toHaveBeenCalledTimes(2)
    expect(hook.result.current.msgs).toEqual([])
    expect(hook.result.current.err).toBeTruthy()
  } finally {
    cleanup()
    vi.useRealTimers()
  }
})

it.each(['', 'stream-b'])('clears and revalidates when pagination returns file %j', async invalidFile => {
  const first = result('stream-a', 'first')
  api.mockReset().mockResolvedValueOnce({ data: { ...first.data, before: 20, truncated: true } })
    .mockResolvedValueOnce(result(invalidFile, ''))
    .mockResolvedValue(result('', ''))
  const hook = renderHook(() => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch' }),
    { wrapper: Wrapper })
  await waitFor(() => expect(hook.result.current.hasEarlier).toBe(true))
  await act(async () => { await hook.result.current.loadEarlier() })
  expect(hook.result.current.msgs).toEqual([])
  expect(hook.result.current.hasEarlier).toBe(false)
  expect(api.mock.calls[1][1]).toContain('before=20')
  expect(api.mock.calls[2][1]).toContain('offset=0')
})

it('keeps the conversation visible across a tab switch instead of flashing empty', async () => {
  api.mockReset().mockResolvedValue(result('stream-a', 'hello'))
  const view = render(<AntigravityChat name="agy-sess" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText('hello')).toBeTruthy()
  // 切到别的标签（active=false）再切回：缓存快照即时复现，不闪「加载对话记录…」
  view.rerender(<AntigravityChat name="agy-sess" identity="linux:42:99" active={false} />)
  view.rerender(<AntigravityChat name="agy-sess" identity="linux:42:99" active />)
  expect(screen.getByText('hello')).toBeTruthy()
  expect(screen.queryByText('加载对话记录…')).toBeNull()
})

it('keeps loaded earlier history when a background rewrite revalidates on switch-back', async () => {
  const gen = (n: number, p: string) => Array.from({ length: n }, (_, i) => ({ id: `${p}${i}`, role: 'assistant', blocks: [{ kind: 'text', text: `${p}${i}` }] }))
  let appended = false
  api.mockReset().mockImplementation((_m: string, url: string) => {
    const q = new URLSearchParams(url.split('?')[1])
    const before = q.get('before'), offset = Number(q.get('offset')), tail = Number(q.get('tail')), reqFile = q.get('file')
    if (before) return Promise.resolve({ data: { file: 'hashA', before: 0, truncated: false, messages: gen(50, 'e') } })
    if (offset === 0) return Promise.resolve({ data: { file: 'hashA', nextOffset: 1000, replace: true, truncated: true, before: 500, messages: gen(50, 'm') } })
    // 切走期间后台追加 → 哈希变 hashB：按请求的 tail 返回整窗（tail 盖不住已加载历史就会丢页落顶）
    if (appended && reqFile !== 'hashB') return Promise.resolve({ data: { file: 'hashB', nextOffset: 2000, replace: true, truncated: true, before: 600, messages: gen(tail, 'r') } })
    return Promise.resolve({ data: { file: appended ? 'hashB' : 'hashA', nextOffset: offset, messages: [] } })
  })
  const hook = renderHook(({ active }) => useTranscript('roami-session', undefined, 'antigravity-transcript', { identity: 'launch', active, interval: 30 }),
    { wrapper: Wrapper, initialProps: { active: true } })
  await waitFor(() => expect(hook.result.current.msgs.length).toBe(50))
  await act(async () => { await hook.result.current.loadEarlier() })
  expect(hook.result.current.msgs.length).toBe(100)
  appended = true
  hook.rerender({ active: false })
  hook.rerender({ active: true })
  // 首帧仍显示缓存的 100 条（不闪屏）
  expect(hook.result.current.msgs.length).toBe(100)
  // 等重校验完成：tail 盖住整窗，历史不被覆盖回 50
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe('hashB'))
  expect(hook.result.current.msgs.length).toBe(100)
})

it('shows a permissions hint when the transcript cannot be read', async () => {
  api.mockReset().mockRejectedValue(new Error('ANTIGRAVITY_TRANSCRIPT_PERMISSIONS'))
  render(<AntigravityChat name="agy-sess" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText(/请检查节点上 ~\/.gemini/)).toBeTruthy()
  expect(screen.queryByText('暂无对话记录。')).toBeNull()
})

it('renders interactive AntigravityChat with paired tool calls, model status, and composer send', async () => {
  const onSend = vi.fn().mockResolvedValue(undefined)
  api.mockReset().mockResolvedValue({
    data: {
      file: 'stream-rich',
      nextOffset: 240,
      replace: true,
      pending: false,
      status: { model: 'gemini-4-neon-high', used: 12000, window: 1000000 },
      messages: [
        { id: '0', role: 'user', blocks: [{ kind: 'text', text: 'Check tests' }] },
        {
          id: '100', role: 'assistant', blocks: [
            { kind: 'thinking', text: 'Run vitest first' },
            { kind: 'tool_use', id: 'agy-100-0', name: 'run_command', input: JSON.stringify({ command: 'npm test', description: 'Run unit tests' }) },
            { kind: 'text', text: 'All tests passed.' },
          ],
        },
        { id: '200', role: 'tool', blocks: [{ kind: 'tool_result', toolUseId: 'agy-100-0', text: 'ok' }] },
      ],
    },
  })
  render(<AntigravityChat name="agy-sess" identity="linux:42:99" active onSend={onSend} />, { wrapper: Wrapper })
  expect(await screen.findByText('All tests passed.')).toBeTruthy()
  expect(screen.getByText('npm test')).toBeTruthy()
  expect(screen.getByText('gemini-4-neon-high')).toBeTruthy()

  const textarea = screen.getByRole('textbox')
  fireEvent.change(textarea, { target: { value: 'Follow up' } })
  fireEvent.click(screen.getByRole('button', { name: '发送' }))
  await waitFor(() => expect(onSend).toHaveBeenCalledWith('Follow up'))
})

it('counts paired tool errors in status bar and jumps to the visible call message', async () => {
  const scrollIntoView = vi.fn()
  Element.prototype.scrollIntoView = scrollIntoView
  api.mockReset().mockResolvedValue({
    data: {
      file: 'stream-err',
      nextOffset: 240,
      replace: true,
      pending: false,
      status: { model: 'gemini-4-neon-high', used: 12000, window: 1000000 },
      messages: [
        { id: '0', role: 'user', blocks: [{ kind: 'text', text: 'Run failing check' }] },
        {
          id: '100', role: 'assistant', blocks: [
            { kind: 'tool_use', id: 'agy-100-0', name: 'run_command', input: JSON.stringify({ command: 'false', description: 'Fail command' }) },
          ],
        },
        { id: '200', role: 'tool', blocks: [{ kind: 'tool_result', toolUseId: 'agy-100-0', text: 'Command exited with code 1.', isError: true }] },
        { id: '300', role: 'assistant', blocks: [{ kind: 'text', text: 'The command failed.' }] },
      ],
    },
  })
  const { container } = render(<AntigravityChat name="agy-err" identity="linux:42:99" active />, { wrapper: Wrapper })
  expect(await screen.findByText('The command failed.')).toBeTruthy()
  const errBtn = await screen.findByRole('button', { name: '1' })
  fireEvent.click(errBtn)
  const callEl = container.querySelector('[data-msg-id="100"]')
  expect(callEl).toBeTruthy()
  expect(callEl?.classList.contains('cc-flash')).toBe(true)
  expect(scrollIntoView).toHaveBeenCalledTimes(1)
})
