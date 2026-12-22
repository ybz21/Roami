// @vitest-environment jsdom
import { act, cleanup, render, renderHook, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { api } from '../../../api'
import { clearAgentDataCache } from './agent-data-cache'
import AgentWorkspaceRail from './AgentWorkspaceRail'
import { useAgentWorkspace } from './useAgentWorkspace'
import { taskExecutor } from '../tasks/agent-task-protocol'
vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => { const t = (key: string) => key; return { useI18n: () => ({ t, locale: 'en-US' }) } })
vi.mock('../tasks/AgentTasks', () => ({ default: () => null }))
vi.mock('../memory/AgentMemory', () => ({ default: () => null }))
vi.mock('./AgentInbox', () => ({ default: () => null }))
afterEach(() => { cleanup(); clearAgentDataCache(); localStorage.clear(); vi.clearAllMocks() })
it('defaults collapsed on tasks and persists manual open and close state', () => {
  const page = renderHook(() => useAgentWorkspace(null))
  expect(page.result.current.open).toBe(false)
  expect(page.result.current.tab).toBe('tasks')
  act(() => page.result.current.change({ open: true, tab: 'memory' }))
  page.unmount()
  const next = renderHook(() => useAgentWorkspace(null))
  expect(next.result.current.open).toBe(true)
  expect(next.result.current.tab).toBe('memory')
  act(() => next.result.current.change({ open: false }))
  next.unmount()
  expect(renderHook(() => useAgentWorkspace(null)).result.current.open).toBe(false)
})
it('keeps node preferences separate without painting the old node state', () => {
  const page = renderHook(({ node }) => useAgentWorkspace(node), { initialProps: { node: 'first' } })
  act(() => page.result.current.change({ open: true, tab: 'memory' }))
  page.rerender({ node: 'second' })
  expect(page.result.current.open).toBe(false)
  expect(page.result.current.tab).toBe('tasks')
  page.rerender({ node: 'first' })
  expect(page.result.current.open).toBe(true)
  expect(page.result.current.tab).toBe('memory')
})
it('recovers from a malformed saved panel preference', () => {
  localStorage.setItem('roami.agent.workspace.local', '{broken')
  const state = renderHook(() => useAgentWorkspace(null)).result.current
  expect(state.open).toBe(false)
  expect(state.tab).toBe('tasks')
})
it('preserves open preference and falls back to tasks when saved tab is unknown', () => {
  localStorage.setItem('roami.agent.workspace.local', JSON.stringify({ open: true, tab: 'unknown' }))
  const state = renderHook(() => useAgentWorkspace(null)).result.current
  expect(state.open).toBe(true)
  expect(state.tab).toBe('tasks')
})
it.each(['activity', 'reminders'])('migrates the removed %s tab without changing the collapsed preference', tab => {
 localStorage.setItem('roami.agent.workspace.local', JSON.stringify({ open: false, tab }))
 const page = renderHook(() => useAgentWorkspace(null))
 expect(page.result.current.tab).toBe(tab === 'reminders' ? 'messages' : 'tasks')
 expect(page.result.current.open).toBe(false)
})
it('selects tasks by default and retains a saved memory tab', () => {
 expect(renderHook(() => useAgentWorkspace(null)).result.current.tab).toBe('tasks')
 localStorage.setItem('roami.agent.workspace.local', JSON.stringify({ open: true, tab: 'memory' }))
 expect(renderHook(() => useAgentWorkspace(null)).result.current.tab).toBe('memory')
})

it('reuses inbox unread count in AgentWorkspaceRail without duplicate summary polling', () => {
  const inbox = {
    conversations: [{ id: 'main', title: 'Home', active_branch_id: 'branch', updated_ms: 0 }],
    notices: [], unread: 7, unavailable: false, refresh: vi.fn(),
  }
  render(<AgentWorkspaceRail cid="main" connected inbox={inbox} tab="tasks" task="" change={vi.fn()} close={vi.fn()} onTask={vi.fn()} onSession={vi.fn()} onChanged={vi.fn()} projects={[]} select={vi.fn()} />)
  expect(screen.getByText('7')).toBeTruthy()
  expect(api).not.toHaveBeenCalled()
})

it('falls back to notification summary when AgentWorkspaceRail targets another conversation', async () => {
  vi.mocked(api).mockResolvedValue({ data: { conversationId: 'other', unread: 4 } })
  const inbox = {
    conversations: [{ id: 'main', title: 'Home', active_branch_id: 'branch', updated_ms: 0 }],
    notices: [], unread: 9, unavailable: false, refresh: vi.fn(),
  }
  render(<AgentWorkspaceRail cid="other" connected inbox={inbox} tab="tasks" task="" change={vi.fn()} close={vi.fn()} onTask={vi.fn()} onSession={vi.fn()} onChanged={vi.fn()} projects={[]} select={vi.fn()} />)
  await waitFor(() => expect(screen.getByText('4')).toBeTruthy())
  expect(api).toHaveBeenCalledWith('GET', '/agent/notifications/summary?conversationId=other', undefined, expect.anything())
})

it('resolves professional CLI identity from recorded intent and leaves unsupported identities unknown', () => {
 const task = { id: 'task', revision: 1, state: 'waiting_user', intent_json: JSON.stringify({ executor: 'codex' }), latestAttempt: { executorKind: 'cli', state: 'succeeded' } }
 expect(taskExecutor(task)).toBe('codex')
 expect(taskExecutor({ ...task, intent_json: '{broken' })).toBeNull()
 expect(taskExecutor({ ...task, latestAttempt: { executorKind: 'native', state: 'running' } })).toBe('native')
 expect(taskExecutor({ ...task, latestAttempt: { executorKind: 'future', state: 'running' } })).toBe('future')
})


it.each(['opencode', 'pi'] as const)('keeps %s task identity for managed CLI attempts', executor => {
 const task = { id: 'task', revision: 1, state: 'succeeded', intent_json: JSON.stringify({ executor }), latestAttempt: { executorKind: 'cli', state: 'succeeded' } }
 expect(taskExecutor(task)).toBe(executor)
 expect(taskExecutor({ ...task, latestAttempt: { executorKind: executor, state: 'running' } })).toBe(executor)
})
