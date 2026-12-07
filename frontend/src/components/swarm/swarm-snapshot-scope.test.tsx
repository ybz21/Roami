// @vitest-environment jsdom
import { useLayoutEffect } from 'react'
import { act, cleanup, render, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api, openEventStream } from '../../api'
import { setCurrentNode, useCurrentNodeId } from '../cluster/node-url'
import { useSwarmSnapshot } from './useSwarmSnapshot'

vi.mock('../../api', () => ({ api: vi.fn(), openEventStream: vi.fn() }))
const id = 'sw-' + 'a'.repeat(32)
type Seen = { node: string | null; name?: string; error: boolean; missing: boolean }

function Probe({ seen, capture }: { seen: Seen[]; capture?: (refresh: () => Promise<void>) => void }) {
  const node = useCurrentNodeId()
  const { data, error, missing, refresh } = useSwarmSnapshot(id)
  // Layout effects observe committed children before passive scope cleanup.
  useLayoutEffect(() => { seen.push({ node, name: data?.name, error, missing }); capture?.(refresh) })
  return <span>{data?.name}</span>
}

beforeEach(() => {
  vi.resetAllMocks()
  setCurrentNode('old-node')
  vi.mocked(openEventStream).mockImplementation(async (_path, signal) => new Response(new ReadableStream({
    start(controller) {
      if (signal.aborted) controller.close()
      else signal.addEventListener('abort', () => controller.close(), { once: true })
    },
  })))
})
afterEach(() => { cleanup(); setCurrentNode(null) })

it.each(['snapshot', 'missing', 'error'] as const)('does not commit old-node %s under the new node while its GET is pending', async previous => {
  const seen: Seen[] = []
  const oldNode = 'old-' + previous, newNode = 'new-' + previous
  setCurrentNode(oldNode)
  if (previous === 'snapshot') vi.mocked(api).mockResolvedValueOnce({ data: { id, sequence: 1, name: 'Old team' } })
  else vi.mocked(api).mockRejectedValueOnce(Object.assign(new Error(previous), { status: previous === 'missing' ? 404 : 503 }))
  vi.mocked(api).mockImplementationOnce(() => new Promise(() => {}))
  render(<Probe seen={seen} />)
  await waitFor(() => expect(seen.some(s => previous === 'snapshot' ? s.name === 'Old team' : previous === 'missing' ? s.missing : s.error)).toBe(true))
  act(() => setCurrentNode(newNode))
  const next = seen.filter(s => s.node === newNode)
  expect(next.length).toBeGreaterThan(0)
  expect(next.every(s => !s.name && !s.error && !s.missing)).toBe(true)
})


it('renders the new node snapshot when its pending GET resolves', async () => {
  const seen: Seen[] = []
  setCurrentNode('old-completion')
  vi.mocked(api).mockResolvedValueOnce({ data: { id, sequence: 1, name: 'Old team' } })
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  render(<Probe seen={seen} />)
  await waitFor(() => expect(seen[seen.length - 1]?.name).toBe('Old team'))
  act(() => setCurrentNode('new-completion'))
  await waitFor(() => expect(finish).toBeTypeOf('function'))
  await act(async () => { finish({ data: { id, sequence: 2, name: 'New team' } }) })
  await waitFor(() => expect(seen[seen.length - 1]).toMatchObject({ node: 'new-completion', name: 'New team', error: false, missing: false }))
})

it('ignores a previous node GET that finishes after the new node loaded', async () => {
  const seen: Seen[] = []
  setCurrentNode('old-late')
  let finish!: (value: unknown) => void
  vi.mocked(api).mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  vi.mocked(api).mockResolvedValueOnce({ data: { id, sequence: 1, name: 'New team' } })
  render(<Probe seen={seen} />)
  act(() => setCurrentNode('new-late'))
  await waitFor(() => expect(seen[seen.length - 1]?.name).toBe('New team'))
  await act(async () => { finish({ data: { id, sequence: 2, name: 'Old team' } }) })
  expect(seen.filter(s => s.node === 'new-late').some(s => s.name === 'Old team')).toBe(false)
  expect(seen[seen.length - 1]?.name).toBe('New team')
})

it('retains confirmed data after a same-node refresh failure', async () => {
  const seen: Seen[] = []
  setCurrentNode('same-node-refresh')
  vi.mocked(api).mockResolvedValueOnce({ data: { id, sequence: 1, name: 'Confirmed team' } })
  let refresh!: () => Promise<void>
  render(<Probe seen={seen} capture={value => { refresh = value }} />)
  await waitFor(() => expect(seen[seen.length - 1]?.name).toBe('Confirmed team'))
  vi.mocked(api).mockRejectedValueOnce(Object.assign(new Error('offline'), { status: 503 }))
  await act(async () => { await refresh() })
  expect(seen[seen.length - 1]).toMatchObject({ node: 'same-node-refresh', name: 'Confirmed team', error: true, missing: false })
})

it('applies a paged snapshot and updates one work item without losing its siblings', async () => {
  vi.mocked(api).mockResolvedValueOnce({ data: { id, sequence: 1, name: 'Initial' } })
  let stream!: ReadableStreamDefaultController<Uint8Array>
  vi.mocked(openEventStream).mockImplementation(async (_path, signal) => new Response(new ReadableStream({
    start(controller) {
      stream = controller
      signal.addEventListener('abort', () => controller.close(), { once: true })
    },
  })))
  const { result } = renderHook(() => useSwarmSnapshot(id))
  await waitFor(() => expect(result.current.data?.sequence).toBe(1))
  expect(vi.mocked(openEventStream).mock.calls[0]?.[0]).toContain('format=delta')

  const work = [{ id: 'first', state: 'blocked', dependencies: [{ upstreamId: 'second', revision: 2 }] }, { id: 'second', state: 'running' }]
  const goal = '团队'.repeat(600000)
  const raw = JSON.stringify({ id, sequence: 2, name: 'Paged', work, currentWorkIds: ['first'], goal })
  const frame = (sequence: number, kind: string, payload: unknown) => `data: ${JSON.stringify({ id: sequence, kind, payload })}\n\n`
  const send = (frames: string) => stream.enqueue(new TextEncoder().encode(frames))
  const split = 64 * 1024
  await act(async () => send(frame(2, 'swarm.snapshot.page', { base: null, page: 0, chunk: raw.slice(0, split), final: false })))
  expect(result.current.data?.sequence).toBe(1)
  const pages = []
  for (let offset = split; offset < raw.length; offset += split) {
    pages.push(frame(2, 'swarm.snapshot.page', {
      base: null, page: offset / split, chunk: raw.slice(offset, offset + split), final: offset + split >= raw.length,
    }))
  }
  await act(async () => send(pages.join('')))
  await waitFor(() => expect(result.current.data?.work).toEqual(work))

  const updated = { id: 'second', state: 'succeeded' }
  await act(async () => send(frame(3, 'swarm.delta', { base: 2, patch: { fields: { sequence: 3 }, items: { work: { 1: updated } }, removed: ['currentWorkIds'] } })))
  await waitFor(() => expect(result.current.data?.work).toEqual([work[0], updated]))
  expect(result.current.data?.goal).toBe(goal)
  expect(result.current.data?.currentWorkIds).toBeUndefined()

  await act(async () => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: true })
    document.dispatchEvent(new Event('visibilitychange'))
    Object.defineProperty(document, 'hidden', { configurable: true, value: false })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  expect(vi.mocked(openEventStream).mock.calls[0]?.[1].aborted).toBe(true)
  expect(vi.mocked(openEventStream).mock.calls[1]?.[0]).toContain('after=3&format=delta')
  expect(vi.mocked(api)).toHaveBeenCalledTimes(1)
  expect(result.current.data?.sequence).toBe(3)

  await act(async () => send(
    frame(4, 'swarm.snapshot', { id, sequence: 4, work: [work[0], updated] })
    + frame(5, 'swarm.delta', { base: 4, patch: { fields: { sequence: 5, name: 'Reconnected' }, items: {} } }),
  ))
  await waitFor(() => expect(result.current.data?.name).toBe('Reconnected'))
  expect(vi.mocked(openEventStream)).toHaveBeenCalledTimes(2)
})

it('retains pulse data on failure while accepting subsequent team deltas', async () => {
  const path = '/agent/swarms/' + id
  const pulse = { swarmId: id, state: 'healthy' }
  let failPulse = false
  vi.mocked(api).mockImplementation(async (_method, route) => {
    if (route === path + '/pulse') {
      if (failPulse) throw new Error('offline')
      return { data: pulse }
    }
    return { data: { id, sequence: 1, name: 'Team chat', revision: 1 } }
  })
  let stream!: ReadableStreamDefaultController<Uint8Array>
  vi.mocked(openEventStream).mockImplementation(async () => new Response(new ReadableStream({
    start(controller) { stream = controller },
  })))
  const { result } = renderHook(() => useSwarmSnapshot(id, true))
  await waitFor(() => expect(result.current.pulse).toEqual(pulse))
  failPulse = true
  await act(async () => { await result.current.refreshPulse() })
  expect(result.current.pulseFailed).toBe(true)
  expect(result.current.pulse).toEqual(pulse)
  expect(result.current.error).toBe(false)
  const updated = { id, sequence: 2, name: 'Chat remains available', revision: 2 }
  await act(async () => stream.enqueue(new TextEncoder().encode(`data: ${JSON.stringify({ id: 2, kind: 'swarm.snapshot', payload: updated })}\n\n`)))
  await waitFor(() => expect(result.current.data?.name).toBe(updated.name))
  expect(result.current.error).toBe(false)
  expect(result.current.pulse).toEqual(pulse)
})

it('reads a final pulse on archive and stops cadence and visibility refreshes', async () => {
  const path = '/agent/swarms/' + id
  let archived = false
  vi.mocked(api).mockImplementation(async (_method, route) => ({
    data: route === path + '/pulse' ? { swarmId: id, archived } : { id, sequence: 1, archived },
  }))
  let stream!: ReadableStreamDefaultController<Uint8Array>
  vi.mocked(openEventStream).mockImplementation(async () => new Response(new ReadableStream({
    start(controller) { stream = controller },
  })))
  const { result } = renderHook(() => useSwarmSnapshot(id, true))
  await waitFor(() => expect(result.current.pulse?.archived).toBe(false))
  archived = true
  await act(async () => stream.enqueue(new TextEncoder().encode(`data: ${JSON.stringify({
    id: 2, kind: 'swarm.snapshot', payload: { id, sequence: 2, archived },
  })}\n\n`)))
  await waitFor(() => expect(result.current.pulse?.archived).toBe(true))
  vi.mocked(api).mockClear()
  await act(async () => {
    document.dispatchEvent(new Event('visibilitychange'))
    await result.current.refreshPulse()
  })
  expect(vi.mocked(api).mock.calls.some(([, route]) => route === path + '/pulse')).toBe(false)
})
