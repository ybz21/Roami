// @vitest-environment jsdom
import { App as AntApp } from 'antd'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '../../i18n'
import { LifecycleOperationView, SessionInitialTaskBanner, SessionLifecycleInbox } from './SessionLifecyclePanel'
import { lifecycleAction, type LifecycleOperation } from './session-lifecycle'
import { sendSessionPrompt } from './session-actions'

const state = vi.hoisted(() => ({ operations: [] as any[], native: [] as any[], preferences: { locale: 'en-US' } }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: true }) }))
vi.mock('./native-session-list', () => ({ useNativeSessionList: () => ({ value: state.native }) }))
vi.mock('./session-lifecycle', async importOriginal => ({ ...(await importOriginal<typeof import('./session-lifecycle')>()), lifecycleAction: vi.fn(), useSessionLifecycle: () => ({ value: state.operations, loaded: true }), blockingLifecycle: () => undefined, lifecycleEnded: (op: LifecycleOperation) => ['succeeded', 'cancelled'].includes(op.state) }))
vi.mock('../../preferences', () => ({ usePreferences: () => [state.preferences], savePreferences: vi.fn() }))
vi.mock('./session-actions', () => ({ sendSessionPrompt: vi.fn() }))
const op: LifecycleOperation = { operationId: 'operation', resourceId: 'session', requestKey: 'key', kind: 'create', intent: { name: 'My task', launch: { command: 'codex', agent: 'codex', task: 'Original request', preamble: '', taskHeading: '', setupHeading: '', fileBase: '/api/file', autoReview: false } }, state: 'queued', stage: 'workspace', revision: 7, cancelRequested: false, receipts: {}, acceptedAt: 100, updatedAt: 100 }
const handedOff: LifecycleOperation = {
  ...op, state: 'succeeded', stage: 'launch',
  intent: { ...op.intent, task: 'Session description', launch: { ...op.intent.launch!, agent: 'antigravity', task: '  Original request  ' } },
  receipts: { launch: { result: { handedOff: true } } },
}
const content = (value: LifecycleOperation) => <I18nProvider><AntApp><LifecycleOperationView op={value} /></AntApp></I18nProvider>
const agentNotRunning = { apiError: { code: 'LIFECYCLE_AGENT_NOT_RUNNING' } }
const agentNotRunningMessage = 'The CLI is no longer running in this terminal. Restart the CLI, then try sending again.'
beforeEach(() => { state.operations = []; state.native = []; state.preferences.locale = 'en-US'; localStorage.clear(); localStorage.setItem('ttmux-locale', 'en-US'); vi.mocked(lifecycleAction).mockReset(); vi.mocked(sendSessionPrompt).mockReset(); vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} }); vi.stubGlobal('matchMedia', () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} })) })
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it.each(['running', 'attention'] as const)('opens the exact review session during %s', state => {
  const onOpen = vi.fn()
  const pending = { ...op, state, stage: 'review', receipts: { 'review-endpoint-intent': { result: null, durationMs: 0, session: 'review-child' } } }
  render(<I18nProvider><AntApp><LifecycleOperationView op={pending} onOpen={onOpen} /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'Open review' }))
  expect(onOpen).toHaveBeenCalledWith('review-child')
})

it('opens the terminal for authorization and keeps unconfirmed startup fenced', () => {
  const onOpen = vi.fn()
  const auth: LifecycleOperation = {
    ...op, state: 'running', stage: 'launch',
    intent: { ...op.intent, launch: { ...op.intent.launch!, agent: 'antigravity' } },
    receipts: { 'launch-authorization-intent': { result: true, durationMs: 0 } },
  }
  const view = render(<I18nProvider><AntApp><LifecycleOperationView op={auth} onOpen={onOpen} /></AntApp></I18nProvider>)
  expect(screen.getByRole('status').textContent).toContain('Finish signing in')
  fireEvent.click(screen.getByRole('button', { name: 'Open terminal' }))
  expect(onOpen).toHaveBeenCalledWith('session')
  expect(screen.queryByRole('button', { name: 'Send follow-up' })).toBeNull()
  view.rerender(content({ ...auth, state: 'attention', errorCode: 'LIFECYCLE_RESULT_UNKNOWN' }))
  expect(screen.queryByRole('button', { name: 'Open terminal' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Retry this step' })).toBeNull()
})

it('confirms deletion of a creation that already got stuck cancelling', async () => {
  const failure = { ...op, state: 'attention' as const, cancelRequested: true, errorCode: 'LIFECYCLE_RESULT_UNKNOWN' }
  render(content(failure))
  expect(screen.queryByRole('button', { name: 'Retry this step' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Delete session' }))
  const dialog = await screen.findByRole('dialog', { name: 'Delete “My task”?' })
  expect(dialog.textContent).toContain('Changed or unverified workspaces will be kept')
  expect(lifecycleAction).not.toHaveBeenCalled()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete session' }))
  await waitFor(() => expect(lifecycleAction).toHaveBeenCalledWith(failure, 'cancel'))
})

it('offers the terminal while Antigravity waits for workspace trust', () => {
  const onOpen = vi.fn()
  const startup: LifecycleOperation = {
    ...op, state: 'running', stage: 'launch',
    intent: { ...op.intent, launch: { ...op.intent.launch!, agent: 'antigravity' } },
    receipts: { 'launch-authorization-intent': JSON.parse('"trust"') },
  }
  render(<I18nProvider><AntApp><LifecycleOperationView op={startup} onOpen={onOpen} /></AntApp></I18nProvider>)
  expect(screen.getByRole('status').textContent).toContain('workspace trust prompt')
  fireEvent.click(screen.getByRole('button', { name: 'Open terminal' }))
  expect(onOpen).toHaveBeenCalledWith('session')
})

it('saves drafts across navigation and never sends while preparing', async () => {
  const view = render(content(op))
  expect(document.querySelector('details')?.open).toBe(false)
  expect(document.querySelector('.ant-spin-spinning')).toBeTruthy()
  fireEvent.click(document.querySelector('.tt-lifecycle-wait-draft > summary')!)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Follow-up draft' } })
  expect(screen.queryByRole('button', { name: 'Send follow-up' })).toBeNull()
  expect(sendSessionPrompt).not.toHaveBeenCalled()
  view.unmount()
  const restored = render(content(op))
  fireEvent.click(document.querySelector('.tt-lifecycle-wait-draft > summary')!)
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Follow-up draft')
  restored.rerender(content({ ...op, state: 'succeeded' }))
  fireEvent.click(screen.getByRole('button', { name: 'Send follow-up' }))
  await waitFor(() => expect(sendSessionPrompt).toHaveBeenCalledWith('session', 'Follow-up draft', { requireApplication: true }))
  await waitFor(() => expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe(''))
})

it('sends a plain shell draft without requiring a foreground application', async () => {
  render(content({ ...op, state: 'succeeded', intent: { name: 'Shell' } }))
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'pwd' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send follow-up' }))
  await waitFor(() => expect(sendSessionPrompt).toHaveBeenCalledWith('session', 'pwd', undefined))
})

it('keeps the follow-up draft if the agent has exited', async () => {
  vi.mocked(sendSessionPrompt).mockRejectedValueOnce(agentNotRunning)
  render(content(handedOff))
  const draft = screen.getByRole('textbox') as HTMLTextAreaElement
  fireEvent.change(draft, { target: { value: 'Keep this follow-up' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send follow-up' }))
  await screen.findByText(agentNotRunningMessage)
  expect(draft.value).toBe('Keep this follow-up')
})

it('retries the original operation revision without reopening the session', async () => {
  const failure = { ...op, kind: 'close' as const, state: 'attention' as const, stage: 'remove', intent: { mode: 'discard' as const }, receipts: { stop: { result: true, durationMs: 2 } }, errorCode: 'LIFECYCLE_STEP_FAILED' }
  render(content(failure))
  expect(screen.getByRole('status').textContent).toContain('Session closed')
  fireEvent.click(screen.getByRole('button', { name: 'Retry this step' }))
  await waitFor(() => expect(lifecycleAction).toHaveBeenCalledWith(failure, 'retry'))
  expect(sendSessionPrompt).not.toHaveBeenCalled()
})

it.each([
  ['en-US', 'The CLI exited immediately on startup. Check the startup log and launch command, then retry.', 'Retry this step'],
  ['zh-CN', 'CLI 启动后立即退出。请查看启动日志和启动命令，再重试。', '重试当前步骤'],
])('shows the CLI startup failure and Retry in %s', async (locale, message, retry) => {
  state.preferences.locale = locale
  const failure: LifecycleOperation = {
    ...op, state: 'attention', stage: 'launch', errorCode: 'LIFECYCLE_CLI_START_FAILED', errorDetail: 'exit 2: bad flag',
  }
  render(content(failure))
  expect(screen.getByRole('alert').textContent).toBe(message)
  expect(screen.getByText('exit 2: bad flag').closest('details')?.open).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: retry }))
  await waitFor(() => expect(lifecycleAction).toHaveBeenCalledWith(failure, 'retry'))
})

it('offers branch retention rather than claiming a removed workspace can be kept', () => {
  render(content({ ...op, kind: 'close', state: 'attention', intent: { mode: 'discard' }, receipts: { stop: { result: true, durationMs: 2 }, remove: { result: true, durationMs: 2 } } }))
  expect(screen.queryByRole('button', { name: 'Keep workspace' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Keep branch' })).toBeTruthy()
})

it('keeps the original request visible when no agent was selected', () => {
  render(content({ ...op, state: 'attention', intent: { task: 'Saved without an agent' } }))
  expect(screen.getByText('Saved without an agent')).toBeTruthy()
})

it.each([true, { handedOff: false }])('hides the initial task banner for normal launch receipt %j', result => {
  state.operations = [{ ...handedOff, receipts: { launch: { result } } }]
  render(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  expect(screen.queryByRole('status')).toBeNull()
})

it.each(['antigravity', 'deferred-test'])('dismisses the %s handoff banner after sending the original task', async agent => {
  state.operations = [{ ...handedOff, intent: { ...handedOff.intent, launch: { ...handedOff.intent.launch!, agent } } }]
  render(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  const banner = screen.getByRole('status')
  expect(banner.textContent).toContain('CLI opened in terminal. Send the initial task once ready.')
  expect(within(banner).getByText('Original request')).toBeTruthy()
  fireEvent.click(within(banner).getByRole('button', { name: 'Send initial task' }))
  await screen.findByText('Initial task sent')
  expect(sendSessionPrompt).toHaveBeenCalledWith('session', 'Original request', { requireApplication: true })
  expect(screen.queryByRole('button', { name: 'Send initial task' })).toBeNull()
})

it('keeps the handoff task available after a failed send', async () => {
  state.operations = [handedOff]
  vi.mocked(sendSessionPrompt).mockRejectedValueOnce(new Error('send failed'))
  render(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'Send initial task' }))
  await screen.findByText('Could not send. Try again.')
  expect(screen.getByRole('button', { name: 'Send initial task' })).toBeTruthy()
  expect(screen.getByText('Original request')).toBeTruthy()
})

it.each([
  ['en-US', 'Send initial task', agentNotRunningMessage],
  ['zh-CN', '发送初始任务', '终端里的 CLI 已不在运行。请先重新启动 CLI，再重新发送。'],
])('keeps the banner and explains that the CLI has exited in %s', async (locale, label, message) => {
  state.preferences.locale = locale
  state.operations = [handedOff]
  vi.mocked(sendSessionPrompt).mockRejectedValueOnce(agentNotRunning)
  render(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: label }))
  await screen.findByText(message)
  expect(screen.getByRole('button', { name: label })).toBeTruthy()
  expect(screen.getByText('Original request')).toBeTruthy()
})

it('shares dismissal across mounts and remembers it for the same operation', () => {
  state.operations = [handedOff]
  const banner = <I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>
  const first = render(banner)
  const second = render(banner)
  fireEvent.click(within(first.container).getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('button', { name: 'Send initial task' })).toBeNull()
  first.unmount()
  second.unmount()
  const remounted = render(banner)
  expect(screen.queryByRole('button', { name: 'Send initial task' })).toBeNull()
  state.operations = [{ ...handedOff, operationId: 'next' }]
  remounted.rerender(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  expect(screen.getByRole('button', { name: 'Send initial task' })).toBeTruthy()
})

it('opens the editor with the original task and sends the edited draft', async () => {
  state.operations = [handedOff]
  render(<I18nProvider><AntApp><SessionInitialTaskBanner name="session" /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
  const draft = screen.getByRole('textbox', { name: 'Follow-up draft' }) as HTMLTextAreaElement
  expect(draft.value).toBe('Original request')
  expect(screen.queryByRole('button', { name: 'Send initial task' })).toBeNull()
  expect(sendSessionPrompt).not.toHaveBeenCalled()
  fireEvent.change(draft, { target: { value: 'Edited request' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send follow-up' }))
  await waitFor(() => expect(screen.queryByRole('textbox')).toBeNull())
  expect(sendSessionPrompt).toHaveBeenCalledWith('session', 'Edited request', { requireApplication: true })
})

it('resends a completed CLI session’s original task from its lifecycle details', async () => {
  const onOpen = vi.fn()
  state.operations = [{ ...op, state: 'succeeded', receipts: { launch: { result: true } } }]
  render(<I18nProvider><AntApp><SessionLifecycleInbox onOpen={onOpen} /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: 'Background work' }))
  fireEvent.click(screen.getByText('Recent sessions'))
  fireEvent.click(screen.getByRole('button', { name: 'My task' }))
  const summary = screen.getByText('Original request', { selector: 'summary' })
  fireEvent.click(summary)
  fireEvent.click(within(summary.parentElement!).getByRole('button', { name: 'Resend initial task' }))
  await waitFor(() => expect(onOpen).toHaveBeenCalledWith('session'))
  expect(sendSessionPrompt).toHaveBeenCalledWith('session', 'Original request', { requireApplication: true })
  await screen.findByText('Initial task sent')
})

it('keeps the original task available to resend when the agent has exited', async () => {
  vi.mocked(sendSessionPrompt).mockRejectedValueOnce(agentNotRunning)
  render(content(handedOff))
  fireEvent.click(screen.getByText('Original request', { selector: 'summary' }))
  fireEvent.click(screen.getByRole('button', { name: 'Resend initial task' }))
  await screen.findByText(agentNotRunningMessage)
  expect(screen.getByRole('button', { name: 'Resend initial task' })).toBeTruthy()
  expect(screen.getByText('Original request', { selector: 'p' })).toBeTruthy()
})

it('rearms phone Back after returning from an operation to the list', async () => {
  const { handlePop, stackSize, resetStack } = await import('../shell/useBackDismiss')
  resetStack(); state.operations = [op]
  render(<I18nProvider><AntApp><SessionLifecycleInbox onOpen={() => {}} /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: /Background work/ }))
  fireEvent.click(screen.getByRole('button', { name: /My task/ }))
  expect(stackSize()).toBe(1)
  await act(async () => { handlePop() })
  expect(screen.getByRole('button', { name: /My task/ })).toBeTruthy()
  expect(stackSize()).toBe(1)
  await act(async () => { handlePop() })
  expect(stackSize()).toBe(0)
  expect(document.querySelector('.tt-mobile-subpage-head')).toBeNull()
})

it('keeps simultaneous pending and inspector drafts synchronized without duplicate field IDs', () => {
 render(<I18nProvider><AntApp><LifecycleOperationView op={op} /><LifecycleOperationView op={op} /></AntApp></I18nProvider>)
 screen.getAllByText('Follow-up draft').forEach(el => { if (el.tagName === 'SUMMARY') fireEvent.click(el) })
 const fields = screen.getAllByRole('textbox') as HTMLTextAreaElement[]
 expect(fields[0].id).not.toBe(fields[1].id)
 fireEvent.change(fields[0], { target: { value: 'Shared draft' } })
 expect(fields[1].value).toBe('Shared draft')
 fireEvent.change(fields[1], { target: { value: 'Updated from inspector' } })
 expect(fields[0].value).toBe('Updated from inspector')
})


it('hides completed history while keeping unresolved operations and native closures', () => {
  state.operations = [
    { ...op, operationId: 'done', state: 'succeeded', intent: { name: 'Already cleaned' } },
    { ...op, operationId: 'cancelled', state: 'cancelled', intent: { name: 'Already cancelled' } },
    { ...op, operationId: 'closing', kind: 'close', state: 'running', intent: { name: 'Closing CLI' } },
    { ...op, state: 'attention', intent: { name: 'Needs recovery' } },
  ]
  state.native = [
    { nativeSessionId: 'closed', title: 'Closed native', lifecycle: 'closed', closureError: 'old error' },
    { nativeSessionId: 'closing', title: 'Closing native', lifecycle: 'closing' },
  ]
  render(<I18nProvider><AntApp><SessionLifecycleInbox onOpen={() => {}} /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: /Background work/ }))
  expect(screen.queryByText('Already cleaned')).toBeNull()
  expect(screen.queryByText('Already cancelled')).toBeNull()
  expect(screen.queryByText('Closed native')).toBeNull()
  expect(screen.queryByText('Closing CLI')).toBeNull()
  expect(screen.getByRole('button', { name: /Needs recovery/ })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Closing native/ })).toBeNull()
})

it('keeps the selected detail and draft when the operation completes', () => {
  state.operations = [op]
  const content = <I18nProvider><AntApp><SessionLifecycleInbox onOpen={() => {}} /></AntApp></I18nProvider>
  const view = render(content)
  fireEvent.click(screen.getByRole('button', { name: /Background work/ }))
  fireEvent.click(screen.getByRole('button', { name: /My task/ }))
  fireEvent.click(document.querySelector('.tt-lifecycle-wait-draft > summary')!)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Keep this follow-up' } })
  state.operations = [{ ...op, state: 'succeeded' }]
  view.rerender(<I18nProvider><AntApp><SessionLifecycleInbox onOpen={() => {}} /></AntApp></I18nProvider>)
  expect(screen.getByRole('status').textContent).toContain('Ready')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Keep this follow-up')
  expect(screen.getByRole('button', { name: 'Send follow-up' })).toBeTruthy()
})

it('shows an empty pending inbox without deleting completed history', () => {
  state.operations = [{ ...op, state: 'succeeded' }]
  render(<I18nProvider><AntApp><SessionLifecycleInbox onOpen={() => {}} /></AntApp></I18nProvider>)
  fireEvent.click(screen.getByRole('button', { name: /Background work/ }))
  expect(screen.getByText('No pending operations')).toBeTruthy()
  expect(state.operations).toHaveLength(1)
})

it('offers Remove record for a failed close operation in attention', async () => {
  const failedClose: LifecycleOperation = { ...op, kind: 'close', state: 'attention', stage: 'inspect', errorCode: 'LIFECYCLE_IDENTITY_CHANGED' }
  render(content(failedClose))
  fireEvent.click(screen.getByRole('button', { name: 'Remove record' }))
  await waitFor(() => expect(lifecycleAction).toHaveBeenCalledWith(failedClose, 'dismiss'))
})

it('offers the verified local snapshot with an explicit action and keeps Git output in the log', async () => {
  const failure: LifecycleOperation = {
    ...op, state: 'attention', intent: { ...op.intent, worktree: true },
    errorCode: 'LIFECYCLE_WORKSPACE_FETCH_FAILED', errorDetail: 'fatal: Could not resolve host: example.invalid',
    receipts: { 'workspace-failure': {
      remote: { phase: 'ls-remote', kind: 'dns' },
      localBase: { baseRef: 'refs/remotes/origin/main', startOid: '0123456789abcdef' },
    } },
  }
  const view = render(content(failure))
  expect(screen.getByRole('alert').textContent).toContain('Reading the remote default branch failed.')
  expect(screen.getByRole('alert').textContent).toContain('Check DNS on the node')
  expect(screen.getByText(/Local snapshot refs\/remotes\/origin\/main \(0123456789ab\)/)).toBeTruthy()
  const stderr = screen.getByText(failure.errorDetail!)
  expect(stderr.closest('details')?.open).toBe(false)
  expect(lifecycleAction).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Continue with local snapshot' }))
  await waitFor(() => expect(lifecycleAction).toHaveBeenCalledWith(failure, 'continue-with-local-base'))

  view.rerender(content({ ...failure, receipts: { 'workspace-failure': { remote: { phase: 'fetch', kind: 'auth' } } } }))
  expect(screen.queryByRole('button', { name: 'Continue with local snapshot' })).toBeNull()
  expect(screen.getByRole('alert').textContent).toContain('Fetching the remote branch failed.')
  expect(screen.getByText('No local snapshot is available.')).toBeTruthy()

  view.rerender(content({ ...failure, state: 'succeeded', errorCode: undefined, receipts: {
    workspace: { durationMs: 10, result: { baseRef: 'refs/remotes/origin/main', startOid: '0123456789abcdef', staleRemote: true } },
  } }))
  expect(screen.getByText(/The remote was not synced/)).toBeTruthy()
})

it('shows localized model setup guidance when a native agent session fails creation', () => {
  const nativeFailure: LifecycleOperation = {
    ...op,
    resourceId: 'roami:20261216T125645123Z-a1b2c3d4e5f6',
    state: 'attention',
    stage: 'session',
    errorCode: 'MODEL_NOT_CONFIGURED',
    intent: { name: 'Roami task', dir: '/repo', launch: { agent: 'native', command: '', task: 'Inspect', preamble: '', taskHeading: '', setupHeading: '', fileBase: '/api/file', autoReview: false } },
  }
  render(content(nativeFailure))
  expect(screen.getByRole('alert').textContent).toContain('model')
  expect(screen.getByRole('button', { name: 'Retry this step' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Delete session' })).toBeTruthy()
})
