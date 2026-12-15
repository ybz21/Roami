// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, TextareaHTMLAttributes } from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import SwarmTeamSettings from './SwarmTeamSettings'
import type { SwarmSnapshot } from './swarm-protocol'
import { WorkspaceStateProvider } from '../../view-state'

const test = vi.hoisted(() => ({
  api: vi.fn(),
  refresh: vi.fn(),
  confirm: vi.fn(),
  generation: 7,
  pending: null as { state: string; model: string; commandKey?: string } | null,
  catalog: null as Record<string, unknown> | null,
  directoryRevision: 'rev-latest' as string | undefined,
  models: ['free', 'vision'].map(id => ({ id, name: id, configured: true, enabled: true, pricing: 'confirmed-free' })) as Record<string, unknown>[],
}))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../api', () => ({ api: test.api }))
vi.mock('../../agent-registry', () => ({
  useRegisteredAgents: () => [
    { kind: 'claude', displayName: 'Claude Code', interactive: true, managed: true },
    { kind: 'codex', displayName: 'Codex', interactive: true, managed: true },
    { kind: 'antigravity', displayName: 'Antigravity CLI', interactive: true, managed: true },
    { kind: 'pi', displayName: 'Pi', interactive: true, managed: true },
    { kind: 'opencode', displayName: 'OpenCode', interactive: true, managed: true },
  ],
  agentDefinition: () => undefined,
}))
vi.mock('../cluster/node-url', () => ({ currentNodeId: () => null, useCurrentNodeId: () => null }))
vi.mock('../agent/workspace/useAgentData', () => ({ useAgentData: (path: string | null) => ({
  value: path?.endsWith('/execution')
    ? { projectId: 'project', conversationId: 'main', model: 'free', executor: 'claude', generation: test.generation, modelSelection: test.pending }
    : path === '/agent/model-gateway/catalog'
      ? test.catalog
      : { revision: test.directoryRevision, models: test.models },
  refresh: test.refresh,
}) }))
vi.mock('antd', () => ({
  App: { useApp: () => ({ modal: { confirm: test.confirm } }) },
  Button: ({ loading, htmlType, ...props }: ButtonHTMLAttributes<HTMLButtonElement> & { loading?: boolean; htmlType?: 'submit' }) => <button {...props} type={htmlType || 'button'} disabled={props.disabled || loading} />,
  Checkbox: ({ children }: { children: string }) => <label><input type="checkbox" />{children}</label>,
  Input: Object.assign(
    (props: InputHTMLAttributes<HTMLInputElement>) => <input {...props} />,
    { TextArea: ({ autoSize: _autoSize, ...props }: TextareaHTMLAttributes<HTMLTextAreaElement> & { autoSize?: unknown }) => <textarea {...props} /> },
  ),
  Select: ({ options, onChange, value, disabled, 'aria-label': label }: { options: { label: string; value: string; disabled?: boolean }[]; value?: string; disabled?: boolean; onChange: (value: string) => void; 'aria-label'?: string }) =>
    <select value={value} disabled={disabled} aria-label={label} onChange={event => onChange(event.target.value)}>{options.map(({ label, ...option }) => <option key={option.value} {...option}>{label}</option>)}</select>,
}))

const swarm: SwarmSnapshot = {
  id: 'team', name: 'Team', goal: 'Goal', mainConversationId: 'main', revision: 1, sequence: 1,
  paused: false, archived: false, state: 'running', scope: { kind: 'project', projectId: 'project' },
  target: {}, work: [], posts: [], mainMessages: [],
}
const waiting = { retryAtMs: 1796003092000 }
const mainPicker = () => screen.getByRole<HTMLSelectElement>('combobox', { name: 'swarm.conversation.main' })
const reviewPicker = () => screen.getByRole<HTMLSelectElement>('combobox', { name: 'swarm.settings.review' })
afterEach(() => {
  cleanup(); vi.clearAllMocks(); test.generation = 7; test.pending = null; test.catalog = null; test.directoryRevision = 'rev-latest'
  test.models = ['free', 'vision'].map(id => ({ id, name: id, configured: true, enabled: true, pricing: 'confirmed-free' }))
})

it('restores a model draft after the settings tab unmounts and guards its confirmed baseline', () => {
  const member = { id: 'member', name: 'Member', executor: 'claude', duty: '', state: 'idle' }
  const settings = (open: 'main' | 'member' | 'tasks', id = 'team') => <WorkspaceStateProvider>
    {open !== 'tasks' && <SwarmTeamSettings key={open + id} section="models" main={open === 'main'} data={{ ...swarm, id, mainState: 'idle' }}
      members={open === 'member' ? [member] : []} refresh={test.refresh} />}
  </WorkspaceStateProvider>
  const view = render(settings('main'))
  fireEvent.change(mainPicker(), { target: { value: 'vision' } })
  expect(reviewPicker().value).toBe('free')
  view.rerender(settings('tasks'))
  view.rerender(settings('member'))
  expect(screen.getByRole<HTMLSelectElement>('combobox', { name: 'Member' }).value).toBe('free')
  view.rerender(settings('main', 'other-team'))
  expect(mainPicker().value).toBe('free')
  view.rerender(settings('main'))
  expect(mainPicker().value).toBe('vision')
  test.generation = 8
  view.rerender(settings('main'))
  expect(mainPicker().value).toBe('free')
  expect(screen.getByText('swarm.settings.modelBaselineChanged')).toBeTruthy()
  expect(screen.getAllByRole<HTMLButtonElement>('button', { name: 'swarm.settings.apply' })[0].disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
  expect(screen.queryByText('swarm.settings.modelBaselineChanged')).toBeNull()
  expect(test.api).not.toHaveBeenCalled()
})

it('uses the same pending model command after the settings tab remounts', async () => {
  vi.useFakeTimers()
  try {
    let release!: (response: unknown) => void
    test.api.mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    const settings = (open: boolean) => <WorkspaceStateProvider>{open &&
      <SwarmTeamSettings section="models" data={{ ...swarm, mainState: 'idle' }} members={[]} refresh={test.refresh} />}</WorkspaceStateProvider>
    const view = render(settings(true))
    fireEvent.change(mainPicker(), { target: { value: 'vision' } })
    fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[0])
    view.rerender(settings(false))
    await act(async () => release({ data: { state: 'pending' } }))
    test.api.mockResolvedValueOnce({ data: { state: 'applied' } })
    view.rerender(settings(true))
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(test.api.mock.calls[1]).toEqual(test.api.mock.calls[0])
    expect(screen.queryByRole('button', { name: 'common.cancel' })).toBeNull()
  } finally { vi.useRealTimers() }
})

it('offers Main and Review model selection to an independent team', async () => {
  test.api.mockResolvedValueOnce({ data: { state: 'applied' } })
  const standalone = { ...swarm, scope: { kind: 'general' as const }, target: {} }
  render(<SwarmTeamSettings data={{ ...standalone, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  expect(mainPicker().disabled).toBe(false)
  expect(reviewPicker().disabled).toBe(false)
  fireEvent.change(mainPicker(), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[0]!)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/conversations/main/execution/model', {
    projectId: 'project', model: 'vision', expectedModel: 'free', expectedGeneration: 7,
    allowMetered: false, commandKey: expect.any(String),
  }))
})

it('changes the original Main model during a confirmed route wait', async () => {
  test.api.mockResolvedValueOnce({ data: { state: 'applied' } })
  render(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  expect(mainPicker().disabled).toBe(false)
  expect(reviewPicker().disabled).toBe(false)
  fireEvent.change(mainPicker(), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[0]!)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/conversations/main/execution/model', {
    projectId: 'project', model: 'vision', expectedModel: 'free', expectedGeneration: 7,
    allowMetered: false, commandKey: expect.any(String),
  }))
})

it('applies a Gateway review model while the original Main waits for a route', async () => {
  test.api.mockResolvedValueOnce({ data: { revision: 1, model: 'vision' } })
  render(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  fireEvent.change(reviewPicker(), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[1]!)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('PUT', '/agent/conversations/main/execution/review-model', {
    projectId: 'project', model: 'vision', expectedGeneration: 7, expectedReviewRevision: 0,
    allowMetered: false, commandKey: expect.any(String),
  }))
})

it.each([
  { mainState: 'queued' },
  { mainState: 'running', mainModelWait: waiting },
  { mainState: 'queued', mainModelWait: waiting, archived: true },
])('exposes Gateway choices without applying outside a current route wait %s', state => {
  render(<SwarmTeamSettings data={{ ...swarm, ...state }} members={[]} refresh={test.refresh} />)
  expect(mainPicker().disabled).toBe(Boolean(state.archived))
  expect(reviewPicker().disabled).toBe(Boolean(state.archived))
  expect(Array.from(reviewPicker().options, option => option.value)).toContain('vision')
  if (!state.archived) {
    fireEvent.change(mainPicker(), { target: { value: 'vision' } })
    fireEvent.change(reviewPicker(), { target: { value: 'vision' } })
  }
  for (const button of screen.getAllByRole<HTMLButtonElement>('button', { name: 'swarm.settings.apply' })) {
    expect(button.disabled).toBe(true)
  }
  expect(test.api).not.toHaveBeenCalled()
})

it('re-enables a pending switch, shows the failure reason and stops reposting', async () => {
  vi.useFakeTimers()
  test.api.mockResolvedValueOnce({ data: { state: 'pending' } })
  test.api.mockRejectedValueOnce(Object.assign(new Error('Conflict'), { status: 409, apiError: { message: 'Session moved' } }))
  render(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  fireEvent.change(mainPicker(), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[0]!)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  expect(mainPicker().disabled).toBe(false)
  expect(screen.getByRole('alert').textContent).toContain('Session moved')
  await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
  expect(test.api).toHaveBeenCalledTimes(2)
  vi.useRealTimers()
})

it('keeps a host-pending switch locked with a reason and reconciles manually', async () => {
  vi.useFakeTimers()
  let rejectCheck!: (error: unknown) => void
  test.api.mockResolvedValueOnce({ data: { state: 'pending' } })
  test.api.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectCheck = reject }))
  const view = render(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  fireEvent.change(mainPicker(), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' })[0]!)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  test.pending = { state: 'pending', model: 'vision' }
  view.rerender(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  await act(async () => { rejectCheck(Object.assign(new Error('Conflict'), { status: 409, apiError: { message: 'Session moved' } })); await Promise.resolve() })
  expect(mainPicker().disabled).toBe(true)
  expect(screen.getByRole('alert').textContent).toContain('Session moved')
  expect(screen.getByRole('button', { name: 'agent.retry' })).toBeTruthy()
  await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
  expect(test.api).toHaveBeenCalledTimes(2)
  test.pending = null
  test.api.mockResolvedValueOnce({ data: { state: 'applied' } })
  view.rerender(<SwarmTeamSettings data={{ ...swarm, mainState: 'queued', mainModelWait: waiting }} members={[]} refresh={test.refresh} />)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  expect(test.api).toHaveBeenCalledTimes(3)
  expect(mainPicker().disabled).toBe(false)
  expect(screen.queryByRole('alert')).toBeNull()
  vi.useRealTimers()
})

it('adds a member with the current team revision', async () => {
  test.api.mockResolvedValueOnce({ data: {} })
  render(<SwarmTeamSettings data={swarm} members={[]} refresh={test.refresh} />)
  fireEvent.change(screen.getByLabelText('swarm.settings.memberName'), { target: { value: 'ui' } })
  fireEvent.change(screen.getByLabelText('swarm.settings.memberDuty'), { target: { value: 'Build the interface' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.addMember' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/members', {
    commandKey: expect.any(String), expectedRevision: 1,
    members: [{ name: 'ui', executor: 'claude', duty: 'Build the interface' }],
  }))
})

it('configures a NULL-model member through execution migration while paused', async () => {
  test.api.mockResolvedValueOnce({ data: {} })
  const member = {
    id: 'null-model', name: 'no-model', executor: 'claude' as const, duty: 'Work', state: 'unassigned',
    registered: { id: 'null-model', swarm_id: 'team', name: 'no-model', executor: 'claude', dutyPreview: 'Work', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: null },
  }
  render(<SwarmTeamSettings data={{ ...swarm, paused: true, mainState: 'idle' }} members={[member]} refresh={test.refresh} />)
  const picker = screen.getByRole<HTMLSelectElement>('combobox', { name: 'no-model' })
  expect(picker.disabled).toBe(false)
  fireEvent.change(picker, { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' }).slice(-1)[0]!)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/execution-migrations', {
    expectedRevision: 1, members: [{ memberId: 'null-model', executor: 'claude', model: 'vision' }], commandKey: expect.any(String),
  }))
})

it('requires a pause before configuring a NULL-model member', () => {
  const member = {
    id: 'null-model', name: 'no-model', executor: 'claude' as const, duty: 'Work', state: 'unassigned',
    registered: { id: 'null-model', swarm_id: 'team', name: 'no-model', executor: 'claude', dutyPreview: 'Work', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: null },
  }
  render(<SwarmTeamSettings data={swarm} members={[member]} refresh={test.refresh} />)
  expect(screen.getByRole<HTMLSelectElement>('combobox', { name: 'no-model' }).disabled).toBe(true)
  expect(screen.getByText('swarm.settings.pauseRequired')).toBeTruthy()
})

it('shows the backend failure reason for a rejected model migration', async () => {
  test.api.mockRejectedValueOnce({ status: 409, apiError: { code: 'SWARM_MIGRATION_REQUIRES_PAUSE' } })
  const member = {
    id: 'null-model', name: 'no-model', executor: 'claude' as const, duty: 'Work', state: 'unassigned',
    registered: { id: 'null-model', swarm_id: 'team', name: 'no-model', executor: 'claude', dutyPreview: 'Work', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: null },
  }
  render(<SwarmTeamSettings data={{ ...swarm, paused: true, mainState: 'idle' }} members={[member]} refresh={test.refresh} />)
  fireEvent.change(screen.getByRole<HTMLSelectElement>('combobox', { name: 'no-model' }), { target: { value: 'vision' } })
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.settings.apply' }).slice(-1)[0]!)
  expect(await screen.findByText(/SWARM_MIGRATION_REQUIRES_PAUSE/)).toBeTruthy()
})

it('allows NULL-model migration while paused after an interrupted Main turn', () => {
  const member = {
    id: 'null-model', name: 'no-model', executor: 'claude' as const, duty: 'Work', state: 'unassigned',
    registered: { id: 'null-model', swarm_id: 'team', name: 'no-model', executor: 'claude', dutyPreview: 'Work', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: null },
  }
  render(<SwarmTeamSettings data={{ ...swarm, paused: true, mainState: 'interrupted' }} members={[member]} refresh={test.refresh} />)
  expect(screen.getByRole<HTMLSelectElement>('combobox', { name: 'no-model' }).disabled).toBe(false)
})

it('explains why NULL-model migration waits for a running Main turn', () => {
  const member = {
    id: 'null-model', name: 'no-model', executor: 'claude' as const, duty: 'Work', state: 'unassigned',
    registered: { id: 'null-model', swarm_id: 'team', name: 'no-model', executor: 'claude', dutyPreview: 'Work', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: null },
  }
  render(<SwarmTeamSettings data={{ ...swarm, paused: true, mainState: 'running' }} members={[member]} refresh={test.refresh} />)
  expect(screen.getByRole<HTMLSelectElement>('combobox', { name: 'no-model' }).disabled).toBe(true)
  expect(screen.getByText('swarm.settings.mainBusy')).toBeTruthy()
})

it('exposes all five CLI executors and native when adding a team member', async () => {
  test.api.mockResolvedValueOnce({ data: {} })
  render(<SwarmTeamSettings data={swarm} members={[]} refresh={test.refresh} />)
  const picker = screen.getByRole<HTMLSelectElement>('combobox', { name: 'swarm.settings.executor' })
  expect(Array.from(picker.options, option => option.value)).toEqual(['claude', 'codex', 'antigravity', 'pi', 'opencode', 'native'])
  fireEvent.change(screen.getByLabelText('swarm.settings.memberName'), { target: { value: 'agy-role' } })
  fireEvent.change(screen.getByLabelText('swarm.settings.memberDuty'), { target: { value: 'Review design' } })
  fireEvent.change(picker, { target: { value: 'antigravity' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.addMember' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/members', {
    commandKey: expect.any(String), expectedRevision: 1,
    members: [{ name: 'agy-role', executor: 'antigravity', duty: 'Review design' }],
  }))
})

it('supports optional model when adding a member and edits member config via PATCH without pausing', async () => {
  test.api.mockResolvedValue({ data: {} })
  render(<SwarmTeamSettings data={swarm} members={[]} refresh={test.refresh} />)
  fireEvent.change(screen.getByLabelText('swarm.settings.memberName'), { target: { value: 'ops' } })
  fireEvent.change(screen.getByLabelText('swarm.settings.memberDuty'), { target: { value: 'Line 1\nLine 2' } })
  fireEvent.change(screen.getByRole('combobox', { name: 'swarm.settings.memberModel' }), { target: { value: 'vision' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.addMember' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/members', {
    commandKey: expect.any(String), expectedRevision: 1,
    members: [{ name: 'ops', executor: 'claude', duty: 'Line 1\nLine 2', model: 'vision' }],
  }))

  cleanup()
  test.api.mockClear()
  const member = {
    id: 'm1', name: 'ops', executor: 'claude', duty: 'Initial duty', state: 'unassigned',
    registered: {
      id: 'm1', swarm_id: 'team', name: 'ops', executor: 'claude', dutyPreview: 'Initial duty',
      workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0, model: 'free',
    },
  }
  const view = render(<SwarmTeamSettings section="models" main={false} data={swarm} members={[member]} refresh={test.refresh} />)
  expect(screen.queryByRole('region', { name: 'swarm.settings.models' })).toBeNull()
  fireEvent.change(screen.getByDisplayValue('ops'), { target: { value: 'ops-renamed' } })
  fireEvent.change(screen.getByDisplayValue('Initial duty'), { target: { value: 'Updated\nduty' } })
  fireEvent.change(screen.getByRole('combobox', { name: 'swarm.settings.executor' }), { target: { value: 'codex' } })
  fireEvent.change(screen.getByRole('combobox', { name: 'swarm.settings.memberModel' }), { target: { value: 'vision' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.save' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('PATCH', '/agent/swarms/team/members/m1', {
    expectedRevision: 1, commandKey: expect.any(String),
    name: 'ops-renamed', duty: 'Updated\nduty', executor: 'codex', model: 'vision',
  }))
  const updated = {
    ...member, name: 'ops-renamed', duty: 'Updated\nduty', executor: 'codex',
    registered: { ...member.registered, name: 'ops-renamed', dutyPreview: 'Updated\nduty', executor: 'codex', model: 'vision' },
  }
  view.rerender(<SwarmTeamSettings section="models" main={false} data={{ ...swarm, revision: 2 }} members={[updated]} refresh={test.refresh} />)
  expect(screen.getByRole('status').textContent).toBe('swarm.settings.memberSaved')
})

it('exposes reconcile for unconfirmed and cancel for pending Main model selection using query params', async () => {
  test.pending = { state: 'unconfirmed', model: 'vision', commandKey: 'orig-cmd-1' }
  test.api.mockResolvedValue({ data: { state: 'applied' } })
  const view = render(<SwarmTeamSettings section="models" data={{ ...swarm, mainState: 'cancelled' }} members={[]} refresh={test.refresh} />)
  expect(screen.queryByRole('button', { name: 'swarm.settings.cancelModel' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.reconcileModel' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/conversations/main/execution/model/reconcile?commandKey=orig-cmd-1&projectId=project'))

  test.pending = { state: 'pending', model: 'vision', commandKey: 'orig-cmd-2' }
  view.rerender(<SwarmTeamSettings section="models" data={{ ...swarm, mainState: 'cancelled' }} members={[]} refresh={test.refresh} />)
  expect(screen.queryByRole('button', { name: 'swarm.settings.reconcileModel' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.cancelModel' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('DELETE', '/agent/conversations/main/execution/model?commandKey=orig-cmd-2&projectId=project'))
})

it('shows all latest configured gateway models, routes live Claude model switch in-place, and reconciles via query params', async () => {
  test.catalog = {
    revision: 'rev-latest',
    sources: [{ id: 'src-qwen', name: 'Qwen Plan', sourceKey: 'qwen-plan', protocol: 'openai-completions' }],
    models: [
      { id: 'pool-wb', name: 'workbuddy', aggregate: true, enabled: true, protocol: 'openai-completions', candidates: [{ sourceId: 'src-qwen', model: 'auto' }] },
      { id: 'm-qwen4', name: 'qwen4-max', enabled: true, protocol: 'openai-completions', candidates: [{ sourceId: 'src-qwen', model: 'qwen4-max' }] },
    ],
  }
  test.models = [
    { id: 'pool-wb', name: 'workbuddy', kind: 'aggregate', configured: true, enabled: true, pricing: 'unknown', protocol: 'openai-completions' },
    { id: 'm-qwen4', name: 'qwen4-max', kind: 'single', configured: true, enabled: true, pricing: 'unknown', protocol: 'openai-completions', sourceKey: 'qwen-plan' },
  ]
  const member = {
    id: 'm-claude', name: 'ops', executor: 'claude', duty: 'Run ops', state: 'failed',
    work: { id: 'w1', member_name: 'ops', task_id: 't1', revision: 8, executor: 'claude', state: 'failed' as const, title: 'Ops', goal: '', acceptance: '', integration: 0, dispatch_error: null, deliverables: [], dependencies: [], attempt: { runId: 'r1', state: 'failed', sessionId: null } },
    registered: {
      id: 'm-claude', swarm_id: 'team', name: 'ops', executor: 'claude', dutyPreview: 'Run ops',
      workId: 'w1', taskId: 't1', taskRevision: 8, state: 'failed', memoryPath: '', roundCount: 1, model: 'pool-wb',
      provider: { generation: 7, sessionId: 'exec-1', executor: 'claude', model: 'pool-wb' },
    },
  }
  test.api.mockResolvedValue({ data: { state: 'pending' } })
  const view = render(<SwarmTeamSettings section="models" main={false} data={swarm} members={[member]} refresh={test.refresh} />)
  expect(screen.queryByRole('region', { name: 'swarm.settings.models' })).toBeNull()
  const picker = screen.getByRole<HTMLSelectElement>('combobox', { name: 'swarm.settings.memberModel' })
  expect(Array.from(picker.options, option => option.label)).toEqual(['swarm.settings.memberModelDefault', 'workbuddy', 'qwen-plan/qwen4-max'])
  fireEvent.change(picker, { target: { value: 'm-qwen4' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.save' }))
  expect(test.confirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'swarm.settings.meteredTitle', content: 'qwen-plan/qwen4-max' }))
  await (test.confirm.mock.lastCall?.[0] as { onOk: () => Promise<void> }).onOk()
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/members/m-claude/model', {
    model: 'm-qwen4', allowMetered: true, taskId: 't1', expectedGeneration: 7,
    expectedTaskRevision: 8, expectedRunId: 'r1', expectedModel: 'pool-wb', commandKey: expect.any(String),
  }))
  expect(screen.queryByText('swarm.settings.memberSaved')).toBeNull()

  const unconfirmedMember = {
    ...member,
    registered: { ...member.registered, modelSelection: { state: 'unconfirmed', model: 'm-qwen4', commandKey: 'mem-cmd-9' } },
  }
  view.rerender(<SwarmTeamSettings section="models" main={false} data={swarm} members={[unconfirmedMember]} refresh={test.refresh} />)
  expect(picker.disabled).toBe(true)
  expect(screen.queryByRole('button', { name: 'swarm.settings.cancelModel' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.reconcileModel' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/team/members/m-claude/model/reconcile?commandKey=mem-cmd-9'))
})
