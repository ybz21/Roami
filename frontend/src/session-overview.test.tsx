// @vitest-environment jsdom
import { cleanup, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useSessionOverview } from './session-overview'
import type { LifecycleOperation } from './components/sessions/session-lifecycle'

const state = vi.hoisted(() => ({ items: [] as any[], operations: [] as LifecycleOperation[] }))
vi.mock('./session-poll', () => ({ createSessionPoll: () => () => ({ value: state.items, loaded: true }) }))
vi.mock('./components/sessions/session-lifecycle', () => ({
  useSessionLifecycle: () => ({ value: state.operations }),
  lifecycleEnded: (op: LifecycleOperation) => ['succeeded', 'cancelled'].includes(op.state),
}))
afterEach(cleanup)

it('hides an accepted closure before stop receipts arrive and keeps it hidden after completion', () => {
  state.items = [{ name: 'closing', label: 'Closing' }, { name: 'remaining', label: 'Remaining' }]
  const op: LifecycleOperation = { operationId: 'close', resourceId: 'closing', requestKey: 'key', kind: 'close', intent: {}, state: 'queued', stage: 'accepted', revision: 1, cancelRequested: false, receipts: {}, acceptedAt: 1, updatedAt: 1 }
  state.operations = [op]
  const view = renderHook(() => useSessionOverview())
  expect(view.result.current.value.map(item => item.name)).toEqual(['remaining'])
  expect(view.result.current.closingNames.has('closing')).toBe(true)
  state.operations = [{ ...op, state: 'succeeded' }]
  view.rerender()
  expect(view.result.current.value.map(item => item.name)).toEqual(['remaining'])
  state.operations = [{ ...op, state: 'cancelled' }]
  view.rerender()
  expect(view.result.current.closingNames.size).toBe(0)
  expect(view.result.current.value.map(item => item.name)).toEqual(['closing', 'remaining'])
})

it('preserves launch agent kind on preparing and attention create operations', () => {
  state.items = []
  state.operations = [
    {
      operationId: 'create-agy', resourceId: '2026-1215-1346-yyms', requestKey: 'k1', kind: 'create',
      intent: { dir: '/repo', projectId: 'p1', launch: { command: 'agy', agent: 'antigravity', task: '', preamble: '', taskHeading: '', setupHeading: '', fileBase: '', autoReview: false } },
      state: 'attention', stage: 'workspace', revision: 1, cancelRequested: false, receipts: {}, acceptedAt: 1000, updatedAt: 2000,
    },
    {
      operationId: 'create-shell', resourceId: '2026-1215-1347-sh00', requestKey: 'k2', kind: 'create',
      intent: { dir: '/repo', projectId: 'p1', launch: { command: '', agent: 'none', task: '', preamble: '', taskHeading: '', setupHeading: '', fileBase: '', autoReview: false } },
      state: 'running', stage: 'workspace', revision: 1, cancelRequested: false, receipts: {}, acceptedAt: 1000, updatedAt: 2000,
    },
    {
      operationId: 'create-native', resourceId: 'roami:20261216T125645123Z-a1b2c3d4e5f6', requestKey: 'k3', kind: 'create',
      intent: { name: 'Roami task', dir: '/repo', projectId: 'p1', launch: { command: '', agent: 'native', task: 'Fix', preamble: '', taskHeading: '', setupHeading: '', fileBase: '', autoReview: false } },
      state: 'running', stage: 'workspace', revision: 1, cancelRequested: false, receipts: {}, acceptedAt: 1000, updatedAt: 2000,
    },
  ]
  const view = renderHook(() => useSessionOverview())
  const byName = Object.fromEntries(view.result.current.value.map(item => [item.name, item]))
  expect(byName['2026-1215-1346-yyms'].agent).toBe('antigravity')
  expect(byName['2026-1215-1346-yyms'].lifecycle).toBe('attention')
  expect(byName['2026-1215-1347-sh00'].agent).toBeUndefined()
  expect(byName['2026-1215-1347-sh00'].lifecycle).toBe('preparing')
  expect(byName['roami:20261216T125645123Z-a1b2c3d4e5f6'].agent).toBe('native')
  expect(byName['roami:20261216T125645123Z-a1b2c3d4e5f6'].lifecycle).toBe('preparing')
})
