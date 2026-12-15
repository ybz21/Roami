// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import NativeSession from './NativeSession'
const state = vi.hoisted(() => ({ metadata: {} as Record<string, unknown>, task: vi.fn(), api: vi.fn(), refresh: vi.fn() }))
vi.mock('../workspace/useAgentData', () => ({ useAgentData: (path: string | null) => ({ value: path?.endsWith('/conversation') ? { messages: [] } : path ? state.metadata : null, loading: false, failed: false, refresh: state.refresh }) }))
vi.mock('../tasks/useAgentTask', () => ({ useAgentTask: state.task }))
vi.mock('../chat/useAgentModels', () => ({ useAgentModels: () => ({ models: [] }) }))
vi.mock('../../chat/VoiceInput', () => ({ default: () => null }))
vi.mock('../../../api', () => ({ api: state.api }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false, portrait: false, coarse: false }) }))
afterEach(cleanup)
const binding = { id: 'task', projectId: 'project', conversationId: 'worker', branchId: 'branch', revision: 2 }
it.each(['taskId','nativeSessionId','projectId','conversationId','branchId','revision','lifecycle'])('does not mount a native conversation whose %s differs from its registered member', key => {
  state.task.mockReset()
  state.metadata = { nativeSessionId: 'native', taskId: 'task', projectId: 'project', conversationId: 'worker', branchId: 'branch', revision: 2, lifecycle: 'open', [key]: key === 'revision' ? 1 : 'foreign' }
  render(<NativeSession id="native" node={null} projects={[]} onChanged={vi.fn()} embedded expectedTask={{ id:'task', projectId:'project', conversationId:'worker', branchId:'branch', revision:2 }} />)
  expect(screen.getByRole('alert').textContent).toContain('swarm.member.sessionUnavailable')
  expect(state.task).not.toHaveBeenCalled()
})

it('submits the embedded composer through its private adapter and keeps a paused draft', async () => {
  localStorage.clear()
  state.api.mockClear()
  state.metadata = { nativeSessionId: 'native', taskId: 'task', projectId: 'project', conversationId: 'worker', branchId: 'branch', revision: 2, lifecycle: 'open' }
  state.task.mockReturnValue({ detail: { value: { task: { id: 'task', revision: 2, state: 'succeeded' }, attempts: [] } }, artifacts: { value: [] }, refresh: state.refresh })
  const send = vi.fn().mockResolvedValue(undefined)
  const props = { id: 'native', node: null, projects: [], embedded: true, expectedTask: binding, onChanged: vi.fn(), onManagedSend: send }
  const view = render(<NativeSession {...props} blockedReason="暂停接单" />)
  const draft = screen.getByRole<HTMLTextAreaElement>('textbox', { name: 'chat.sendTo' })
  fireEvent.change(draft, { target: { value: 'Private native draft' } })
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'agent.send' }).disabled).toBe(true)
  expect(send).not.toHaveBeenCalled()
  view.rerender(<NativeSession {...props} />)
  expect(draft.value).toBe('Private native draft')
  fireEvent.click(screen.getByRole('button', { name: 'agent.send' }))
  await waitFor(() => expect(draft.value).toBe(''))
  expect(send).toHaveBeenCalledWith('Private native draft')
  expect(state.api).not.toHaveBeenCalled()
})
