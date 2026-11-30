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

it('uses committed-only merge for a clean, unmerged snapshot', async () => {
  const target = { ...w, dirty: 0, untracked: 0, mergedInto: '' }
  const actions = mount(target)
  fireEvent.click(await screen.findByRole('button', { name: 'project.finish.ok' }))
  await waitFor(() => expect(actions.onDone).toHaveBeenCalledWith(w.path))
  expect(api).toHaveBeenCalledWith('POST', '/git/worktree/finish', {
    path: w.path, strategy: 'squash', expectedHead: w.head, deleteBranch: true, committedOnly: true,
  })
})
