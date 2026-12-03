// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { RaceComparePanel, type Race } from './Race'

const test = vi.hoisted(() => ({ api: vi.fn() }))
vi.mock('../../api', () => ({ api: (...args: unknown[]) => test.api(...args) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../session-overview', () => ({ useSessionOverview: () => ({ value: [{ name: 's1', running: true }], failed: false }) }))
vi.mock('../../agent-kind', async () => {
  const actual = await vi.importActual<typeof import('../../agent-kind')>('../../agent-kind')
  return { ...actual, useAgentKinds: () => ({}) }
})
vi.mock('../files/DiffView', () => ({ default: ({ text }: { text: string }) => <div>{text}</div> }))

const race: Race = {
  id: 'r1', name: 'Race', dir: '/repo', base: 'main', prompt: 'p', createdAt: '', status: 'running',
  contestants: [{ session: 's1', label: 's1', agent: 'claude', branch: 'b', path: '/lane', status: 'running' }],
}
beforeEach(() => {
  window.matchMedia = vi.fn().mockReturnValue({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} }) as never
  test.api.mockReset().mockImplementation((method: string, path: string) => {
    if (path.startsWith('/git/worktrees')) return Promise.resolve({ data: [{ path: '/lane', dirty: 0, untracked: 0 }] })
    if (path.includes('file=b')) return Promise.resolve({ data: { diff: 'CONTENT b' } })
    if (path.includes('file=a')) return Promise.resolve({ data: { diff: 'CONTENT a' } })
    if (path.startsWith('/git/worktree/diff')) return Promise.resolve({ data: { committed: { files: [{ path: 'a' }, { path: 'b' }] }, workingTree: { files: [] } } })
    return Promise.resolve({ data: null })
  })
})
afterEach(cleanup)

it('loads the selected file diff immediately and ignores the previous file content', async () => {
  render(<RaceComparePanel race={race} onClose={vi.fn()} openTerm={vi.fn()} onChanged={vi.fn()} />)
  await waitFor(() => expect(screen.getByText('CONTENT a')).toBeTruthy())
  fireEvent.click(screen.getAllByRole('button', { name: 'race.selectFile' })[1])
  await waitFor(() => expect(screen.getByText('CONTENT b')).toBeTruthy())
  expect(screen.queryByText('CONTENT a')).toBeNull()
  expect(test.api.mock.calls.some(call => call[0] === 'GET' && String(call[1]).includes('file=b'))).toBe(true)
  expect(test.api.mock.calls.every(call => !String(call[1]).startsWith('/sessions'))).toBe(true)
})
