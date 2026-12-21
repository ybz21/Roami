// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { pollWhileVisible } from './visible-poll'

afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks() })

it('pauses scheduled work while hidden and resumes with one immediate request', async () => {
  vi.useFakeTimers()
  let hidden = false
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
  const load = vi.fn(async () => {})
  const poll = pollWhileVisible(load, 1000)
  await vi.advanceTimersByTimeAsync(0)
  expect(load).toHaveBeenCalledTimes(1)
  hidden = true
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.advanceTimersByTimeAsync(5000)
  expect(load).toHaveBeenCalledTimes(1)
  hidden = false
  document.dispatchEvent(new Event('visibilitychange'))
  await vi.advanceTimersByTimeAsync(0)
  expect(load).toHaveBeenCalledTimes(2)
  poll.stop()
  await vi.advanceTimersByTimeAsync(5000)
  expect(load).toHaveBeenCalledTimes(2)
})

it('aborts an in-flight request when stopped', async () => {
  let reject!: (reason?: unknown) => void
  let signal!: AbortSignal
  const poll = pollWhileVisible(current => {
    signal = current
    return new Promise((_resolve, fail) => { reject = fail })
  }, 1000)
  poll.stop()
  expect(signal.aborted).toBe(true)
  reject(new Error('aborted'))
})
