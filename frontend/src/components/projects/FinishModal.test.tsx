// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import FinishModal from './FinishModal'

const message = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }))
vi.mock('antd', async importOriginal => ({
  ...await importOriginal<typeof import('antd')>(),
  App: { useApp: () => ({ message }) },
}))
vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../i18n', () => ({ useI18n: () => ({
  t: (key: string, vars?: { count?: number }) => vars?.count === undefined ? key : `${key} ${vars.count}`,
}) }))
const w = {
  path: '/repo/.worktrees/topic', branch: 'topic', base: 'main', head: 'original',
  committedAhead: 1, dirty: 2, untracked: 3, mergedInto: 'main',
}
const mount = (worktree = w) => {
  const actions = { onClose: vi.fn(), onDone: vi.fn(), onRevive: vi.fn() }
  render(<FinishModal w={worktree} {...actions} />)
  return actions
}
beforeEach(() => {
  vi.resetAllMocks()
  vi.mocked(api).mockResolvedValue({ data: {} })
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn() }))
})
afterEach(cleanup)

it('restores the merged worktree by default with an accurate snapshot count and no mutation request', async () => {
  const actions = mount()
  expect(screen.getByText('project.wt.uncommitted 5')).toBeTruthy()
  expect(screen.getByRole<HTMLInputElement>('radio', { name: /project.finish.optRevive/ }).checked).toBe(true)
  expect(screen.queryByRole('radio', { name: 'project.finish.optMerge' })).toBeNull()
  const confirm = screen.getByRole('button', { name: 'project.finish.optRevive' })
  expect(confirm.className).not.toContain('danger')
  fireEvent.click(confirm)
  await waitFor(() => expect(actions.onClose).toHaveBeenCalledOnce())
  expect(actions.onRevive).toHaveBeenCalledWith(w)
  expect(api).not.toHaveBeenCalled()
})

it('allows force discard only after selecting it and labels the confirmation as dangerous', async () => {
  const actions = mount()
  expect(screen.queryByRole('button', { name: 'project.finish.optDiscard' })).toBeNull()
  fireEvent.click(screen.getByRole('radio', { name: /project.finish.optDiscard/ }))
  const confirm = screen.getByRole('button', { name: 'project.finish.optDiscard' })
  expect(confirm.className).toContain('danger')
  expect(api).not.toHaveBeenCalled()
  fireEvent.click(confirm)
  await waitFor(() => expect(actions.onDone).toHaveBeenCalledWith(w.path))
  expect(api).toHaveBeenCalledWith('POST', '/git/worktree/remove', {
    path: w.path, forceWorktree: true, deleteBranch: true, forceDeleteBranch: true,
  })
})

it('uses committed-only merge for a clean, unmerged snapshot after verification completes', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '' }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') return { data: target }
    return { data: {} }
  })
  const actions = mount(target)
  fireEvent.click(await screen.findByRole('button', { name: 'project.finish.ok' }))
  await waitFor(() => expect(actions.onDone).toHaveBeenCalledWith(w.path))
  expect(api).toHaveBeenCalledWith('POST', '/git/worktree/finish', {
    path: w.path, strategy: 'squash', expectedHead: w.head, deleteBranch: true, committedOnly: true,
  })
})

it('explicitly verifies squash merge on open and switches to cleanup-merged when clean', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 3, sessions: [] }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') {
      return { data: { ...target, mergedInto: 'origin/main', mergedKind: 'squash' } }
    }
    return { data: {} }
  })
  const actions = mount(target)
  const cleanupRadio = await screen.findByRole<HTMLInputElement>('radio', { name: /project.cleanup/ })
  expect(cleanupRadio.checked).toBe(true)
  expect(screen.queryByRole('radio', { name: 'project.finish.optMerge' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'project.cleanup' }))
  await waitFor(() => expect(actions.onDone).toHaveBeenCalledWith(w.path))
  expect(api).toHaveBeenCalledWith('POST', '/git/worktree/cleanup-merged', {
    path: target.path, branch: target.branch, head: target.head,
  })
})

it('keeps revive as default when explicit verification finds merged worktree has uncommitted changes', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 2 }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') {
      return { data: { ...target, dirty: 1, mergedInto: 'origin/main', mergedKind: 'squash' } }
    }
    return { data: {} }
  })
  mount(target)
  await screen.findByText('project.wt.uncommitted 1')
  expect(screen.queryByRole('radio', { name: /project.cleanup/ })).toBeNull()
  expect(screen.getByRole<HTMLInputElement>('radio', { name: /project.finish.optRevive/ }).checked).toBe(true)
})

it('blocks default merge while verification is pending or failed and recovers via retry', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 2, sessions: [] }
  let rejectFirst!: (reason?: unknown) => void
  let checks = 0
  vi.mocked(api).mockImplementation((method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') {
      checks++
      if (checks === 1) return new Promise((_, reject) => { rejectFirst = reject })
      return Promise.resolve({ data: { ...target, mergedInto: 'origin/main', mergedKind: 'squash' } })
    }
    return Promise.resolve({ data: {} })
  })
  mount(target)
  expect(screen.getByText('project.finish.checkingMerged')).toBeTruthy()
  expect(screen.queryByRole('radio', { name: 'project.finish.optMerge' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'project.finish.ok' })).toBeNull()

  rejectFirst(new Error('network'))
  await screen.findByText('project.finish.checkMergedFailed')
  expect(screen.queryByRole('radio', { name: 'project.finish.optMerge' })).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'error.retry' }))
  const cleanupRadio = await screen.findByRole<HTMLInputElement>('radio', { name: /project.cleanup/ })
  expect(cleanupRadio.checked).toBe(true)
  expect(checks).toBe(2)
})

it('refuses merge, cleanup and discard on drifted head and lets the user explicitly adopt the latest snapshot', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 2, sessions: [] }
  const newer = { ...target, head: 'newer-head', mergedInto: 'origin/main', mergedKind: 'squash' }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') return { data: newer }
    return { data: {} }
  })
  const actions = mount(target)
  await screen.findByText('project.cleanupChanged')
  expect(screen.queryByRole('radio', { name: /project.cleanup/ })).toBeNull()
  expect(screen.queryByRole('radio', { name: 'project.finish.optMerge' })).toBeNull()
  expect(screen.queryByRole('radio', { name: /project.finish.optDiscard/ })).toBeNull()
  expect(screen.getByRole<HTMLInputElement>('radio', { name: /project.finish.optRevive/ }).checked).toBe(true)

  fireEvent.click(screen.getByRole('button', { name: 'project.finish.reloadSnapshot' }))
  const cleanupRadio = await screen.findByRole<HTMLInputElement>('radio', { name: /project.cleanup/ })
  expect(cleanupRadio.checked).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'project.cleanup' }))
  await waitFor(() => expect(actions.onDone).toHaveBeenCalledWith(target.path))
  expect(api).toHaveBeenCalledWith('POST', '/git/worktree/cleanup-merged', {
    path: newer.path, branch: newer.branch, head: newer.head,
  })
})

it('does not repeat check-merged when background list polling updates worktree props', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 2 }
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') return { data: target }
    return { data: {} }
  })
  const actions = { onClose: vi.fn(), onDone: vi.fn(), onRevive: vi.fn() }
  const { rerender } = render(<FinishModal w={target} {...actions} />)
  await screen.findByRole('button', { name: 'project.finish.ok' })

  rerender(<FinishModal w={{ ...target, committedAhead: 3, dirty: 1 }} {...actions} />)
  rerender(<FinishModal w={{ ...target, committedAhead: 4, base: 'develop' }} {...actions} />)
  await waitFor(() => {
    const checkCalls = vi.mocked(api).mock.calls.filter(([m, p]) => m === 'POST' && p === '/git/worktree/check-merged')
    expect(checkCalls).toHaveLength(1)
  })
})

it('resets chosen mode and branch options when switching target worktree without remounting', async () => {
  const first = { ...w, path: '/repo/.worktrees/first', branch: 'first', adopted: true, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 2 }
  const second = { ...w, path: '/repo/.worktrees/second', branch: 'second', adopted: false, dirty: 0, untracked: 0, mergedInto: '', committedAhead: 1, sessions: [] }
  vi.mocked(api).mockImplementation(async (method, path, body) => {
    if (method === 'POST' && path === '/git/worktree/check-merged') {
      if (body?.path === second.path) return { data: { ...second, mergedInto: 'origin/main', mergedKind: 'squash' } }
      return { data: first }
    }
    return { data: {} }
  })
  const actions = { onClose: vi.fn(), onDone: vi.fn(), onRevive: vi.fn() }
  const { rerender } = render(<FinishModal w={first} {...actions} />)
  await screen.findByRole('button', { name: 'project.finish.ok' })
  fireEvent.click(screen.getByRole('radio', { name: /project.finish.optDiscard/ }))
  expect(screen.getByRole<HTMLInputElement>('checkbox').checked).toBe(false)

  rerender(<FinishModal w={second} {...actions} />)
  const cleanupRadio = await screen.findByRole<HTMLInputElement>('radio', { name: /project.cleanup/ })
  expect(cleanupRadio.checked).toBe(true)
})
