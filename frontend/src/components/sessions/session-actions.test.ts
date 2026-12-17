// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { closeSession, renameSession, sendSessionPrompt, stopSession } from './session-actions'

const node = vi.hoisted(() => ({ id: 'one' }))
vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../cluster/node-url', () => ({ nodeApi: (path: string) => node.id + path }))
vi.mock('../agent/tasks/agent-task-events', () => ({ refreshTask: vi.fn() }))
afterEach(() => { vi.resetAllMocks(); node.id = 'one' })

const detail = (revision = 3, id = 'native-one') => ({ task: { id: 'task-one', revision, nativeSession: { id } }, attempts: [{ id: 'run-' + revision }] })
const reads = (revision = 3) => vi.mocked(api).mockImplementation(async (_method, path) => ({ data: path === '/agent/native-sessions/native-one' ? { taskId: 'task-one' } : detail(revision) }))

it('preserves ordinary session operations', async () => {
  vi.mocked(api).mockResolvedValue({ data: { operationId: 'op', resourceId: 'codex-one' } })
  await renameSession('codex-one', 'Follow-up')
  await stopSession('codex-one')
  await closeSession('codex-one')
  expect(vi.mocked(api).mock.calls).toEqual([
    ['PATCH', '/sessions/codex-one', { name: 'Follow-up' }],
    ['POST', '/sessions/codex-one/keys', { keys: ['Escape'] }],
    ['GET', '/sessions/codex-one/worktree-status'],
    ['POST', '/session-lifecycle/operations', expect.objectContaining({ kind: 'close', resourceId: 'codex-one', intent: { name: 'codex-one', mode: 'keep', path: undefined, sessionIdentity: undefined } })],
  ])
})

it('renames only the Roami session and closes it through the unified session lifecycle', async () => {
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'GET' && path === '/sessions/roami%3Anative-one/worktree-status') {
      return { data: { inWorktree: false, sessionIdentity: 'agent-native:native-one' } }
    }
    return { data: { operationId: 'op-close', resourceId: 'roami:native-one' } }
  })
  await renameSession('roami:native-one', 'Follow-up')
  await closeSession('roami:native-one')
  expect(api).toHaveBeenCalledWith('PATCH', '/agent/native-sessions/native-one', { name: 'Follow-up' })
  expect(api).toHaveBeenLastCalledWith('POST', '/session-lifecycle/operations', expect.objectContaining({
    kind: 'close', resourceId: 'roami:native-one',
    intent: { name: 'roami:native-one', mode: 'keep', path: undefined, sessionIdentity: 'agent-native:native-one' },
  }))
})

it('rereads task identity before stopping a Roami session', async () => {
  reads()
  vi.mocked(api).mockImplementationOnce(async () => { throw new Error('offline') })
  await expect(stopSession('roami:native-one')).rejects.toThrow('offline')
  reads(4)
  await stopSession('roami:native-one')
  expect(api).toHaveBeenLastCalledWith('POST', '/agent/tasks/task-one/cancel', { revision: 4 })
})

it.each(['node', 'binding'])('rejects a changed %s before sending a destructive action', async change => {
  vi.mocked(api).mockImplementation(async (_method, path) => {
    if (path === '/agent/native-sessions/native-one') { if (change === 'node') node.id = 'two'; return { data: { taskId: 'task-one' } } }
    return { data: detail(3, 'different') }
  })
  await expect(stopSession('roami:native-one')).rejects.toMatchObject({ apiError: { code: 'TASK_REVISION_CHANGED' } })
  expect(vi.mocked(api).mock.calls.every(([method]) => method === 'GET')).toBe(true)
})

it('delivers a peer introduction to a Roami chat through its current task binding', async () => {
  reads(4)
  await sendSessionPrompt('roami:native-one', 'Peer introduction')
  expect(api).toHaveBeenLastCalledWith('POST', '/agent/tasks/task-one/steer', { text: 'Peer introduction', revision: 4, requestKey: expect.any(String) })
})

it('adds the foreground requirement to the send request only when enabled', async () => {
  await sendSessionPrompt('cli-session', 'Review this change', { requireApplication: true })
  await sendSessionPrompt('shell-session', 'pwd', { requireApplication: false })
  expect(vi.mocked(api).mock.calls).toEqual([
    ['POST', '/tasks/_/send', { sess: 'cli-session', msg: 'Review this change', requireApplication: true }],
    ['POST', '/tasks/_/send', { sess: 'shell-session', msg: 'pwd' }],
  ])
})

it('cancels a pending creation when closing a preparing Roami session', async () => {
  vi.mocked(api).mockImplementation(async (method, path) => {
    if (method === 'GET' && path === '/sessions/roami%3Apending-one/worktree-status') {
      return { data: { pendingCreation: { operationId: 'op-pending', revision: 2 } } }
    }
    return { data: { operationId: 'op-pending', revision: 3 } }
  })
  await closeSession('roami:pending-one')
  expect(api).toHaveBeenLastCalledWith('POST', '/session-lifecycle/operations/op-pending/cancel', expect.objectContaining({ revision: 2 }))
})
