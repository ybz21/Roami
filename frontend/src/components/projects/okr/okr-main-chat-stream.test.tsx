// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { App } from 'antd'
import AgentChat from '../../agent/chat/AgentChat'
import OkrMainChat from './OkrMainChat'
import { emptyConfiguration } from './okr-workspace'
import { clearAgentDataCache } from '../../agent/workspace/agent-data-cache'
import { projectAgentEvent, type AgentActivityItem, type AgentEvent, type AgentSnapshot } from '../../agent/workspace/agent-protocol'

const state = vi.hoisted(() => ({ phone: false, api: vi.fn(), streams: new Map<string, ReadableStreamDefaultController<Uint8Array>>(), snapshots: new Map<string, any>() }))
vi.mock('../../../api', () => ({ api: state.api, openEventStream: async (path: string, signal: AbortSignal) => {
  const cid = path.split('/')[3]
  return new Response(new ReadableStream<Uint8Array>({ start(controller) { state.streams.set(cid, controller); signal.addEventListener('abort', () => controller.close(), { once: true }) } }))
} }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: state.phone, size: state.phone ? 'compact' : 'expanded' }) }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../../cluster/node-url', () => ({ useCurrentNodeId: () => null, currentNodeId: () => null, nodeApi: (path: string) => '/api' + path }))
vi.mock('../../agent/tasks/AgentTasks', () => ({ default: ({ cid }: { cid: string }) => <div>Tasks for {cid}</div> }))
vi.mock('../../chat/VoiceInput', () => ({ default: () => null }))
vi.mock('../../markdown/Markdown', () => ({ default: ({ children }: any) => <div>{children}</div> }))
function snapshot(cid: string): AgentSnapshot { return { conversation: { id: cid, title: cid, active_branch_id: 'branch', updated_ms: 0 }, branchId: 'branch', turns: [], messages: [], snapshotCursor: 0 } }
beforeEach(() => {
  state.phone = false; clearAgentDataCache(); localStorage.clear(); state.streams.clear(); state.snapshots.clear(); state.api.mockReset()
  for (const cid of ['home', 'project-main']) state.snapshots.set(cid, snapshot(cid))
  state.api.mockImplementation(async (method, path, body) => {
    if (path === '/agent/status') return { data: { projectOkrMain: true, okrMessageContext: true } }
    if (path === '/agent/conversations') return { data: { id: 'project-main' } }
    if (method === 'POST' && path.endsWith('/messages') && body.text === '/tasks') return { data: { kind: 'ui_action', action: 'tasks' } }
    if (method === 'POST' && path.endsWith('/messages')) return { data: { kind: 'message', messageId: 'user', turnId: 'turn' } }
    if (path.includes('/messages?')) return { data: structuredClone(state.snapshots.get(path.split('/')[3])) }
    if (path === '/agent/model-settings') return { data: { main: { model: 'saved-model', images: true } } }
    return { data: {} }
  })
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
afterEach(() => { cleanup(); clearAgentDataCache(); vi.restoreAllMocks(); vi.useRealTimers() })
async function emit(cid: string, event: AgentEvent) {
  state.snapshots.set(cid, projectAgentEvent(state.snapshots.get(cid), event).view)
  await act(async () => { state.streams.get(cid)!.enqueue(new TextEncoder().encode('data: ' + JSON.stringify(event) + '\n\n')) })
}
it.each([false, true])('sends the native delegation model and free policy (phone=%s)', async phone => {
  state.phone = phone
  const original = state.api.getMockImplementation()!
  const requests: { requestKey: string; freeOnly: boolean }[] = []
  state.api.mockImplementation(async (method, path, body) => {
    if (path === '/agent/model-gateway/models') return { data: { models: [{ id: 'free-pool', name: 'Free Coding', kind: 'aggregate', configured: true, enabled: true, protocol: 'openai-completions', freeOnly: true, capabilities: {} }] } }
    if (method === 'POST' && path === '/agent/tasks') {
      requests.push(body)
      if (!phone && requests.length < 3) throw new Error('Response unavailable')
    }
    return original(method, path, body)
  })
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  fireEvent.click(screen.getByRole('button', { name: 'agent.composer.more' }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'agent.composer.taskMode' }))
  fireEvent.click(screen.getByRole('button', { name: 'agent.executor' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Roami' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'agent.composer.model' }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'modelSelection.freeOnly' }))
  const picker = screen.getByRole<HTMLInputElement>('combobox', { name: 'agent.composer.model' })
  await waitFor(() => expect(picker.disabled).toBe(false))
  fireEvent.mouseDown(picker)
  fireEvent.click(await screen.findByText(/Free Coding/))
  fireEvent.click(screen.getByRole('button', { name: phone ? 'common.back' : 'Close' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.message' }), { target: { value: 'Review the repository' } })
  fireEvent.click(screen.getByRole('button', { name: 'composer.createTask' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/agent/tasks', expect.objectContaining({
    conversationId: 'home', goal: 'Review the repository', executor: 'native', model: 'free-pool',
    freeOnly: true, target: { kind: 'new_session' },
  })))
  if (!phone) {
    const send = screen.getByRole<HTMLButtonElement>('button', { name: 'composer.createTask' })
    await waitFor(() => expect(send.disabled).toBe(false))
    fireEvent.click(send)
    await waitFor(() => expect(requests).toHaveLength(2))
    expect(requests[1].requestKey).toBe(requests[0].requestKey)
    await waitFor(() => expect(send.disabled).toBe(false))
    fireEvent.click(screen.getByRole('button', { name: 'agent.composer.model' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: 'modelSelection.freeOnly' }))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    fireEvent.click(send)
    await waitFor(() => expect(requests).toHaveLength(3))
    expect(requests[2].freeOnly).toBe(false)
    expect(requests[2].requestKey).not.toBe(requests[1].requestKey)
  }
})
it.each([false, true])('keeps /compact inline, reads context only on click and never polls the summary (phone=%s)', async phone => {
  state.phone = phone
  const original = state.api.getMockImplementation()!
  state.api.mockImplementation(async (method, path, body) => {
    if (method === 'POST' && body?.text === '/compact') {
      const compaction = { operationId: 'compact-one', state: 'queued' }
      state.snapshots.set('home', { ...state.snapshots.get('home'), compaction })
      return { data: { kind: 'compaction', ...compaction } }
    }
    if (path.endsWith('/context')) return { data: { estimatedTokens: 100, contextWindow: 128000, snapshotId: 'snapshot-one' } }
    if (path.endsWith('/context/snapshots/snapshot-one')) return { data: { summary: { text: 'Stable compacted context' } } }
    return original(method, path, body)
  })
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.message' }), { target: { value: '/compact' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.send' }))
  await screen.findByRole('button', { name: /agent.compacting.*agent.context.view/ })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(state.api.mock.calls.filter(call => call[1].includes('/context/snapshots/'))).toHaveLength(0)
  await emit('home', { id: 1, kind: 'context.compaction.started', branchId: 'branch', payload: { operationId: 'compact-one' } })
  await emit('home', { id: 2, kind: 'context.compaction.completed', branchId: 'branch', payload: { operationId: 'compact-one', snapshotId: 'snapshot-one' } })
  const status = await screen.findByRole('button', { name: /agent.compaction.completed.*agent.context.view/ })
  expect(screen.queryByText('Stable compacted context')).toBeNull()
  expect(state.api.mock.calls.filter(call => call[1].includes('/context/snapshots/'))).toHaveLength(0)
  fireEvent.click(status)
  const content = await screen.findByText('Stable compacted context')
  const reads = state.api.mock.calls.filter(call => call[1].includes('/context/snapshots/')).length
  vi.useFakeTimers()
  await act(async () => { await vi.advanceTimersByTimeAsync(12000) })
  expect(state.api.mock.calls.filter(call => call[1].includes('/context/snapshots/'))).toHaveLength(reads)
  expect(screen.getByText('Stable compacted context')).toBe(content)
  expect(phone ? document.querySelector('.tt-mobile-subpage-head') : screen.getByRole('dialog')).toBeTruthy()
})

it('keeps SSE completion when the queued /compact receipt arrives later', async () => {
  const original = state.api.getMockImplementation()!
  state.api.mockImplementation(async (method, path, body) => {
    if (method === 'POST' && body?.text === '/compact') {
      await emit('home', { id: 1, kind: 'context.compaction.completed', branchId: 'branch', payload: { operationId: 'fast', snapshotId: 'snapshot-fast' } })
      return { data: { kind: 'compaction', operationId: 'fast', state: 'queued' } }
    }
    return original(method, path, body)
  })
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.message' }), { target: { value: '/compact' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.send' }))
  await screen.findByRole('button', { name: /agent.compaction.completed.*agent.context.view/ })
  expect(screen.queryByRole('button', { name: /agent.compacting.*agent.context.view/ })).toBeNull()
})
it.each([false, true])('hides delegated execution from snapshot and SSE while keeping Main calls and results (phone=%s)', async phone => {
  state.phone = phone
  const main: AgentActivityItem = { id: 'tool:delegate', kind: 'tool', name: 'delegate', state: 'succeeded', anchorMessageId: '', startedMs: 1, updatedMs: 1 }
  const task: AgentActivityItem = { ...main, id: 'task:research', kind: 'task', name: 'native', title: 'Trending research', taskId: 'research', state: 'running', startedMs: 2 }
  const internal: AgentActivityItem = { ...main, id: 'tool:internal', name: 'bash', taskId: 'research', state: 'failed', startedMs: 3 }
  state.snapshots.set('home', { ...snapshot('home'), activities: [main, task, internal] })
  const page = render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  expect(page.container.querySelector('[data-activity-id="tool:delegate"]')).toBeTruthy()
  expect(screen.getByText('Trending research')).toBeTruthy()
  expect(page.container.querySelector('[data-activity-id="tool:internal"]')).toBeNull()
  for (const [index, status] of ['running', 'succeeded', 'failed', 'unknown'].entries()) {
    await emit('home', { id: index + 1, kind: 'task.activity', branchId: 'branch', payload: { activity: { ...internal, id: 'tool:nested-' + index, taskId: 'nested', parentTaskId: 'research', state: status } } })
  }
  expect(page.container.querySelector('.agent-activity-group')).toBeNull()
  expect(page.container.querySelectorAll('.agent-activity')).toHaveLength(1)
  expect(page.container.querySelector('[data-state="failed"]')).toBeNull()
  await emit('home', { id: 5, kind: 'task.failed', branchId: 'branch', payload: { activity: { ...task, state: 'failed', updatedMs: 5 } } })
  expect(page.container.querySelector('[data-activity-id="task:research"][data-state="failed"]')).toBeTruthy()
  await emit('home', { id: 6, kind: 'message.started', branchId: 'branch', payload: { messageId: 'result', turnId: 'turn' } })
  await emit('home', { id: 7, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'result', turnId: 'turn', offset: 0, text: 'Research result with deliverables' } })
  await emit('home', { id: 8, kind: 'message.completed', branchId: 'branch', payload: { messageId: 'result', turnId: 'turn' } })
  expect(screen.getByText('Research result with deliverables')).toBeTruthy()
  expect(state.snapshots.get('home').activities).toContainEqual(internal)
})
it('renders real incremental SSE before completion in both hosts and keeps the project destination independent', async () => {
  const select = vi.fn()
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={select} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} />
    <OkrMainChat embedded projectId="project" draft={emptyConfiguration()} workspace={null} onClose={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.size).toBe(2))
  fireEvent.change(screen.getByRole('textbox', { name: 'okr.chatInput' }), { target: { value: 'Project only' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.send' }))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[0] === 'POST' && call[1].endsWith('/messages'))).toHaveLength(1))
  expect(state.api.mock.calls.find(call => call[0] === 'POST' && call[1].endsWith('/messages'))![1]).toBe('/agent/conversations/project-main/messages')
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 1, kind: 'message.started', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn' } })
    await emit(cid, { id: 2, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn', offset: 0, text: 'First segment' } })
  }
  await waitFor(() => expect(screen.getAllByText('First segment')).toHaveLength(2))
  expect(screen.getAllByLabelText('agent.responding')).toHaveLength(2)
  await emit('project-main', { id: 3, kind: 'message.delta', branchId: 'other-branch', payload: { messageId: 'answer', offset: 13, text: 'wrong branch' } })
  expect(screen.queryByText(/wrong branch/)).toBeNull()
  await emit('project-main', { id: 4, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'answer', offset: 13, text: ', next segment' } })
  await screen.findByText('First segment, next segment')
  expect(screen.getAllByLabelText('agent.responding')).toHaveLength(2)
  await emit('project-main', { id: 5, kind: 'message.completed', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn' } })
  await waitFor(() => expect(screen.getAllByLabelText('agent.responding')).toHaveLength(1))
  expect(select).not.toHaveBeenCalled()
  expect(document.querySelectorAll('.agent-reading')).toHaveLength(2)
  expect(document.querySelectorAll('.agent-workspace-rail')).toHaveLength(0)
})

it('opens project task commands in a scoped phone subpage and returns to the same Main', async () => {
  state.phone = true
  const origin = location.hash
  render(<App><OkrMainChat embedded projectId="project" draft={emptyConfiguration()} workspace={null} onClose={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('project-main')).toBe(true))
  fireEvent.change(screen.getByRole('textbox', { name: 'okr.chatInput' }), { target: { value: '/tasks' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.send' }))
  await screen.findByText('Tasks for project-main')
  expect(location.hash).toBe(origin)
  expect(screen.queryByText('Tasks for home')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  await waitFor(() => expect(screen.queryByText('Tasks for project-main')).toBeNull())
  expect(screen.getByRole('textbox', { name: 'okr.chatInput' })).toBeTruthy()
})

it('shows live tool execution and its result before the final reply in both hosts', async () => {
  const page = render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} />
    <OkrMainChat embedded projectId="project" draft={emptyConfiguration()} workspace={null} onClose={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.size).toBe(2))
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 1, kind: 'message.started', branchId: 'branch', payload: { messageId: 'working', turnId: 'turn' } })
    await emit(cid, { id: 2, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'working', turnId: 'turn', offset: 0, text: 'Checking the source.' } })
    await emit(cid, { id: 3, kind: 'tool.started', branchId: 'branch', payload: { activity: {
      id: 'tool:read', kind: 'tool', name: 'file_read', anchorMessageId: 'working', state: 'running', startedMs: 100, updatedMs: 100,
      preview: { input: { text: 'README.md', truncated: false }, output: null },
    } } })
  }
  expect(page.container.querySelectorAll('.agent-activity[data-state="running"]')).toHaveLength(2)
  expect(screen.queryByText('The source is verified.')).toBeNull()
  for (const button of screen.getAllByRole('button', { name: /agent.activity.read/ })) fireEvent.click(button)
  expect(screen.getAllByText('README.md')).toHaveLength(2)
  for (const cid of ['home', 'project-main']) await emit(cid, { id: 4, kind: 'tool.completed', branchId: 'branch', payload: { activity: {
    id: 'tool:read', kind: 'tool', name: 'file_read', anchorMessageId: 'working', state: 'succeeded', startedMs: 100, updatedMs: 200,
    preview: { input: { text: 'README.md', truncated: false }, output: { text: 'Verified source content', truncated: false } },
  } } })
  await waitFor(() => expect(screen.getAllByText('Verified source content')).toHaveLength(2))
  expect(page.container.querySelectorAll('.agent-activity[data-state="succeeded"]')).toHaveLength(2)
  expect(screen.queryByText('The source is verified.')).toBeNull()
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 5, kind: 'message.started', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn' } })
    await emit(cid, { id: 6, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn', offset: 0, text: 'The source is verified.' } })
    await emit(cid, { id: 7, kind: 'message.completed', branchId: 'branch', payload: { messageId: 'answer', turnId: 'turn' } })
  }
  expect(screen.getAllByText('The source is verified.')).toHaveLength(2)
  expect(screen.getAllByText('Verified source content')).toHaveLength(2)
})

it('streams provisional prose through both hosts, keeps checking visible, then replaces it once', async () => {
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} />
    <OkrMainChat embedded projectId="project" draft={emptyConfiguration()} workspace={null} onClose={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.size).toBe(2))
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 1, kind: 'message.started', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn' } })
    await emit(cid, { id: 2, kind: 'reply.preview', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn', offset: 0, text: '正文😀', state: 'generating' } })
  }
  await waitFor(() => expect(screen.getAllByText('正文😀')).toHaveLength(2))
  expect(screen.getAllByText('agent.replyPreview.generating')).toHaveLength(2)
  expect(screen.queryByRole('button', { name: 'agent.remember' })).toBeNull()
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 3, kind: 'reply.preview', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn', offset: 3, text: '继续', state: 'checking' } })
    await emit(cid, { id: 4, kind: 'message.tool_calls', branchId: 'branch', payload: { messageId: 'draft', calls: [{ id: 'reply-call' }] } })
  }
  await waitFor(() => expect(screen.getAllByText('正文😀继续')).toHaveLength(2))
  expect(screen.getAllByText('agent.replyPreview.checking')).toHaveLength(2)
  for (const cid of ['home', 'project-main']) {
    await emit(cid, { id: 5, kind: 'message.started', branchId: 'branch', payload: { messageId: 'approved', turnId: 'turn' } })
    await emit(cid, { id: 6, kind: 'message.delta', branchId: 'branch', payload: { messageId: 'approved', turnId: 'turn', offset: 0, text: '正文😀继续' } })
    await emit(cid, { id: 7, kind: 'message.completed', branchId: 'branch', payload: { messageId: 'approved', turnId: 'turn' } })
  }
  await waitFor(() => expect(screen.getAllByText('正文😀继续')).toHaveLength(2))
  expect(document.querySelectorAll('.agent-reply-preview')).toHaveLength(0)
  expect(screen.getAllByRole('button', { name: 'agent.remember' })).toHaveLength(2)
})

it('withdraws a failed candidate and ignores its late preview event', async () => {
  render(<App><OkrMainChat embedded projectId="project" draft={emptyConfiguration()} workspace={null} onClose={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('project-main')).toBe(true))
  await emit('project-main', { id: 1, kind: 'message.started', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn' } })
  await emit('project-main', { id: 2, kind: 'reply.preview', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn', offset: 0, text: 'Provisional only', state: 'generating' } })
  await screen.findByText('Provisional only')
  await emit('project-main', { id: 3, kind: 'turn.failed', branchId: 'branch', payload: { turnId: 'turn', error: 'MODEL_HTTP_500' } })
  await waitFor(() => expect(screen.queryByText('Provisional only')).toBeNull())
  await emit('project-main', { id: 4, kind: 'reply.preview', branchId: 'branch', payload: { messageId: 'draft', turnId: 'turn', offset: 0, text: 'Late candidate', state: 'generating' } })
  expect(screen.queryByText('Late candidate')).toBeNull()
  expect(screen.queryByRole('button', { name: 'agent.remember' })).toBeNull()
})

it('recovers a phone reply announced by notifications when the chat stream misses completion', async () => {
  state.phone = true
  const props = { cid: 'home', branch: '', node: null, inboxOpen: false, select: vi.fn(), notifications: vi.fn(), projects: [], onSession: vi.fn(), onOverview: vi.fn() }
  const inbox = { conversations: [{ id: 'home' }], refresh: vi.fn(), cursor: 0 } as any
  const view = render(<App><AgentChat {...props} inbox={inbox} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  const completed = { ...snapshot('home'), snapshotCursor: 4, messages: [{ id: 'answer', branch_id: 'branch', role: 'assistant', status: 'completed', seq: 1, content: { text: 'Reply already delivered' } }] }
  state.snapshots.set('home', completed)
  view.rerender(<App><AgentChat {...props} inbox={{ ...inbox, cursor: 4 }} /></App>)
  await screen.findByText('Reply already delivered')
  expect(screen.queryByLabelText('agent.responding')).toBeNull()
})

it.each([false, true])('opens /model while Main is running, preserves the turn and updates from SSE (phone=%s)', async phone => {
  state.phone = phone
  const original = state.api.getMockImplementation()!
  let current = 'saved-model'
  state.api.mockImplementation(async (method, path, body) => {
    if (method === 'POST' && body?.text === '/model') return { data: { kind: 'ui_action', action: 'model' } }
    if (path === '/agent/model-settings') {
      if (method === 'PUT') current = body.main.model
      return { data: { main: { model: current, images: true } } }
    }
    if (path === '/agent/models') return { data: { models: ['saved-model', 'next-model'] } }
    return original(method, path, body)
  })
  state.snapshots.set('home', { ...snapshot('home'), turns: [{ id: 'running', state: 'running' }], messages: [
    { id: 'partial', branch_id: 'branch', turn_id: 'running', role: 'assistant', status: 'streaming', seq: 1, content: { text: 'Existing partial reply' } },
  ] })
  render(<App><AgentChat cid="home" branch="" node={null} inbox={{ conversations: [{ id: 'home' }], refresh: vi.fn() } as any} inboxOpen={false} select={vi.fn()} notifications={vi.fn()} projects={[]} onSession={vi.fn()} onOverview={vi.fn()} /></App>)
  await waitFor(() => expect(state.streams.has('home')).toBe(true))
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.message' }), { target: { value: '/model' } })
  fireEvent.click(screen.getByRole('button', { name: 'agent.send' }))
  const option = await screen.findByRole('option', { name: 'next-model' })
  expect(screen.getByText('Existing partial reply')).toBeTruthy()
  fireEvent.click(option)
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('PUT', '/agent/model-settings', { main: { model: 'next-model', reasoningEffort: null } }))
  await waitFor(() => expect(screen.queryByRole('option', { name: 'next-model' })).toBeNull())
  expect(screen.getByText('Existing partial reply')).toBeTruthy()
  fireEvent.change(screen.getByRole('textbox', { name: 'agent.message' }), { target: { value: 'Unsaved draft' } })
  current = 'changed-elsewhere'
  await emit('home', { id: 1, kind: 'model.changed', payload: { model: current } })
  await screen.findByText('changed-elsewhere')
  expect(screen.getByRole('textbox', { name: 'agent.message' })).toHaveProperty('value', 'Unsaved draft')
  expect(state.api.mock.calls.filter(call => call[0] === 'POST' && call[1].endsWith('/messages'))).toHaveLength(1)
  expect(state.api.mock.calls.some(call => call[1].includes('/fork') || call[1].includes('/interrupt'))).toBe(false)
})
