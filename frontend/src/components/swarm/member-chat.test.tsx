// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import SwarmMemberChat from './SwarmMemberChat'
import type { SwarmSnapshot } from './swarm-protocol'
import { swarmMembers } from './swarm-members'

const state = vi.hoisted(() => ({ api: vi.fn(), sessions: [{ name: 'original', agent: 'codex', dormant: false, exited: false, projectKey: 'project' }] as Array<{ name: string; agent: string; dormant: boolean; exited?: boolean; projectKey: string }>, failed: false, antigravityChat: {} as Record<string, string>, privateSupported: true, privateRefresh: vi.fn() }))
vi.mock('../../api', () => ({ api: (...args: unknown[]) => state.api(...args) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false, landscape: false }) }))
vi.mock('./useSwarmPrivateMessages', () => ({
  useSwarmPrivateMessages: () => ({ supported: state.privateSupported, records: [], refresh: state.privateRefresh }),
}))
vi.mock('../../session-overview', () => ({ useSessionOverview: () => ({ value: state.sessions, loaded: true, failed: state.failed }) }))
vi.mock('../../agent-kind', async () => {
  const actual = await vi.importActual<typeof import('../../agent-kind')>('../../agent-kind')
  return { ...actual, useAgentKindInventory: () => ({ value: { kinds: {}, alternatives: {}, antigravityChat: state.antigravityChat }, loaded: true, failed: false }) }
})
vi.mock('../cluster/node-url', () => ({ nodeApi: (path: string) => path, useCurrentNodeId: () => null, currentNodeId: () => null }))
vi.mock('../chat/AntigravityChat', () => ({ default: ({ name, identity }: any) => <p>antigravity:{name}:{identity}</p> }))
vi.mock('../chat/CodexChat', () => ({ default: ({ name, onSend }: any) => <button onClick={() => { void onSend('Continue').catch(() => {}) }}>codex:{name}</button> }))
vi.mock('../chat/ClaudeChat', () => ({ default: ({ name }: any) => <p>claude:{name}</p> }))
vi.mock('../chat/OpenCodeChat', () => ({ default: ({ name }: any) => <p>opencode:{name}</p> }))
vi.mock('../chat/PiChat', () => ({ default: ({ name }: any) => <p>pi:{name}</p> }))
vi.mock('../terminal/AgentViewToggle', () => ({ default: ({ agent, chat, onToggle }: any) => <button aria-pressed={chat} onClick={onToggle}>{agent}-view</button> }))
vi.mock('../terminal/Terminal', () => ({ default: ({ name, active, restore }: any) => <p data-testid="terminal" data-active={active} data-restore={String(restore)}>terminal:{name}</p> }))
vi.mock('../agent/native/NativeSession', () => ({ default: ({ id, expectedTask }: any) => <p>native:{id}:{expectedTask.id}</p> }))
function snapshot(executor = 'codex'): SwarmSnapshot {
  return { id: 'swarm', name: 'Team', goal: '', mainConversationId: 'main', revision: 1, sequence: 1, paused: false, archived: false, state: 'running', target: { projectId: 'project' }, memberProtocol: 1, posts: [], mainMessages: [], work: [{ id: 'work', memberId: 'member', member_name: 'Member', executor, title: 'Work', goal: '', acceptance: '', integration: 0, dependencies: [], dispatch_error: null, task_id: 'task', revision: 2, state: 'running', attempt: { runId: 'run', state: 'running', sessionId: 'original' } }], members: [{ id: 'member', swarm_id: 'swarm', name: 'Member', executor, dutyPreview: '', workId: 'work', taskId: 'task', taskRevision: 2, state: 'running', memoryPath: '', roundCount: 2, instance: { id: 'instance', taskId: 'task', conversationId: 'worker', branchId: 'branch', nativeSessionId: executor === 'native' ? 'native-original' : null, state: 'assigned' } }] }
}
function detail(executor = 'codex') { return { task: { id: 'task', revision: 2, executor, projectId: 'project', ...(executor === 'native' ? { nativeSession: { id: 'native-original', conversationId: 'worker' } } : {}) }, attempts: [{ id: 'run', revision: 2, sessionId: 'original', state: 'running' }] } }
const props = { onMain: vi.fn(), onSession: vi.fn(), onChanged: vi.fn() }
function view(data: SwarmSnapshot) { return <SwarmMemberChat data={data} member={swarmMembers(data)[0]} {...props} /> }
beforeEach(() => { localStorage.clear(); state.failed = false; state.privateSupported = true; state.antigravityChat = {}; state.sessions = [{ name: 'original', agent: 'codex', dormant: false, projectKey: 'project' }]; state.api.mockReset().mockResolvedValue({ data: detail() }); vi.clearAllMocks() })
afterEach(cleanup)

it('recovers the unavailable member and refreshes the task and session overview', async () => {
  state.sessions = []
  const refresh = vi.fn()
  window.addEventListener('roami:sessions-changed', refresh, { once: true })
  state.api.mockImplementation(async (method) => {
    if (method !== 'POST') return { data: detail() }
    state.sessions = [{ name: 'original', agent: 'codex', dormant: false, projectKey: 'project' }]
    return { data: { status: 'ok' } }
  })
  render(view(snapshot()))
  fireEvent.click(await screen.findByRole('button', { name: 'swarm.sessionRecovery.action' }))
  await screen.findByText('codex:original')
  expect(state.api).toHaveBeenCalledWith('POST', '/agent/swarms/swarm/recovery/run')
  expect(state.api.mock.calls.filter(call => call[1] === '/agent/tasks/task')).toHaveLength(2)
  expect(refresh).toHaveBeenCalledOnce()
  expect(props.onChanged).toHaveBeenCalledOnce()
})

it('disables repeat recovery while pending and shows localized evidence feedback', async () => {
  state.sessions = []
  let complete!: (value: unknown) => void
  state.api.mockImplementation(async (method) => method === 'POST'
    ? new Promise(resolve => { complete = resolve })
    : { data: detail() })
  render(view(snapshot()))
  fireEvent.click(await screen.findByRole('button', { name: 'swarm.sessionRecovery.action' }))
  const working = screen.getByRole<HTMLButtonElement>('button', { name: 'swarm.sessionRecovery.working' })
  expect(working.disabled).toBe(true)
  await act(async () => complete({ data: { status: 'blocked', steps: [{ code: 'SWARM_RECOVERY_EVIDENCE_PENDING' }] } }))
  expect(await screen.findByText('swarm.sessionRecovery.evidencePending')).toBeTruthy()
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'swarm.sessionRecovery.action' }).disabled).toBe(false)
  expect(props.onChanged).toHaveBeenCalledOnce()
})

it.each(['closing', 'closed', 'unknown'])('offers refresh and task actions for a %s session even with a registered provider', async stateName => {
  const data = snapshot()
  data.members![0].provider = { generation: 1, model: 'fixture', sessionId: 'original' }
  state.sessions = []
  state.api.mockResolvedValue({ data: { ...detail(), sessionClosure: { state: stateName } } })
  render(view(data))
  fireEvent.click(await screen.findByRole('button', { name: 'agent.retry' }))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[1] === '/agent/tasks/task')).toHaveLength(2))
  expect(screen.queryByRole('button', { name: 'swarm.sessionRecovery.action' })).toBeNull()
  expect(screen.getByRole('button', { name: 'swarm.managed.openTask' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'swarm.relations.adjustMain' })).toBeTruthy()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('offers recovery for an unassigned member with a missing registered CLI provider', async () => {
  const data = snapshot()
  const member = data.members![0]
  Object.assign(member, { workId: null, taskId: null, taskRevision: null, instance: null,
    provider: { generation: 1, model: 'fixture', sessionId: 'original' } })
  state.sessions = []
  render(view(data))
  expect(await screen.findByRole('button', { name: 'swarm.sessionRecovery.action' })).toBeTruthy()
})

it('offers only refresh when task details could not be verified', async () => {
  const data = snapshot()
  data.members![0].provider = { generation: 1, model: 'fixture', sessionId: 'original' }
  state.sessions = []
  state.api.mockRejectedValue(new Error('task unavailable'))
  render(view(data))
  expect(await screen.findByRole('button', { name: 'agent.retry' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'swarm.sessionRecovery.action' })).toBeNull()
})

it.each(['codex', 'claude', 'opencode', 'pi', 'native'])('embeds the original %s conversation after exact identity verification', async executor => {
  state.sessions[0].agent = executor; state.api.mockResolvedValue({ data: detail(executor) })
  render(view(snapshot(executor)))
  expect(await screen.findByText(executor === 'native' ? 'native:native-original:task' : executor + ':original')).toBeTruthy()
  expect(state.api).toHaveBeenCalledWith('GET', '/agent/tasks/task', undefined, expect.objectContaining({ signal: expect.any(AbortSignal) }))
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})
it('shows the terminal-only notice for an unbound Antigravity member and renders chat when bound', async () => {
  state.sessions[0].agent = 'antigravity'
  state.api.mockResolvedValue({ data: detail('antigravity') })
  const mounted = render(view(snapshot('antigravity')))
  expect(await screen.findByText('chat.antigravityTerminalOnly')).toBeTruthy()
  expect(screen.getByTestId('terminal').textContent).toBe('terminal:original')
  expect(screen.queryByText('antigravity-view')).toBeNull()

  state.antigravityChat = { original: 'linux:42:99' }
  mounted.rerender(view(snapshot('antigravity')))
  expect(await screen.findByText('antigravity:original:linux:42:99')).toBeTruthy()
  expect(screen.getByText('antigravity-view')).toBeTruthy()
})
it('opens the recovered Claude terminal while keeping the completed attempt as history', async () => {
  const data = snapshot('claude')
  const member = data.members![0]
  member.instance = null
  member.provider = { generation: 2, model: 'fixture', sessionId: 'recovered' }
  data.work[0].state = 'succeeded'
  state.api.mockResolvedValue({ data: { ...detail('claude'), attempts: [{ ...detail('claude').attempts[0], state: 'succeeded' }] } })
  state.sessions = [{ name: 'recovered', agent: 'claude', dormant: false, projectKey: 'project' }]
  const mounted = render(view(data))
  expect(await screen.findByText('claude:recovered')).toBeTruthy()

  state.sessions[0].projectKey = 'foreign'
  mounted.rerender(view(data))
  expect(await screen.findByText('swarm.member.sessionUnavailable')).toBeTruthy()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})
it.each(['project', 'revision', 'run', 'closure', 'native identity', 'instance Main', 'live executor', 'live missing'])('rejects %s mismatches without creating or falling back to Main', async kind => {
  const data = snapshot(kind === 'native identity' ? 'native' : 'codex'), result: any = detail(data.work[0].executor)
  if (kind === 'project') result.task.projectId = 'foreign'
  if (kind === 'revision') result.attempts[0].revision = 1
  if (kind === 'run') result.attempts[0].id = 'previous'
  if (kind === 'closure') result.sessionClosure = { state: 'unknown' }
  if (kind === 'native identity') result.task.nativeSession.conversationId = 'foreign'
  if (kind === 'instance Main') data.members![0].instance!.conversationId = 'main'
  if (kind === 'live executor') state.sessions[0].agent = 'claude'
  if (kind === 'live missing') state.sessions = []
  state.api.mockResolvedValue({ data: result }); render(view(data))
  expect(await screen.findByText(kind === 'live missing' ? 'swarm.member.dormantWake' : 'swarm.member.sessionUnavailable')).toBeTruthy()
  expect(screen.getByRole('button', { name: kind === 'live missing' ? 'swarm.sessionRecovery.action' : 'agent.retry' })).toBeTruthy()
  expect(screen.queryByText('codex:original')).toBeNull(); expect(screen.queryByText(/^native:/)).toBeNull()
  expect(screen.getByPlaceholderText('swarm.member.wakePlaceholder')).toBeTruthy()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})
it('discards a deferred old-run response when the member advances, and immediately drops a removed live session', async () => {
  let resolve!: (value: unknown) => void
  state.api.mockReturnValueOnce(new Promise(done => { resolve = done }))
  const data = snapshot(), mounted = render(view(data))
  const next = structuredClone(data); next.work[0].revision = 3; next.work[0].attempt!.runId = 'next'; next.members![0].taskRevision = 3
  state.api.mockResolvedValue({ data: { ...detail(), task: { ...detail().task, revision: 3 }, attempts: [{ ...detail().attempts[0], revision: 3, id: 'next' }] } })
  mounted.rerender(view(next)); await screen.findByText('codex:original')
  await act(async () => resolve({ data: detail() }))
  expect(screen.getByText('codex:original')).toBeTruthy()
  state.sessions = []; mounted.rerender(view(next))
  expect(screen.queryByText('codex:original')).toBeNull()
  expect(screen.getByText('swarm.member.dormantWake')).toBeTruthy()
})
it('steers the original member and preserves an uncertain command key through remount', async () => {
  const data = snapshot(), first = render(view(data))
  await screen.findByText('codex:original')
  state.api.mockRejectedValueOnce(new Error('unknown'))
  fireEvent.click(screen.getByText('codex:original'))
  await waitFor(() => expect(state.api.mock.calls).toHaveLength(2))
  const request = state.api.mock.calls[1]
  expect(request).toEqual(['POST', '/agent/swarms/swarm/messages', expect.objectContaining({ audience: 'member', recipientMemberId: 'member', workId: 'work', taskRevision: 2, text: 'Continue', commandKey: expect.any(String) })])
  first.unmount(); state.api.mockResolvedValue({ data: detail() })
  render(view(data)); await screen.findByText('codex:original')
  fireEvent.click(screen.getByText('codex:original'))
  await waitFor(() => expect(state.api.mock.calls).toHaveLength(4))
  expect(state.api.mock.calls[3]).toEqual(request)
})

it('reuses a registered legacy CLI member without allocating a replacement instance', async () => {
  const data = snapshot(); data.members![0].instance = null
  state.api.mockResolvedValue({ data: { ...detail(), task: { ...detail().task, projectId: null, origin_conversation_id: 'main' } } })
  render(view(data)); expect(await screen.findByText('codex:original')).toBeTruthy()
  fireEvent.click(screen.getByText('codex:original'))
  await waitFor(() => expect(state.api.mock.calls).toHaveLength(2))
  expect(state.api.mock.calls[1]).toEqual(['POST', '/agent/swarms/swarm/messages', expect.objectContaining({ workId: 'work', taskRevision: 2 })])
})
it.each(['missing home', 'other home', 'other Main'])('rejects legacy CLI with %s', async kind => {
  const data = snapshot(); data.members![0].instance = null
  state.sessions[0].projectKey = kind === 'missing home' ? '' : kind === 'other home' ? 'foreign' : 'project'
  state.api.mockResolvedValue({ data: { ...detail(), task: { ...detail().task, projectId: null, origin_conversation_id: kind === 'other Main' ? 'foreign' : 'main' } } })
  render(view(data)); expect(await screen.findByText('swarm.member.sessionUnavailable')).toBeTruthy()
  expect(screen.queryByText('codex:original')).toBeNull()
})
it.each(['old group draft', 'unversioned member pending'])('holds the %s for review and requires a separate deliberate send', async source => {
  const data = snapshot()
  data.members![0].instance = null
  const key = 'original-command-key'
  localStorage.setItem('roami.swarm.draft:/agent/swarms/swarm', JSON.stringify({ scope: 'work', draft: 'Continue',
    ...(source === 'old group draft' ? { pending: { key, body: { text: 'Continue', workId: 'work', taskRevision: 1 } } } : {}) }))
  if (source === 'unversioned member pending') localStorage.setItem('roami.swarm.member.pending:/agent/swarms/swarm:member', JSON.stringify({ key, text: 'Continue', workId: 'work', revision: 1 }))
  const first = render(view(data))
  fireEvent.click(await screen.findByText('codex:original'))
  fireEvent.click(screen.getByText('codex:original'))
  expect(screen.getByRole('alert').textContent).toBe('swarm.workspace.legacyPending')
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
  expect(localStorage.getItem('roami.session.draft::original')).toBe('Continue')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.workspace.discardPending' }))
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
  first.unmount()
  render(view(data))
  fireEvent.click(await screen.findByText('codex:original'))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[0] === 'POST')).toHaveLength(1))
  const [, , body] = state.api.mock.calls.find(call => call[0] === 'POST')!
  expect(body).toMatchObject({ audience: 'member', recipientMemberId: 'member', taskRevision: 2, text: 'Continue' })
  expect(body.commandKey).not.toBe(key)
})

it('persists a private key conflict and blocks repeated submission across remount', async () => {
  const data = snapshot()
  const first = render(view(data))
  const send = await screen.findByText('codex:original')
  state.api.mockRejectedValueOnce(Object.assign(new Error('Conflict'), { apiError: { code: 'REQUEST_KEY_CONFLICT' } }))
  fireEvent.click(send)
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'swarm.workspace.pendingConflict')
  fireEvent.click(send)
  first.unmount()
  render(view(data))
  fireEvent.click(await screen.findByText('codex:original'))
  expect(screen.getByRole('alert').textContent).toBe('swarm.workspace.pendingConflict')
  expect(state.api.mock.calls.filter(call => call[0] === 'POST')).toHaveLength(1)
})

it.each(['codex', 'claude', 'opencode', 'pi'])('toggles %s on the same live instance, retains the choice, and drops a stale native target', async executor => {
  const data = snapshot(executor); state.sessions[0].agent = executor; state.api.mockResolvedValue({ data: detail(executor) })
  const mounted = render(view(data)); await screen.findByText(executor + ':original')
  fireEvent.click(screen.getByText(executor + '-view'))
  expect(screen.queryByText(executor + ':original')).toBeNull()
  expect(screen.getByTestId('terminal').dataset).toMatchObject({ active: 'true', restore: 'false' })
  expect(screen.getByTestId('terminal').textContent).toBe('terminal:original')
  fireEvent.click(screen.getByText(executor + '-view'))
  expect(screen.getByText(executor + ':original')).toBeTruthy()
  expect(screen.getByTestId('terminal').dataset.active).toBe('false')
  fireEvent.click(screen.getByText(executor + '-view')); mounted.unmount()
  const next = render(view(data)); await screen.findByText('terminal:original')
  expect(screen.queryByText(executor + ':original')).toBeNull()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
  state.sessions = []; next.rerender(view(data))
  expect(screen.queryByTestId('terminal')).toBeNull()
  expect(screen.getByText('swarm.member.dormantWake')).toBeTruthy()
})

it.each(['paused member', 'paused team', 'no private endpoint'])('keeps member delivery closed for %s', async reason => {
  const data = snapshot()
  if (reason === 'paused member') data.members![0].intakePaused = true
  if (reason === 'paused team') data.workPause = { state: 'paused' }
  if (reason === 'no private endpoint') state.privateSupported = false
  render(view(data))
  fireEvent.click(await screen.findByText('codex:original'))
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('refreshes authority after the host rejects a new continuation for paused intake', async () => {
  const data = snapshot()
  const mounted = render(view(data))
  const send = await screen.findByText('codex:original')
  state.api.mockRejectedValueOnce(Object.assign(new Error('SWARM_MEMBER_INTAKE_PAUSED'), { apiError: { code: 'SWARM_MEMBER_INTAKE_PAUSED' } }))
  fireEvent.click(send)
  await waitFor(() => expect(props.onChanged).toHaveBeenCalled())
  expect(state.privateRefresh).not.toHaveBeenCalled()
  expect(state.api.mock.calls.filter(call => call[0] === 'POST')).toHaveLength(1)
  mounted.unmount()
})

it('sends a wake message directly to a dormant recoverable member and reuses its command key on retry', async () => {
  state.sessions = []
  const data = snapshot('claude')
  data.work[0].state = 'failed'
  data.members![0].provider = { generation: 2, model: 'fixture', sessionId: 'original' }
  state.api.mockImplementation(async (method) => {
    if (method === 'GET') return { data: { ...detail('claude'), attempts: [{ ...detail('claude').attempts[0], state: 'failed' }] } }
    return { data: { ok: true } }
  })
  render(view(data))
  const input = await screen.findByPlaceholderText<HTMLTextAreaElement>('swarm.member.wakePlaceholder')
  expect(screen.getByText('swarm.member.dormantWake')).toBeTruthy()
  fireEvent.change(input, { target: { value: 'Wake up and continue' } })
  state.api.mockRejectedValueOnce(new Error('network'))
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', 'network')
  expect(input.value).toBe('Wake up and continue')

  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[0] === 'POST')).toHaveLength(2))
  const posts = state.api.mock.calls.filter(call => call[0] === 'POST')
  expect(posts[1]).toEqual(posts[0])
  expect(posts[1]).toEqual([
    'POST',
    '/agent/swarms/swarm/messages',
    {
      audience: 'member',
      recipientMemberId: 'member',
      text: 'Wake up and continue',
      commandKey: expect.any(String),
    },
  ])
  await waitFor(() => expect(input.value).toBe(''))
  expect(screen.getByText('swarm.member.wakeSent')).toBeTruthy()
  expect(state.privateRefresh).toHaveBeenCalledOnce()
})

it.each(['unknown attempt', 'unknown outcome', 'closed session'])('keeps wake composer available and sends lightweight wake for %s', async kind => {
  state.sessions = []
  const data = snapshot('claude')
  data.members![0].provider = { generation: 2, model: 'fixture', sessionId: 'original' }
  const attempt = kind === 'unknown attempt'
    ? { ...detail('claude').attempts[0], state: 'unknown' }
    : kind === 'unknown outcome'
      ? { ...detail('claude').attempts[0], state: 'failed', result: { outcomeKnown: false } }
      : { ...detail('claude').attempts[0], state: 'failed' }
  const taskDetail = {
    ...detail('claude'),
    attempts: [attempt],
    ...(kind === 'closed session' ? { sessionClosure: { state: 'closed' } } : {}),
  }
  state.api.mockImplementation(async method => method === 'GET' ? { data: taskDetail } : { data: { ok: true } })
  render(view(data))
  const input = await screen.findByPlaceholderText<HTMLTextAreaElement>('swarm.member.wakePlaceholder')
  fireEvent.change(input, { target: { value: 'Wake from ' + kind } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/agent/swarms/swarm/messages', {
    audience: 'member',
    recipientMemberId: 'member',
    text: 'Wake from ' + kind,
    commandKey: expect.any(String),
  }))
  expect(screen.getByText('swarm.member.wakeSent')).toBeTruthy()
})

it.each(['archived', 'retired'])('withholds wake composer when member is %s', async kind => {
  state.sessions = []
  const data = snapshot('claude')
  if (kind === 'archived') data.archived = true
  if (kind === 'retired') {
    data.members![0].state = 'retired'
    data.members![0].retiredAtMs = 123456
  }
  state.api.mockResolvedValue({ data: detail('claude') })
  render(view(data))
  expect(await screen.findByText('swarm.member.sessionUnavailable')).toBeTruthy()
  expect(screen.queryByPlaceholderText('swarm.member.wakePlaceholder')).toBeNull()
})

it.each(['TASK_REVISION_CHANGED', 'TASK_SESSION_CLOSED'])('falls back to lightweight send when direct send hits %s', async code => {
  const data = snapshot()
  state.api
    .mockResolvedValueOnce({ data: detail() })
    .mockRejectedValueOnce(Object.assign(new Error(code), { apiError: { code } }))
    .mockResolvedValueOnce({ data: { ok: true } })
  render(view(data))
  fireEvent.click(await screen.findByText('codex:original'))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[0] === 'POST')).toHaveLength(2))
  const posts = state.api.mock.calls.filter(call => call[0] === 'POST')
  expect(posts[0]).toEqual([
    'POST',
    '/agent/swarms/swarm/messages',
    {
      audience: 'member',
      recipientMemberId: 'member',
      workId: 'work',
      taskRevision: 2,
      text: 'Continue',
      commandKey: expect.any(String),
    },
  ])
  expect(posts[1]).toEqual([
    'POST',
    '/agent/swarms/swarm/messages',
    {
      audience: 'member',
      recipientMemberId: 'member',
      text: 'Continue',
      commandKey: expect.any(String),
    },
  ])
  expect(posts[1][2].commandKey).not.toBe(posts[0][2].commandKey)
  expect(localStorage.getItem('roami.swarm.member.pending:/agent/swarms/swarm:member')).toBeNull()
  expect(state.privateRefresh).toHaveBeenCalledOnce()
  expect(props.onChanged).toHaveBeenCalledOnce()
})

it('disables the wake composer while member intake is paused', async () => {
  state.sessions = []
  const data = snapshot('claude')
  data.members![0].intakePaused = true
  data.members![0].provider = { generation: 2, model: 'fixture', sessionId: 'original' }
  state.api.mockResolvedValue({ data: detail('claude') })
  render(view(data))
  const input = await screen.findByPlaceholderText<HTMLTextAreaElement>('swarm.member.wakePlaceholder')
  expect(input.disabled).toBe(true)
  expect(screen.getByText('swarm.workspace.intakePaused')).toBeTruthy()
})

it('starts an unassigned active member directly from private chat', async () => {
  state.sessions = []
  const data = snapshot('claude')
  data.work = []
  data.members![0] = {
    ...data.members![0],
    workId: null, taskId: null, taskRevision: null, state: 'unassigned', roundCount: 0, instance: null, provider: null,
  }
  state.api.mockResolvedValue({ data: { kind: 'assigned', workId: 'w-new', memberId: 'member', taskRevision: 1 } })
  render(view(data))
  const input = await screen.findByPlaceholderText<HTMLTextAreaElement>('swarm.member.startPlaceholder')
  expect(screen.getByText('swarm.member.unassignedStart')).toBeTruthy()
  fireEvent.change(input, { target: { value: 'Start checking X metrics' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/agent/swarms/swarm/messages', {
    audience: 'member', recipientMemberId: 'member', text: 'Start checking X metrics', commandKey: expect.any(String),
  }))
  expect(screen.getByText('swarm.member.startSent')).toBeTruthy()
})

it('allows retrying a pre-launch failed member directly from private chat', async () => {
  state.sessions = []
  const data = snapshot('claude')
  data.work[0].state = 'failed'
  data.work[0].attempt = { runId: 'run', state: 'failed', sessionId: null }
  data.members![0].instance = null
  data.members![0].provider = null
  state.api.mockImplementation(async method => method === 'GET'
    ? { data: { ...detail('claude'), attempts: [{ id: 'run', revision: 2, sessionId: null, state: 'failed', result: { outcomeKnown: true } }] } }
    : { data: { ok: true } })
  render(view(data))
  const input = await screen.findByPlaceholderText<HTMLTextAreaElement>('swarm.member.wakePlaceholder')
  expect(screen.getByText('swarm.member.prelaunchFailed')).toBeTruthy()
  fireEvent.change(input, { target: { value: 'Retry launch now' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/agent/swarms/swarm/messages', {
    audience: 'member', recipientMemberId: 'member', text: 'Retry launch now', commandKey: expect.any(String),
  }))
})

it('treats failed attempts with executionStarted=false as pre-launch failed even when a pane sessionId was allocated', async () => {
  state.sessions = []
  const data = snapshot('mcode')
  data.work[0].state = 'failed'
  data.work[0].attempt = { runId: 'run', state: 'failed', sessionId: 'exec-prelaunch' }
  data.members![0].instance = null
  data.members![0].provider = null
  state.api.mockImplementation(async method => method === 'GET'
    ? { data: { ...detail('mcode'), attempts: [{ id: 'run', revision: 1, sessionId: 'exec-prelaunch', state: 'failed', result: { executionStarted: false, outcomeKnown: true, summary: 'WORKSPACE_PRIOR_RESULT_MISSING' } }] } }
    : { data: { id: 'swarm', revision: 2 } })
  render(view(data))
  expect(await screen.findByText('swarm.member.prelaunchFailed')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith(
    'POST',
    '/agent/swarms/swarm/members/member/retry',
    { expectedRevision: 1, commandKey: expect.any(String) },
  ))
  expect(props.onChanged).toHaveBeenCalledOnce()
})

it('surfaces localized stop-unconfirmed feedback when member retry is rejected', async () => {
  state.sessions = []
  const data = snapshot('mcode')
  data.work[0].state = 'failed'
  data.work[0].attempt = { runId: 'run', state: 'failed', sessionId: null }
  data.members![0].instance = null
  data.members![0].provider = null
  state.api.mockImplementation(async method => method === 'GET'
    ? { data: { ...detail('mcode'), attempts: [{ id: 'run', revision: 1, sessionId: null, state: 'failed', result: { executionStarted: false, outcomeKnown: true } }] } }
    : Promise.reject(Object.assign(new Error('unconfirmed'), { apiError: { code: 'SWARM_MEMBER_STOP_UNCONFIRMED' } })))
  render(view(data))
  fireEvent.click(await screen.findByRole('button', { name: 'agent.retry' }))
  expect(await screen.findByText('swarm.error.memberStopUnconfirmed')).toBeTruthy()
  expect(props.onChanged).toHaveBeenCalledOnce()
})

it('shows queued starting status instead of session unavailable while waiting for workspace', async () => {
  state.sessions = []
  const data = snapshot('mcode')
  data.work[0].state = 'queued'
  data.work[0].attempt = { runId: 'run', state: 'accepted', sessionId: null }
  data.members![0].state = 'queued'
  data.members![0].instance = null
  data.members![0].provider = null
  state.api.mockResolvedValue({ data: { ...detail('mcode'), attempts: [{ id: 'run', revision: 1, sessionId: null, state: 'accepted' }] } })
  render(view(data))
  expect(await screen.findByText('swarm.member.queuedStarting')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'agent.retry' })).toBeNull()
})

it('treats exited pre-launch failed pane as offline with retry instead of dead terminal', async () => {
  state.sessions = [{
    name: 'exec-exited-prelaunch',
    dormant: false,
    exited: true,
    agent: 'mcode',
    projectKey: 'project',
  }]
  const data = snapshot('mcode')
  data.work[0].state = 'failed'
  data.work[0].attempt = { runId: 'run', state: 'failed', sessionId: 'exec-exited-prelaunch' }
  data.members![0].instance = null
  data.members![0].provider = null
  state.api.mockImplementation(async method => method === 'GET'
    ? { data: { ...detail('mcode'), attempts: [{ id: 'run', revision: 1, sessionId: 'exec-exited-prelaunch', state: 'failed', result: { executionStarted: false, outcomeKnown: true, inputStopped: true, summary: 'SESSION_INITIAL_LAUNCH_EXITED' } }] } }
    : { data: { id: 'swarm', revision: 2 } })
  render(view(data))
  expect(await screen.findByText('swarm.member.prelaunchFailed')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'agent.retry' })).toBeTruthy()
  expect(screen.queryByTestId('terminal')).toBeNull()
})
