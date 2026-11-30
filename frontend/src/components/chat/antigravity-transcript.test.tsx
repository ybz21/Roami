// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { WorkspaceStateProvider } from '../../view-state'
import { useTranscript } from './useTranscript'
import type { ReactNode } from 'react'

const api = vi.hoisted(() => vi.fn())
vi.mock('../../api', () => ({ api: (...args: unknown[]) => api(...args) }))
afterEach(cleanup)

const Wrapper = ({ children }: { children: ReactNode }) => <WorkspaceStateProvider>{children}</WorkspaceStateProvider>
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
  expect(hook.result.current.msgs).toEqual([])
  await waitFor(() => expect(hook.result.current.resolvedFile).toBe(''))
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
