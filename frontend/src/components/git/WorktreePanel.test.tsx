// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { setCurrentNode } from '../cluster/node-url'
import WorktreePanel from './WorktreePanel'

const ui = vi.hoisted(() => ({ confirm: vi.fn(), warning: vi.fn(), error: vi.fn(), success: vi.fn() }))
vi.mock('antd', async importOriginal => ({
  ...await importOriginal<typeof import('antd')>(),
  App: { useApp: () => ({ message: ui, modal: ui }) },
}))
vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string, vars?: { count?: number }) => vars?.count === undefined ? key : `${key} ${vars.count}` }) }))
vi.mock('../../layout', () => ({ useLayout: () => ({ desktop: true }) }))
vi.mock('../sessions/DirPicker', () => ({ recentDirs: () => [] }))
vi.mock('../files/DiffView', () => ({ default: () => null }))

const wt = (branch: string) => ({
  branch, path: `/repo/.worktrees/${branch}`, head: `head-${branch}`, base: 'main',
  dirty: 0, untracked: 0, sessions: null, mergedInto: 'main',
})
const a = wt('visible-a')
const b = wt('visible-b')
const single = wt('single')
const dirty = { ...wt('visible-dirty'), dirty: 1, untracked: 1 }
const row = (branch: string) => within(screen.getByText(branch, { exact: true }).closest('div[style*="position: relative"]') as HTMLElement)
const postCalls = () => vi.mocked(api).mock.calls.filter(([method]) => method === 'POST')
const cleanupRequest = ({ path, branch, head }: ReturnType<typeof wt>) => ['POST', '/git/worktree/cleanup-merged', { path, branch, head }]
const mount = () => render(<WorktreePanel open onClose={vi.fn()} initialDir="/repo" embedded />)
const cleanupButton = () => screen.getByRole<HTMLButtonElement>('button', { name: 'worktree.cleanupMerged' })

beforeEach(() => {
  vi.resetAllMocks()
  ui.confirm.mockReturnValue({ destroy: vi.fn(), update: vi.fn() })
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn() }))
})
afterEach(() => { cleanup(); setCurrentNode(null) })

it('cleans only visible safe orphans and refreshes counts, preserving a late protected worktree', async () => {
  let inventory = [a, b, single, dirty,
    { ...wt('visible-external'), external: true },
    { ...wt('visible-locked'), locked: true },
    { ...wt('visible-missing'), statusUnavailable: true },
    { ...wt('visible-missing-head'), head: '' },
    { ...wt('visible-prunable'), prunable: true },
    { ...wt('visible-live'), sessions: [{ session: 'active' }] },
    { ...wt('visible-unmerged'), mergedInto: '' },
  ]
  vi.mocked(api).mockImplementation(async (method, url, target) => {
    if (url.includes('/diff?')) return { data: {} }
    if (method === 'GET') return { data: inventory }
    if (target.path === b.path) {
      inventory = inventory.map(w => w.path === b.path ? { ...w, untracked: 1 } : w)
      throw Object.assign(new Error('dirty'), { apiError: { code: 'WORKTREE_DIRTY' } })
    }
    inventory = inventory.filter(w => w.path !== target.path)
    return { data: { ok: true } }
  })
  mount()
  fireEvent.click(await screen.findByText('worktree.orphan 9'))
  const filter = screen.getByPlaceholderText('worktree.filterPlaceholder')
  fireEvent.change(filter, { target: { value: 'visible' } })
  expect(row(dirty.branch).getByText('worktree.changesToReview 2')).toBeTruthy()
  expect(row(dirty.branch).queryByRole('button', { name: /worktree.mergeInto/ })).toBeNull()
  fireEvent.click(row(dirty.branch).getByRole('button', { name: 'worktree.compare' }))
  expect(api).toHaveBeenCalledWith('GET', `/git/worktree/diff?path=${encodeURIComponent(dirty.path)}`)
  fireEvent.click(cleanupButton())
  expect(postCalls()).toEqual([])
  expect(ui.confirm.mock.calls[0][0].content).toBe('project.cleanupConfirmDesc 2')
  await act(async () => { await ui.confirm.mock.calls[0][0].onOk() })
  expect(postCalls()).toEqual([cleanupRequest(a), cleanupRequest(b)])
  expect(ui.warning).toHaveBeenCalledOnce()
  await screen.findByText('worktree.orphan 8')
  expect(screen.queryByText(a.branch)).toBeNull()
  expect(row(b.branch).getByText('worktree.changesToReview 1')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'worktree.cleanupMerged' })).toBeNull()

  fireEvent.change(filter, { target: { value: 'single' } })
  ui.confirm.mock.calls[0][0].afterClose()
  fireEvent.click(row(single.branch).getByRole('button', { name: 'project.cleanup' }))
  await act(async () => { await ui.confirm.mock.calls[1][0].onOk() })
  expect(postCalls()).toEqual([cleanupRequest(a), cleanupRequest(b), cleanupRequest(single)])
  await screen.findByText('worktree.orphan 7')
  expect(screen.queryByText(single.branch)).toBeNull()
})

it('keeps the external manual delete confirmation and disables quick cleanup while the snapshot is stale', async () => {
  const external = { ...wt('external'), external: true }
  let failed = false
  vi.mocked(api).mockImplementation(async () => {
    if (failed) throw new Error('unavailable')
    return { data: [a, external] }
  })
  mount()
  await screen.findByText(external.branch)
  fireEvent.click(row(external.branch).getByRole('button', { name: 'worktree.delete' }))
  expect(ui.confirm.mock.calls[0][0]).toMatchObject({ title: 'worktree.deleteLossTitle', okButtonProps: { danger: true } })
  expect(postCalls()).toEqual([])
  fireEvent.click(screen.getByText('worktree.orphan 1'))
  failed = true
  fireEvent(document, new Event('visibilitychange'))
  await screen.findByText('worktree.loadFailed')
  expect(row(a.branch).getByRole<HTMLButtonElement>('button', { name: 'project.cleanup' }).disabled).toBe(true)
  expect(cleanupButton().disabled).toBe(true)
  failed = false
  fireEvent.click(screen.getByRole('button', { name: 'common.refresh' }))
  await waitFor(() => expect(cleanupButton().disabled).toBe(false))
})

it.each(['repository', 'node'])('invalidates a pending confirmation on %s switch', async scope => {
  const other = { ...wt('other'), path: '/other/.worktrees/other' }
  vi.mocked(api).mockImplementation(async (_method, url) => ({
    data: url.includes('%2Fother') ? [other] : [a],
  }))
  mount()
  await screen.findByText(a.branch)
  fireEvent.click(row(a.branch).getByRole('button', { name: 'project.cleanup' }))
  if (scope === 'node') act(() => setCurrentNode('other-node'))
  else {
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '/other' } })
    expect(screen.queryByText(a.branch)).toBeNull()
    await screen.findByText(other.branch)
  }
  expect(ui.confirm.mock.results[0].value.destroy).toHaveBeenCalledOnce()
  await act(async () => { await ui.confirm.mock.calls[0][0].onOk() })
  expect(postCalls()).toEqual([])
})

it('does not send a confirmed manual delete to a different node', async () => {
  const external = { ...wt('external'), external: true }
  vi.mocked(api).mockResolvedValue({ data: [external] })
  mount()
  await screen.findByText(external.branch)
  fireEvent.click(row(external.branch).getByRole('button', { name: 'worktree.delete' }))
  act(() => setCurrentNode('other-node'))
  expect(ui.confirm.mock.results[0].value.destroy).toHaveBeenCalledOnce()
  await act(async () => { await ui.confirm.mock.calls[0][0].onOk() })
  expect(postCalls()).toEqual([])
})

it('verifies a squash-merged worktree on demand and reveals safe cleanup', async () => {
  let inventory: Array<ReturnType<typeof wt> & { committedAhead: number; mergedKind?: string }> = [
    { ...wt('squashed'), mergedInto: '', committedAhead: 2 },
  ]
  vi.mocked(api).mockImplementation(async (method, url) => {
    if (method === 'GET') return { data: inventory }
    if (method === 'POST' && url === '/git/worktree/check-merged') {
      inventory = [{ ...inventory[0], mergedInto: 'origin/main', mergedKind: 'squash' }]
      return { data: inventory[0] }
    }
    return { data: { ok: true } }
  })
  mount()
  await screen.findByText('squashed')
  const checkBtn = row('squashed').getByRole('button', { name: 'worktree.checkMerged' })
  fireEvent.click(checkBtn)
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/git/worktree/check-merged', { path: inventory[0].path }))
  await waitFor(() => expect(row('squashed').getByRole('button', { name: 'project.cleanup' })).toBeTruthy())
})
