// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import OkrMainChat from './OkrMainChat'
import { emptyConfiguration } from './okr-workspace'
import { nativeMainRequest, transferMainDraft } from './okr-main-native-draft'
import { sessionDraftKey } from '../../chat/session-draft'

const state = vi.hoisted(() => ({ api: vi.fn(), sessions: [] as any[], failed: false, turnState: '', threadFailed: false }))
vi.mock('../../../api', () => ({ api: state.api }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: false, size: 'large' }) }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../../../session-overview', () => ({ useSessionOverview: () => ({ value: state.sessions, loaded: true, failed: state.failed }) }))
vi.mock('../../cluster/node-url', () => ({ useCurrentNodeId: () => null, currentNodeId: () => null, nodeApi: (path: string) => '/api' + path }))
vi.mock('../../agent/chat/useAgentThread', () => ({ useAgentThread: (cid: string) => ({
  failed: state.threadFailed,
  view: cid && state.turnState ? { turns: [{ id: 'current-turn', state: state.turnState }], messages: [{ turn_id: 'current-turn', role: 'assistant', created_ms: 123 }] } : null,
}) }))
vi.mock('../../agent/chat/AgentConversation', () => ({ default: ({ cid, focusMessage, project }: any) => <p>legacy:{cid}:{focusMessage}:{project.nativeModel || ''}:{String(project.modelControlsDisabled)}</p> }))
vi.mock('../../chat/ExecutorSessionChat', () => ({ default: ({ executor, sessionId, mainTurn, onSend, onCommand }: any) => <><output>{mainTurn ? mainTurn.id + ":" + mainTurn.startedMs : "no running turn"}</output><button onClick={() => { void onSend('Continue the original team').catch(() => {}) }}>native:{executor}:{sessionId}</button><button onClick={() => { void onCommand('/model').catch(() => {}) }}>model command</button></> }))

const configuration = () => ({ conversationId: 'original-main', projectId: 'project', generation: 1, executor: 'claude', model: 'free', sessionId: 'original-provider' })
const props = () => ({ projectId: 'project', expectedConversationId: 'original-main', draft: emptyConfiguration(), workspace: null, onClose: vi.fn() })
const draftKey = 'roami.okr.main.draft:local:project'
beforeEach(() => {
  localStorage.clear(); state.failed = false; state.turnState = ''; state.threadFailed = false
  state.sessions = [{ name: 'original-provider', agent: 'claude', projectKey: 'project', dormant: false }]
  state.api.mockReset().mockImplementation(async (_method, path) => ({ data:
    path === '/agent/status' ? { projectOkrMain: true, projectMainExecution: true, conversationIdentity: true, okrMessageContext: true }
    : path === '/agent/conversations' ? { id: 'original-main' }
    : path.endsWith('/identity') ? { kind: 'project_main', projectId: 'project', conversationId: 'original-main' }
    : path.endsWith('/execution') ? configuration()
    : { kind: 'message' },
  }))
})
afterEach(cleanup)

it('renders the existing native provider but sends through the original Main queue', async () => {
  render(<OkrMainChat {...props()} />)
  fireEvent.click(await screen.findByText('native:claude:original-provider'))
  await waitFor(() => expect(state.api).toHaveBeenCalledWith('POST', '/agent/conversations/original-main/messages', expect.objectContaining({ text: 'Continue the original team', requestKey: expect.any(String), okrContext: expect.objectContaining({ version: 1, revision: 0 }) })))
  expect(state.api.mock.calls.some(call => call[1].includes('/sessions/') || call[1] === '/agent/main-conversation')).toBe(false)
  expect(state.api.mock.calls.some(call => call[1] === '/agent/conversations')).toBe(false)
})

it.each(['claude', 'codex', 'antigravity', 'pi', 'opencode'])('accepts %s as a bound Project Main executor', async executor => {
  state.sessions = [{ name: 'original-provider', agent: executor, projectKey: 'project', dormant: false }]
  const base = state.api.getMockImplementation()!
  state.api.mockImplementation(async (method, path) => path.endsWith('/execution')
    ? { data: { ...configuration(), executor } }
    : base(method, path))
  render(<OkrMainChat {...props()} />)
  expect(await screen.findByText(`native:${executor}:original-provider`)).toBeTruthy()
})

it.each(['home_main', 'member', 'foreign_project'])('refuses a %s identity from the team snapshot without trying to create a Main', async kind => {
  const base = state.api.getMockImplementation()!
  state.api.mockImplementation(async (method, path) => path.endsWith('/identity')
    ? { data: { kind: kind === 'foreign_project' ? 'project_main' : kind, projectId: 'foreign', conversationId: 'original-main' } }
    : base(method, path))
  render(<OkrMainChat {...props()} />)
  await screen.findByRole('alert')
  expect(state.api.mock.calls.some(call => call[1] === '/agent/conversations' || call[1].endsWith('/execution'))).toBe(false)
  expect(screen.queryByText(/^native:/)).toBeNull()
})

it('allows the server to bind a legacy team conversation with no explicit Main identity yet', async () => {
  const base = state.api.getMockImplementation()!
  state.api.mockImplementation(async (method, path) => path.endsWith('/identity')
    ? { data: { kind: 'conversation', conversationId: 'original-main' } }
    : base(method, path))
  render(<OkrMainChat {...props()} />)
  await screen.findByText('native:claude:original-provider')
  expect(state.api).toHaveBeenCalledWith('POST', '/agent/conversations', expect.objectContaining({ projectId: 'project' }))
})

it.each(['project', 'conversation', 'executor', 'generation', 'session'])('rejects a changed %s in the binding before displaying a provider', async kind => {
  const value: any = configuration()
  if (kind === 'project') value.projectId = 'foreign'
  if (kind === 'conversation') value.conversationId = 'home'
  if (kind === 'executor') value.executor = 'terminal'
  if (kind === 'generation') value.generation = 0
  if (kind === 'session') value.sessionId = ''
  state.api.mockImplementation(async (_method, path) => ({ data: path === '/agent/status' ? { projectOkrMain: true, projectMainExecution: true } : path === '/agent/conversations' ? { id: 'original-main' } : value }))
  render(<OkrMainChat {...props()} />)
  await screen.findByRole('alert')
  expect(screen.queryByText(/^native:/)).toBeNull()
  expect(state.api.mock.calls.some(call => call[1].endsWith('/messages'))).toBe(false)
})

it('immediately drops a closed or foreign live session and never opens homepage Main', async () => {
  const view = render(<OkrMainChat {...props()} />)
  await screen.findByText('native:claude:original-provider')
  state.sessions = [{ ...state.sessions[0], projectKey: 'foreign' }]
  view.rerender(<OkrMainChat {...props()} />)
  expect(screen.queryByText(/^native:/)).toBeNull()
  expect(screen.getByText('swarm.sessionRecovery.unavailable')).toBeTruthy()
  expect(state.api.mock.calls.some(call => call[1] === '/agent/main-conversation')).toBe(false)
})

it('recovers Main through its team and reloads the replacement execution', async () => {
  const base = state.api.getMockImplementation()!
  const onRecovered = vi.fn()
  const refresh = vi.fn()
  window.addEventListener('roami:sessions-changed', refresh, { once: true })
  state.sessions = []
  state.api.mockImplementation(async (method, path) => {
    if (path.endsWith('/recovery/run')) {
      state.sessions = [{ name: 'replacement', agent: 'claude', projectKey: 'project', dormant: false }]
      return { data: { status: 'ok' } }
    }
    if (path.endsWith('/execution') && state.sessions.length) {
      return { data: { ...configuration(), generation: 2, sessionId: 'replacement' } }
    }
    return base(method, path)
  })
  render(<OkrMainChat {...props()} swarmId="sw-team" onRecovered={onRecovered} />)
  fireEvent.click(await screen.findByRole('button', { name: 'swarm.sessionRecovery.action' }))
  await screen.findByText('native:claude:replacement')
  expect(state.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-team/recovery/run')
  expect(state.api.mock.calls.filter(call => call[1].endsWith('/execution'))).toHaveLength(2)
  expect(onRecovered).toHaveBeenCalledOnce()
  expect(refresh).toHaveBeenCalledOnce()
})

it('refreshes Main execution without requesting team recovery when there is no team', async () => {
  state.sessions = []
  render(<OkrMainChat {...props()} />)
  fireEvent.click(await screen.findByRole('button', { name: 'agent.retry' }))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[1].endsWith('/execution'))).toHaveLength(2))
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('retries only the refresh when Main recovery succeeded but reloading failed', async () => {
  const base = state.api.getMockImplementation()!
  let recovered = false
  let failRefresh = true
  state.sessions = []
  state.api.mockImplementation(async (method, path) => {
    if (path.endsWith('/recovery/run')) {
      recovered = true
      return { data: { status: 'ok' } }
    }
    if (path.endsWith('/execution') && recovered) {
      if (failRefresh) throw new Error('request timed out')
      state.sessions = [{ name: 'replacement', agent: 'claude', projectKey: 'project', dormant: false }]
      return { data: { ...configuration(), generation: 2, sessionId: 'replacement' } }
    }
    return base(method, path)
  })
  render(<OkrMainChat {...props()} swarmId="sw-team" />)
  fireEvent.click(await screen.findByRole('button', { name: 'swarm.sessionRecovery.action' }))
  await screen.findByText('swarm.sessionRecovery.refreshAfterRecovery')
  expect(screen.queryByText('swarm.sessionRecovery.failed')).toBeNull()
  failRefresh = false
  fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  await screen.findByText('native:claude:replacement')
  expect(state.api.mock.calls.filter(([method]) => method === 'POST')).toEqual([
    ['POST', '/agent/swarms/sw-team/recovery/run'],
  ])
})

it('retains an ambiguous send key through remount and uses the same Main', async () => {
  const original = state.api.getMockImplementation()!
  let failed = false
  state.api.mockImplementation(async (...args) => {
    if (String(args[1]).endsWith('/messages') && !failed) { failed = true; throw new Error('lost receipt') }
    return original(...args)
  })
  const first = render(<OkrMainChat {...props()} />)
  fireEvent.click(await screen.findByText('native:claude:original-provider'))
  await waitFor(() => expect(localStorage.getItem(draftKey + ':native-pending')).toBeTruthy())
  await act(async () => {})
  const sent = state.api.mock.calls.find(call => call[1].endsWith('/messages'))!
  first.unmount()
  render(<OkrMainChat {...props()} draft={{ ...emptyConfiguration(), objective: 'A different new draft' }} />)
  fireEvent.click(await screen.findByText('native:claude:original-provider'))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[1].endsWith('/messages'))).toHaveLength(2))
  expect(state.api.mock.calls.filter(call => call[1].endsWith('/messages'))[1]).toEqual(sent)
})

it('keeps referenced host history and removes global model controls', async () => {
  render(<OkrMainChat {...props()} reference={{ conversationId: 'original-main', branchId: 'original-branch', messageId: 'old-message' }} />)
  await screen.findByText('legacy:original-main:old-message:free:false')
  expect(screen.queryByText(/^native:/)).toBeNull()
})

it('transfers drafts without overwriting native input and retains legacy pending identity', () => {
  localStorage.setItem(draftKey, 'Unsent goal')
  transferMainDraft(draftKey, 'original-provider')
  expect(localStorage.getItem(sessionDraftKey('original-provider'))).toBe('Unsent goal')
  localStorage.setItem(sessionDraftKey('original-provider'), 'New native draft')
  transferMainDraft(draftKey, 'original-provider')
  expect(localStorage.getItem(sessionDraftKey('original-provider'))).toBe('New native draft')
  localStorage.setItem(draftKey + ':pending', JSON.stringify({ cid: 'original-main', text: 'Unsent goal', key: 'original-key' }))
  expect(nativeMainRequest(draftKey, 'original-main', 'Unsent goal').key).toBe('original-key')
  expect(nativeMainRequest(draftKey, 'other-main', 'Unsent goal').key).not.toBe('original-key')
})


it('model commands preserve an uncertain message key and its frozen context', async () => {
  const original = state.api.getMockImplementation()!
  let failed = false
  state.api.mockImplementation(async (...args) => {
    if (String(args[1]).endsWith('/messages') && args[2]?.text !== '/model' && !failed) { failed = true; throw new Error('lost receipt') }
    return original(...args)
  })
  const first = render(<OkrMainChat {...props()} />)
  fireEvent.click(await screen.findByText('native:claude:original-provider'))
  await waitFor(() => expect(localStorage.getItem(draftKey + ':native-pending')).toBeTruthy())
  await act(async () => {})
  const pending = localStorage.getItem(draftKey + ':native-pending')
  const sent = state.api.mock.calls.find(call => call[1].endsWith('/messages'))!
  fireEvent.click(screen.getByText('model command'))
  await waitFor(() => expect(state.api.mock.calls.some(call => call[2]?.text === '/model')).toBe(true))
  await act(async () => {})
  expect(localStorage.getItem(draftKey + ':native-pending')).toBe(pending)
  first.unmount()
  render(<OkrMainChat {...props()} draft={{ ...emptyConfiguration(), objective: 'Changed draft' }} />)
  fireEvent.click(await screen.findByText('native:claude:original-provider'))
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[2]?.text === 'Continue the original team')).toHaveLength(2))
  expect(state.api.mock.calls.filter(call => call[2]?.text === 'Continue the original team')[1]).toEqual(sent)
  expect(state.api.mock.calls.find(call => call[2]?.text === '/model')?.[2]).not.toHaveProperty('okrContext')
})

it('forwards the bound Main running turn even before the native transcript can report it', async () => {
  state.turnState = 'queued'
  const view = render(<OkrMainChat {...props()} />)
  await screen.findByText('no running turn')
  state.turnState = 'running'
  view.rerender(<OkrMainChat {...props()} />)
  expect(screen.getByText('current-turn:123')).toBeTruthy()
  state.threadFailed = true
  view.rerender(<OkrMainChat {...props()} />)
  expect(screen.getByText('no running turn')).toBeTruthy()
  state.threadFailed = false
  state.turnState = 'completed'
  view.rerender(<OkrMainChat {...props()} />)
  expect(screen.getByText('no running turn')).toBeTruthy()
})
