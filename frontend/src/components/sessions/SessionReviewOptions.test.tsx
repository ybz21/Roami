// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { useReviewDraft } from './SessionReviewOptions'
import SessionReviewStatus from './SessionReviewStatus'
import type { AgentDefinition } from '../../agent-registry'

const state = vi.hoisted(() => ({
  overview: { value: [] as any[] },
  api: vi.fn(),
}))

vi.mock('../../api', () => ({ api: (...args: any[]) => state.api(...args) }))
vi.mock('../../session-overview', () => ({ useSessionOverview: () => state.overview }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false }) }))

afterEach(() => {
  cleanup()
  state.overview = { value: [] }
  state.api.mockReset()
})

const agents: AgentDefinition[] = [
  { kind: 'claude', displayName: 'Claude', command: 'claude', interactive: true, models: false, canInstall: false },
  { kind: 'codex', displayName: 'Codex', command: 'codex', interactive: true, models: false, canInstall: false },
  { kind: 'native', displayName: 'Roami', command: '', interactive: true, models: false, canInstall: false },
  { kind: 'mcode', displayName: 'MCode', command: 'mcode', interactive: true, models: false, canInstall: false },
]

it('keeps reviewer list equal to the full agent list including Roami native and MCode without trigger selector', () => {
  const { result } = renderHook(() => useReviewDraft('native', agents, true))
  expect(result.current.available).toBe(true)
  expect(result.current.agents.map(a => a.kind)).toEqual(['claude', 'codex', 'native', 'mcode'])
  act(() => {
    result.current.toggle()
    result.current.setChoice('native')
  })
  expect(result.current.intent({} as any)).toEqual({ agent: 'native', command: '' })
  act(() => {
    result.current.setChoice('mcode')
  })
  expect(result.current.intent({ mcodeCommand: '/opt/bin/mcode --model custom/demo' } as any)).toEqual({
    agent: 'mcode',
    command: '/opt/bin/mcode --model custom/demo',
  })
})

it('renders SessionReviewStatus for host-managed Roami sessions, opens peer, and supports manual submit', async () => {
  state.api.mockResolvedValue({ data: { version: 'abc' } })
  state.overview = {
    value: [
      { name: '2026-1217-1000-auth', label: 'task', agent: 'native', nativeSessionId: 'author-uuid', running: false, waiting: false, dormant: false, lastActivity: 1, review: { peer: '2026-1217-1000-revw', role: 'author', phase: 'waiting' } },
      { name: '2026-1217-1000-revw', label: 'review', agent: 'native', nativeSessionId: 'reviewer-uuid', running: true, waiting: false, dormant: false, lastActivity: 1, review: { peer: '2026-1217-1000-auth', role: 'reviewer', phase: 'waiting' } },
    ],
  }
  const open = vi.fn()
  render(<SessionReviewStatus name="2026-1217-1000-auth" open={open} />)
  expect(screen.getByRole('status').textContent).toContain('session.review.phase.waiting')
  fireEvent.click(screen.getByRole('button', { name: 'session.review.submitNow' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/sessions/2026-1217-1000-auth/review/submit'))
  screen.getByRole('button', { name: 'session.review.openReviewer' }).click()
  expect(open).toHaveBeenCalledWith('2026-1217-1000-revw')
})
