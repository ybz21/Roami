// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import AgentActivity from './AgentActivity'
import type { AgentActivityItem } from './agent-protocol'
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => key + (p ? ' ' + Object.values(p).join(' ') : ''), locale: 'en-US' }) }))
vi.mock('../../../api', () => ({ api: vi.fn() }))
afterEach(() => { cleanup(); vi.clearAllMocks() })
const task = (state: string, delivered = false): AgentActivityItem => ({ id: 'task:t', kind: 'task', name: 'codex', anchorMessageId: 'm', taskId: 't', state, delivered, external: true, target: 'session-one', startedMs: 1000, updatedMs: 2000 })
it('keeps a failed dispatch visible while collapsed and never describes it as delivered', () => {
  render(<AgentActivity items={[{ ...task('failed'), errorCode: 'SESSION_NOT_IDLE' }]} onSession={vi.fn()} />)
  expect(screen.getByRole('status').textContent).toContain('agent.activity.notDelivered')
  expect(screen.getByRole('status').textContent).toContain('agent.activity.sessionBusy')
  expect(document.querySelector('.agent-activity-details')).toBeNull()
  fireEvent.click(screen.getByRole('button'))
  expect(document.querySelector('.agent-activity-details')).toBeTruthy()
  expect(screen.queryByText('agent.activity.openSession')).toBeNull()
})
it('updates the same task from queued to running and opens only the bound session', () => {
  const open = vi.fn(), view = render(<AgentActivity items={[task('queued')]} onSession={open} />)
  fireEvent.click(screen.getByRole('button'))
  expect(screen.getByText('agent.activity.state.queued')).toBeTruthy()
  view.rerender(<AgentActivity items={[task('running', true)]} onSession={open} />)
  fireEvent.click(screen.getByText('agent.activity.openSession'))
  expect(open).toHaveBeenCalledWith('session-one')
  expect(document.querySelectorAll('[data-activity-id]')).toHaveLength(1)
})

it('shows tools, timestamps and running state without expanding and does not label unknown as success', () => {
  const item = { ...task('running'), id: 'tool:one', kind: 'tool' as const, name: 'shell' }
  const view = render(<AgentActivity items={[item]} onSession={vi.fn()} />)
  expect(screen.getByText('agent.activity.shell shell')).toBeTruthy()
  expect(screen.getByText('agent.activity.state.running')).toBeTruthy()
  expect(document.querySelector('time')?.dateTime).toBe('1970-01-01T00:00:01.000Z')
  view.rerender(<AgentActivity items={[{ ...item, state: 'unrecognized-provider-state' }]} onSession={vi.fn()} />)
  expect(document.querySelector('[data-state="unknown"]')).toBeTruthy()
  expect(screen.queryByText('agent.activity.state.succeeded')).toBeNull()
})

it('collapses consecutive steps together and keeps failures visible in the group summary', () => {
  render(<AgentActivity items={[{ ...task('succeeded'), id: 'tool:first', kind: 'tool', name: 'read' }, { ...task('unknown'), id: 'tool:second', kind: 'tool', name: 'browser_act' }]} onSession={vi.fn()} conversationId="c" />)
  expect(screen.getByRole('button').getAttribute('aria-expanded')).toBe('false')
  expect(document.querySelectorAll('[data-activity-id]')).toHaveLength(0)
  expect(screen.getByText('agent.activity.needsAttention')).toBeTruthy()
  expect(screen.getByText('agent.activity.problems 1')).toBeTruthy()
  expect(screen.queryByText('agent.activity.state.succeeded')).toBeNull()
})

it('loads input and output only on expansion and refreshes an open running step', async () => {
  const { api } = await import('../../../api')
  vi.mocked(api).mockResolvedValueOnce({ data: { id: 'tool:one', state: 'running', input: { text: '{"query":"browser"}', truncated: false }, output: null } }).mockResolvedValueOnce({ data: { id: 'tool:one', state: 'succeeded', input: { text: '{"query":"browser"}', truncated: false }, output: { text: '{"found":3}', truncated: true } } })
  const item = { ...task('running'), id: 'tool:one', kind: 'tool' as const, name: 'tool_search' }
  const view = render(<AgentActivity items={[item]} onSession={vi.fn()} conversationId="c" branchId="b" />)
  expect(api).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button'))
  await screen.findByText('agent.activity.noOutput')
  expect(api).toHaveBeenCalledWith('GET', '/agent/conversations/c/activities/tool%3Aone?branchId=b', undefined, expect.objectContaining({ signal: expect.any(AbortSignal) }))
  fireEvent.click(screen.getByText('agent.activity.input'))
  expect(screen.getByText('{"query":"browser"}')).toBeTruthy()
  view.rerender(<AgentActivity items={[{ ...item, state: 'succeeded', updatedMs: 3000 }]} onSession={vi.fn()} conversationId="c" branchId="b" />)
  await screen.findByText('{"found":3}')
  expect(screen.getByText('agent.activity.previewTruncated')).toBeTruthy()
  expect(document.querySelector('.agent-activity-toggle')?.getAttribute('aria-expanded')).toBe('true')
})

it('reports unavailable historical details and allows a retry without claiming success', async () => {
  const { api } = await import('../../../api')
  vi.mocked(api).mockRejectedValueOnce(new Error('removed')).mockResolvedValueOnce({ data: { id: 'tool:gone', state: 'unknown', input: { text: '{}', truncated: false }, output: null } })
  render(<AgentActivity items={[{ ...task('unknown'), id: 'tool:gone', kind: 'tool', name: 'shell' }]} onSession={vi.fn()} conversationId="c" />)
  fireEvent.click(screen.getByRole('button'))
  await screen.findByRole('alert')
  fireEvent.click(screen.getByText('agent.retry'))
  await screen.findByText('agent.activity.noOutput')
  expect(screen.queryByText('agent.activity.state.succeeded')).toBeNull()
})

it('shows the concrete routing explanation while the group is collapsed and retains honest execution state', () => {
  const routingDecision = { version: 1, policyVersion: 'complexity-v3', action: 'new_task', executor: 'codex', complexity: 'complex' as const, complexityBasis: { uncertainty: 'Sources disagree' }, routingExplanation: 'Investigate conflicting sources and revise the result after checks', reasonCode: 'complex_professional', capabilityVerification: 'not_verified' }
  render(<AgentActivity items={[{ ...task('queued'), routingDecision }, { ...task('unknown'), id: 'tool:call', kind: 'tool', name: 'delegate', routingDecision }]} onSession={vi.fn()} />)
  expect(screen.getByText(/Investigate conflicting sources/)).toBeTruthy()
  expect(screen.getByText('agent.activity.problems 1')).toBeTruthy()
  fireEvent.click(screen.getByRole('button'))
  document.querySelectorAll('[data-activity-id] .agent-activity-toggle').forEach(button => fireEvent.click(button))
  expect(screen.getAllByText('Sources disagree')).toHaveLength(2)
  expect(screen.getAllByText('agent.routing.capabilitiesUnverified')).toHaveLength(2)
})


it('keeps past tool failures factual inside records without presenting a current task action', () => {
  render(<AgentActivity record items={[{ ...task('failed'), id: 'tool:old', kind: 'tool' }, { ...task('succeeded'), id: 'tool:recovered', kind: 'tool' }]} onSession={vi.fn()} />)
  expect(document.querySelectorAll('[data-activity-id]')).toHaveLength(2)
  expect(document.querySelector('[data-state=failed]')).toBeTruthy()
  expect(screen.queryByText('agent.activity.needsAttention')).toBeNull()
})

it('keeps a failure the agent already moved past out of the attention count', () => {
  const items: AgentActivityItem[] = [
    { ...task('failed'), id: 'tool:retry', kind: 'tool', name: 'bash', errorCode: 'COMMAND_EXIT_NONZERO' },
    { ...task('succeeded'), id: 'tool:fixed', kind: 'tool', name: 'bash' },
  ]
  render(<AgentActivity items={items} onSession={vi.fn()} conversationId="c" />)
  expect(screen.queryByText('agent.activity.problems 1')).toBeNull()
  expect(screen.queryByText('agent.activity.needsAttention')).toBeNull()
  expect(screen.getByText('agent.activity.finished')).toBeTruthy()
  fireEvent.click(screen.getByRole('button'))
  expect(document.querySelector('[data-activity-id="tool:retry"]')?.getAttribute('data-severity')).toBe('note')
  expect(document.querySelector('[data-activity-id="tool:fixed"]')?.getAttribute('data-severity')).toBeNull()
})

it('keeps an unresolved failure alarming, and a tool rejection that never started quiet', () => {
  const alert: AgentActivityItem = { ...task('failed'), id: 'tool:stop', kind: 'tool', name: 'browser_act', errorCode: 'REMOTE_REQUIRED' }
  const view = render(<AgentActivity items={[alert, { ...task('succeeded'), id: 'tool:other', kind: 'task' }]} onSession={vi.fn()} />)
  expect(screen.getByText('agent.activity.problems 1')).toBeTruthy()
  view.rerender(<AgentActivity record items={[{ ...alert, executionStarted: false }]} onSession={vi.fn()} />)
  expect(document.querySelector('[data-activity-id="tool:stop"]')?.getAttribute('data-severity')).toBe('note')
})

it('names the step in the collapsed row so the record reads without expanding it', () => {
  render(<AgentActivity record items={[{ ...task('succeeded'), id: 'tool:help', kind: 'tool', name: 'bash', summary: 'roami help' }]} onSession={vi.fn()} />)
  expect(screen.getByText('roami help')).toBeTruthy()
})

it('keeps a long output folded and opens a short one', async () => {
  const { api } = await import('../../../api')
  const item = { ...task('succeeded'), id: 'tool:one', kind: 'tool' as const, name: 'bash' }
  const view = render(<AgentActivity items={[item]} onSession={vi.fn()} conversationId="c" />)
  vi.mocked(api).mockResolvedValueOnce({ data: { id: 'tool:one', state: 'succeeded', input: { text: 'roami help', truncated: false }, output: { text: 'x'.repeat(600), truncated: true } } })
  fireEvent.click(screen.getByRole('button'))
  await screen.findByText('agent.activity.output')
  expect(document.querySelector('.agent-activity-payloads details[open]')).toBeNull()
  vi.mocked(api).mockResolvedValueOnce({ data: { id: 'tool:one', state: 'succeeded', input: { text: 'roami help', truncated: false }, output: { text: 'ok', truncated: false } } })
  view.rerender(<AgentActivity items={[{ ...item, updatedMs: 4000 }]} onSession={vi.fn()} conversationId="c" />)
  await screen.findByText('ok')
  expect(document.querySelector('.agent-activity-payloads details[open]')).toBeTruthy()
})

it('uses streamed input and output previews immediately without a detail request', async () => {
  const { api } = await import('../../../api')
  const item: AgentActivityItem = { ...task('running'), id: 'tool:skill', kind: 'tool', name: 'skill_read', preview: { input: { text: '{"name":"browser_use"}', truncated: false }, output: null } }
  const view = render(<AgentActivity items={[item]} conversationId="c" onSession={vi.fn()} />)
  fireEvent.click(screen.getByRole('button'))
  await screen.findByText('agent.activity.noOutput')
  expect(api).not.toHaveBeenCalled()
  view.rerender(<AgentActivity items={[{ ...item, state: 'succeeded', updatedMs: 3000, preview: { ...item.preview!, output: { text: 'Browser skill instructions', truncated: false } } }]} conversationId="c" onSession={vi.fn()} />)
  await screen.findByText('Browser skill instructions')
  expect(screen.getByText('{"name":"browser_use"}')).toBeTruthy()
  expect(api).not.toHaveBeenCalled()
})

it('shows a declined assignment as not accepted rather than queued or an unknown outcome', () => {
  const item: AgentActivityItem = { ...task('blocked'), id: 'tool:declined', kind: 'tool', name: 'delegate', errorCode: 'TASK_CONTINUATION_REQUIRED' }
  render(<AgentActivity items={[item]} onSession={vi.fn()} />)
  expect(document.querySelector('[data-state="blocked"]')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('agent.activity.continueTask')
  expect(screen.queryByText('agent.activity.accepted')).toBeNull()
  expect(screen.queryByText('agent.activity.outcomeUnknown')).toBeNull()
})

it.each(['USE_REGISTERED_CLI_CAPABILITY', 'INVALID_CLI_ARGUMENTS'])('explains historical command rejection %s without claiming execution', errorCode => {
  render(<AgentActivity record items={[{ ...task('failed'), id: 'tool:rejected', kind: 'tool', name: 'bash', errorCode }]} onSession={vi.fn()} />)
  expect(screen.getByText('agent.activity.notExecuted')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain(errorCode === 'INVALID_CLI_ARGUMENTS' ? 'agent.activity.commandArguments' : 'agent.activity.commandUnavailable')
  expect(screen.queryByText('agent.activity.failedReason')).toBeNull()
  fireEvent.click(screen.getByRole('button'))
  expect(screen.getByText(errorCode)).toBeTruthy()
})

it('uses explicit execution evidence while keeping real command failures distinct', () => {
  const item: AgentActivityItem = { ...task('failed'), kind: 'tool', name: 'bash', executionStarted: false, errorCode: 'INVALID_TOOL_ARGUMENTS' }
  const view = render(<AgentActivity record items={[item]} onSession={vi.fn()} />)
  expect(screen.getByText('agent.activity.notExecuted')).toBeTruthy()
  view.rerender(<AgentActivity record items={[{ ...item, executionStarted: true, errorCode: 'COMMAND_EXIT_NONZERO' }]} onSession={vi.fn()} />)
  expect(screen.queryByText('agent.activity.notExecuted')).toBeNull()
  expect(screen.getByRole('status').textContent).toContain('agent.activity.commandFailed')
})
