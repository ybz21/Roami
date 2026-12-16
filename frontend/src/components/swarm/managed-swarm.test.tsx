// @vitest-environment jsdom
import { WorkspaceStateProvider } from '../../view-state'
import { WorkspaceStateStore } from '../../workspace-state'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { useState, type ReactNode } from 'react'
import ManagedSwarm from './ManagedSwarm'
import type { SwarmSnapshot } from './swarm-protocol'

const test = vi.hoisted(() => ({ sessions: [{ name: "real-session", agent: "codex", dormant: false }] as { name: string; agent: string; dormant: boolean; projectKey?: string }[], mainTurns: null as { state: string }[] | null, nativeSessions: [] as { taskId: string; revision: number; lifecycle: string }[], phone: false, api: vi.fn(), refresh: vi.fn(), openTask: vi.fn(), error: vi.fn(), confirm: vi.fn(), snapshot: vi.fn(), data: null as SwarmSnapshot | null }))
vi.mock('../chat/CodexChat', () => ({ default: ({ name, onSend }: { name: string; onSend: (text: string) => Promise<void> }) => {
  const key = 'roami.session.draft::' + name, [value, edit] = useState(() => localStorage.getItem(key) || '')
  return <><textarea value={value} onChange={event => { edit(event.target.value); localStorage.setItem(key, event.target.value) }} /><button onClick={() => { void onSend(value) }}>common.send</button></>
} }))
vi.mock('../../session-overview', () => ({ useSessionOverview: () => ({ value: test.sessions, failed: false }) }))
vi.mock('../agent/chat/useAgentThread', () => ({ useAgentThread: (cid: string) => ({ view: cid && test.mainTurns ? { turns: test.mainTurns, messages: [] } : null, refresh: test.refresh }) }))
vi.mock('./useSwarmPrivateMessages', () => ({
  useSwarmPrivateMessages: () => ({ supported: true, records: [], refresh: vi.fn() }),
}))
vi.mock('../agent/workspace/useAgentData', () => ({ useAgentData: () => ({ value: test.nativeSessions, failed: false, refresh: test.refresh }) }))
vi.mock('../../api', () => ({ api: (...args: unknown[]) => test.api(...args) }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: test.phone }) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => ({ 'swarm.conversation.main': 'Main', 'swarm.chat.mainAuthor': 'Roami Main' })[key] || key, locale: 'en-US' }) }))
vi.mock('./useSwarmSnapshot', () => ({ useSwarmSnapshot: test.snapshot }))
vi.mock('../cluster/node-url', () => ({ nodeApi: (path: string) => path, currentNodeId: () => null, useCurrentNodeId: () => null }))
vi.mock('../agent/workspace/agent-page-route', () => ({ openAgentPage: (...args: unknown[]) => test.openTask(...args) }))
vi.mock('../markdown/Markdown', () => ({ default: ({ children }: { children: ReactNode }) => <div>{children}</div> }))
vi.mock('../MobileSubPage', () => ({ default: ({ children, onBack }: { children: ReactNode; onBack: () => void }) => <div role="dialog"><button type="button" aria-label="test.back" onClick={onBack}>Back</button>{children}</div> }))
vi.mock('antd', () => ({ Dropdown: ({ children }: { children: ReactNode }) => <>{children}</>,
  Checkbox: ({ children }: { children: ReactNode }) => <label><input type="checkbox" />{children}</label>,
  Tooltip: ({ children }: { children: ReactNode }) => <>{children}</>,
  App: { useApp: () => ({ message: { error: test.error }, modal: { confirm: (...args: unknown[]) => test.confirm(...args) } }) },
  Spin: () => <span>loading</span>,
  Switch: ({ checked, disabled, loading, onChange, 'aria-label': ariaLabel }: { checked?: boolean; disabled?: boolean; loading?: boolean; onChange?: (checked: boolean) => void; 'aria-label'?: string }) => (
    <button type="button" role="switch" aria-checked={Boolean(checked)} aria-label={ariaLabel} disabled={disabled || loading} onClick={() => onChange?.(!checked)}>{ariaLabel}</button>
  ),
  Button: ({ children, onClick, disabled, loading }: { children: ReactNode; onClick?: () => void; disabled?: boolean; loading?: boolean }) => <button disabled={disabled || loading} onClick={onClick}>{children}</button>,
  Input: Object.assign((props: React.InputHTMLAttributes<HTMLInputElement>) => <input {...props} />, { TextArea: (props: React.TextareaHTMLAttributes<HTMLTextAreaElement>) => <textarea {...props} /> }),
  Select: ({ value, onChange, options, ...props }: { value: string; onChange: (value: string) => void; options: { value: string; label: string }[]; 'aria-label'?: string }) => <select aria-label={props['aria-label'] || "recipient"} value={value} onChange={event => onChange(event.target.value)}>{options.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}</select>,
}))
function openTeamSettings() {
  fireEvent.click(screen.getByRole('button', { name: 'swarm.settings.title' }))
}
function openTeamAction(name: string) {
  openTeamSettings()
  fireEvent.click(screen.getByText('common.more', { selector: 'summary' }))
  fireEvent.click(screen.getByRole('button', { name }))
}
function confirmAction() {
  const config = test.confirm.mock.lastCall?.[0] as { onOk: () => Promise<void> }
  expect(config).toBeTruthy()
  void config.onOk()
}
function openMemberSettings(id: string) {
  const trigger = [...document.querySelectorAll<HTMLButtonElement>('[data-member-settings]')].find(button => button.dataset.memberSettings === id)
  expect(trigger).toBeTruthy()
  fireEvent.click(trigger!)
}
function chooseConversation(id: string) {
  if (test.phone && !screen.queryByRole('navigation', { name: 'swarm.conversation.list' })) {
    const back = screen.queryByRole('button', { name: 'test.back' })
    if (back) fireEvent.click(back)
    fireEvent.click(screen.getByRole('button', { name: 'swarm.conversation.list' }))
  }
  const name = id === 'main' ? 'Main' : id === 'group' ? 'swarm.managed.tab.chat' : test.data?.members?.find(member => member.id === id)?.name || test.data?.work.find(work => work.id === id)?.member_name || id
  fireEvent.click(within(screen.getByRole('navigation', { name: 'swarm.conversation.list' })).getByRole('button', { name }))
}
function showWorkspace() {
  const toggle = screen.queryByRole('button', { name: 'swarm.workspace.open' })
  if (toggle && toggle.getAttribute('aria-expanded') !== 'true') fireEvent.click(toggle)
  const tab = screen.getByRole('button', { name: 'swarm.drawer.tasksAndOutputs' })
  if (tab.getAttribute('aria-pressed') !== 'true') fireEvent.click(tab)
}
function showTasks() {
  const toggle = screen.queryByRole('button', { name: 'swarm.workspace.open' })
  if (toggle && toggle.getAttribute('aria-expanded') !== 'true') fireEvent.click(toggle)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.drawer.tasksAndOutputs' }))
  fireEvent.click(screen.getByRole('button', { name: 'agent.task.filter.all' }))
}
function snapshot(): SwarmSnapshot {
  return { id: 'sw-one', name: 'Team', goal: 'Goal', mainConversationId: 'main', revision: 2, sequence: 10, paused: false, archived: false, state: 'review', target: {}, posts: [{ id: 1, author: 'frontend', text: 'Task update', taskId: 'task', createdMs: 1 }], mainMessages: [{ id: 'reply', role: 'assistant', text: 'Main response', createdMs: 10 }], work: [{ id: 'work', member_name: 'frontend', executor: 'codex', title: 'Build page', goal: 'Full instructions', acceptance: 'Verify results', integration: 0, task_id: 'task', revision: 1, state: 'waiting_user', dispatch_error: null, dependencies: [], attempt: { runId: 'run', state: 'verifying', summary: 'Reported outcome' } }] }
}
beforeEach(() => { vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} }); test.sessions = [{ name: "real-session", agent: "codex", dormant: false }]; test.mainTurns = null; test.nativeSessions = []; localStorage.clear(); test.phone = false; test.data = snapshot(); test.api.mockReset().mockResolvedValue({ data: {} }); test.refresh.mockReset().mockResolvedValue(undefined); test.error.mockReset(); test.openTask.mockReset(); test.confirm.mockReset(); test.snapshot.mockReset().mockImplementation(() => ({ data: test.data, error: false, refresh: test.refresh })) })
afterEach(cleanup)
it('embeds the same managed workspace without an extra page return action and opens live studio drawer on desktop', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('button', { name: 'common.back' })).toBeNull()
  expect(screen.queryAllByRole('combobox')).toHaveLength(0)
  expect(within(screen.getByRole('navigation', { name: 'swarm.conversation.list' })).getByRole('button', { name: 'swarm.managed.tab.chat' }).getAttribute('aria-pressed')).toBe('true')
  expect(document.querySelector('.swarm-collaboration-pane')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'swarm.workspace.open' }).getAttribute('aria-expanded')).toBe('true')
})
it('keeps Main discussion separate from undispatched members with no task identity', () => {
  test.data = { ...test.data!, posts: [{ id: 1, author: 'human', text: 'Discuss with Main', taskId: null, createdMs: 5 }], work: test.data!.work.map(item => ({ ...item, task_id: null, revision: null, attempt: null })) }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  const log = within(screen.getByRole('log'))
  expect(log.getByText('Discuss with Main')).toBeTruthy()
  expect(log.queryByRole('button', { name: 'swarm.managed.replyMember' })).toBeNull()
})
it('shows a failed group delivery and opens the same Main without retrying', () => {
  test.data = { ...test.data!, posts: [{ id: 2, author: 'human', text: 'Check this result', createdMs: 5, deliveryState: 'accepted', mainTurn: { id: 'shared-turn', conversationId: 'main', state: 'failed' } }] }
  const renderMain = vi.fn((cid: string) => <div>{'original ' + cid}</div>)
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} renderMain={renderMain} />)
  chooseConversation('group')
  expect(screen.getByRole('alert').textContent).toContain('swarm.chat.mainReplyFailed')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Keep my draft' } })
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.viewMain' }))
  expect(renderMain.mock.lastCall?.[0]).toBe('main')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('main')
  chooseConversation('group')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Keep my draft')
  expect(test.api).not.toHaveBeenCalled()
})
it('does not broadcast private or foreign Main failures to the group', () => {
  test.data = { ...test.data!, mainState: 'failed', posts: [{ id: 2, author: 'human', text: 'A different Main', createdMs: 5, mainTurn: { id: 'foreign-turn', conversationId: 'foreign-main', state: 'failed' } }] }
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('button', { name: 'swarm.chat.viewMain' })).toBeNull()
})
it('renders the bridged Main reply once with its group quote', () => {
  test.data = { ...test.data!, posts: [
    { id: 2, author: 'human', text: 'Which checks passed?', createdMs: 5 },
    { id: 3, author: 'main', authorKind: 'main', kind: 'reply', replyTo: 2, text: 'The browser checks passed.', createdMs: 10 },
  ], mainMessages: [{ id: 'reply', role: 'assistant', text: 'The browser checks passed.', createdMs: 10 }] }
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  const log = within(screen.getByRole('log'))
  expect(log.getAllByText('The browser checks passed.')).toHaveLength(1)
  const reply = log.getByText('The browser checks passed.').closest('article')!
  expect(within(reply).getByRole('button', { name: 'Roami Main' })).toBeTruthy()
  expect(reply.querySelector('blockquote')?.textContent).toContain('Which checks passed?')
})
it('runs recovery from the failed delivery once and refreshes without sending another message', async () => {
  test.data = { ...test.data!, posts: [{ id: 2, author: 'human', text: 'Check the result', createdMs: 5, mainTurn: { id: 'shared-turn', conversationId: 'main', state: 'failed' } }] }
  let resolve!: (result: { data: { status: string } }) => void
  test.api.mockReturnValueOnce(new Promise(done => { resolve = done }))
  const view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  const recovery = screen.getByRole<HTMLButtonElement>('button', { name: 'swarm.sessionRecovery.action' })
  fireEvent.click(recovery)
  expect(recovery.disabled).toBe(true)
  expect(recovery.getAttribute('aria-busy')).toBe('true')
  expect(recovery.textContent).toBe('swarm.sessionRecovery.working')
  fireEvent.click(recovery)
  expect(test.api.mock.calls).toEqual([['POST', '/agent/swarms/sw-one/recovery/run']])
  resolve({ data: { status: 'ok' } })
  await waitFor(() => expect(recovery.disabled).toBe(false))
  expect(test.refresh).toHaveBeenCalled()
  expect(screen.getByText('swarm.pulse.recoveryOk')).toBeTruthy()
  test.data = { ...test.data!, archived: true }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('button', { name: 'swarm.sessionRecovery.action' })).toBeNull()
  expect(screen.getByRole('button', { name: 'swarm.chat.viewMain' })).toBeTruthy()
})
it('keeps a reported task in review and opens the original task outputs', () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  showTasks()
  fireEvent.click(screen.getByRole('button', { name: /Build page/ }))
  expect(screen.getAllByText('swarm.managed.state.waiting_user').length).toBeGreaterThan(0)
  const detail = document.querySelector('.swarm-work-detail') as HTMLElement
  expect(detail.querySelectorAll('details').length).toBeGreaterThan(0)
  expect(within(detail).getByText('Reported outcome').closest('details')?.open).toBe(false)
  fireEvent.click(within(detail).getByRole('button', { name: 'swarm.managed.openTask' }))
  expect(test.openTask).toHaveBeenCalledWith('tasks', 'task')
  expect(test.api).not.toHaveBeenCalled()
})

it('preserves draft across mobile tabs and Enter never submits a message', () => {
  test.phone = true
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: 'Keep this draft' } }); fireEvent.keyDown(input, { key: 'Enter' })
  showTasks()
  chooseConversation('group')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Keep this draft')
  expect(test.api).not.toHaveBeenCalled()
})
it('retries unconfirmed member steering with its original key and revision', async () => {
  test.api.mockRejectedValueOnce(new Error('unknown'))
  const view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('work')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Change the page' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.error).toHaveBeenCalled())
  const first = test.api.mock.calls[0][2]
  test.data = { ...test.data!, work: test.data!.work.map(item => ({ ...item, revision: 2 })) }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledTimes(2))
  expect(test.api.mock.calls[1][2]).toEqual(first)
  expect(first).toMatchObject({ workId: 'work', taskRevision: 1, text: 'Change the page' })
})
it('does not offer an action that can mark a task verified', () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByText('swarm.memberMarkedDone')).toBeNull()
  expect(screen.queryByRole('button', { name: /verify|done/i })).toBeNull()
})
it('does not silently redirect a member message containing a Main mention', async () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('work')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@leader Keep the goal' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.error).toHaveBeenCalledWith('swarm.conversation.recipientConflict'))
  expect(test.api).not.toHaveBeenCalled()
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('work')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('@leader Keep the goal')
})

it('offers leader mention completion and preserves a failed memory edit', async () => {
  test.data = { ...test.data!, teamMemory: { available: true, content: 'Existing decision', sha256: 'a'.repeat(64), source: '.roami/team/memory/team.md' } }
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@lea' } })
  fireEvent.click(screen.getByRole('button', { name: '@leader' }))
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('@leader ')
  openTeamAction('swarm.managed.memory')
  await waitFor(() => expect(screen.getByRole('textbox', { name: 'swarm.managed.memory' })).toBeTruthy())
  fireEvent.change(screen.getByRole('textbox', { name: 'swarm.managed.memory' }), { target: { value: 'Decision with source' } })
  test.api.mockRejectedValueOnce(new Error('conflict'))
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.memorySave' }))
  await waitFor(() => expect(test.error).toHaveBeenCalledWith('swarm.managed.memoryFailed'))
  expect(test.api.mock.calls[0]).toEqual(['PUT', '/agent/swarms/sw-one/memory', { content: 'Decision with source', expectedSha256: 'a'.repeat(64) }])
  expect((screen.getByRole('textbox', { name: 'swarm.managed.memory' }) as HTMLTextAreaElement).value).toBe('Decision with source')
})
it('opens mobile team memory as a secondary page and keeps reports collapsed', async () => {
  test.phone = true
  test.data = { ...test.data!, teamMemory: { available: true, content: '', sha256: 'a'.repeat(64), source: 'swarm:sw-one/memory' } }
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  showTasks()
  fireEvent.click(screen.getByRole('button', { name: /Build page/ }))
  const report = within(document.querySelector('.swarm-work-detail') as HTMLElement).getByText('swarm.managed.report').closest('details')
  expect(report?.open).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'test.back' }))
  fireEvent.click(screen.getByRole('button', { name: 'test.back' }))
  openTeamAction('swarm.managed.memory')
  await waitFor(() => expect(screen.getByRole('dialog').querySelector('.swarm-memory')).toBeTruthy())
})
it('requires a stored receipt and confirmed target before explicit external acceptance', async () => {
  test.data = { ...test.data!, work: test.data!.work.map(item => ({ ...item, deliverables: [{ kind: 'external_action', description: 'Confirm publication' }], evidence: { artifacts: [{ id: 'receipt', name: 'Publication receipt', mimeType: 'image/png', sizeBytes: 10, sha256: 'a'.repeat(64), downloadUrl: '/api/agent/artifacts/receipt/content' }], verification: { kind: 'declared_deliverables', state: 'awaiting_acceptance', externalAction: 'unconfirmed' } } })) }
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  showTasks()
  fireEvent.click(screen.getByRole('button', { name: /Build page/ }))
  const accept = screen.getByRole('button', { name: 'agent.task.accept' }) as HTMLButtonElement
  expect(accept.disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('swarm.managed.externalTarget'), { target: { value: 'https://example.test/published' } })
  expect(accept.disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('swarm.managed.receipt'), { target: { value: 'receipt' } })
  fireEvent.click(accept)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/tasks/task/verify', { accepted: true, revision: 1, runId: 'run', evidence: { artifactId: 'receipt', target: 'https://example.test/published', state: 'confirmed' } }))
})
it('keeps a reopened memory draft tied to its original version until explicit merge', async () => {
  test.data = { ...test.data!, teamMemory: { available: true, content: 'Original decision', sha256: 'a'.repeat(64), source: '.roami/team/memory/team.md' } }
  const view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamAction('swarm.managed.memory')
  await waitFor(() => expect(screen.getByRole('textbox', { name: 'swarm.managed.memory' })).toBeTruthy())
  fireEvent.change(screen.getByRole('textbox', { name: 'swarm.managed.memory' }), { target: { value: 'My revised decision' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.close' }))
  test.data = { ...test.data!, teamMemory: { available: true, content: 'New remote decision', sha256: 'b'.repeat(64), source: '.roami/team/memory/team.md' } }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamAction('swarm.managed.memory')
  await waitFor(() => expect(screen.getByRole('textbox', { name: 'swarm.managed.memory' })).toBeTruthy())
  expect((screen.getByRole('textbox', { name: 'swarm.managed.memory' }) as HTMLTextAreaElement).value).toBe('My revised decision')
  expect((screen.getByRole('button', { name: 'swarm.managed.memorySave' }) as HTMLButtonElement).disabled).toBe(true)
  expect(screen.getByText('New remote decision')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.memoryMerged' }))
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.memorySave' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('PUT', '/agent/swarms/sw-one/memory', { content: 'My revised decision', expectedSha256: 'b'.repeat(64) }))
})
it('hydrates memory after its source recovers without seeding an empty draft', async () => {
  test.data = { ...test.data!, teamMemory: { available: false, source: '.roami/team/memory/team.md' } }
  const view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamAction('swarm.managed.memory')
  await waitFor(() => expect(screen.getByText('swarm.managed.memoryUnavailable')).toBeTruthy())
  test.data = { ...test.data!, teamMemory: { available: true, content: 'Recovered source', sha256: 'a'.repeat(64), source: '.roami/team/memory/team.md' } }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect((screen.getByRole('textbox', { name: 'swarm.managed.memory' }) as HTMLTextAreaElement).value).toBe('Recovered source')
})
it('opens live 3D studio drawer by default on desktop with studio, feed, tasks/outputs, and schedule tabs', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('region', { name: 'swarm.relations.title' })).toBeNull()
  expect(document.querySelector('.conversation-composer')).toBeTruthy()
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('group')
  expect(document.querySelector('.swarm-collaboration-pane')).toBeTruthy()
  expect(document.querySelector('.swarm-conversation-workspace')?.getAttribute('data-scene')).toBe('true')
  const workspace = within(screen.getByRole('navigation', { name: 'swarm.managed.workspace' }))
  expect(workspace.getAllByRole('button').map(button => button.textContent)).toEqual([
    'swarm.studio.title', 'swarm.feed.title', 'swarm.drawer.tasksAndOutputs', 'swarm.schedule.title',
  ])
  chooseConversation('main')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('main')
  expect(screen.getByRole('textbox')).toBeTruthy()
  expect(test.api).not.toHaveBeenCalled()
})

it('collapses and reopens the right drawer without unmounting chat or focusing its input', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: 'Keep this Main draft' } })
  expect(document.querySelector('.swarm-conversation-workspace')?.getAttribute('data-scene')).toBe('true')
  expect(screen.getByRole('navigation', { name: 'swarm.managed.workspace' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'workspace.collapsePanel' }))
  expect(screen.queryByRole('navigation', { name: 'swarm.managed.workspace' })).toBeNull()
  expect(screen.getByRole('textbox')).toBe(input)
  expect((input as HTMLTextAreaElement).value).toBe('Keep this Main draft')
  expect(document.activeElement).not.toBe(input)
  expect(document.querySelector('.swarm-conversation-workspace')?.getAttribute('data-scene')).toBe('false')
  showWorkspace()
  expect(document.querySelector('.swarm-conversation-workspace')?.getAttribute('data-scene')).toBe('true')
  expect(test.api).not.toHaveBeenCalled()
})

it.each([false, true])('keeps chat mounted when schedule data is unavailable (phone: %s)', phone => {
  test.phone = phone
  test.snapshot.mockImplementation(() => ({
    data: test.data, error: false, refresh: test.refresh, pulseFailed: true, refreshPulse: test.refresh,
  }))
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const draft = screen.getByRole<HTMLTextAreaElement>('textbox')
  fireEvent.change(draft, { target: { value: 'Keep the group draft' } })
  showWorkspace()
  const tabs = within(screen.getByRole('navigation', { name: 'swarm.managed.workspace' }))
  fireEvent.click(tabs.getByRole('button', { name: 'swarm.schedule.title' }))
  expect(test.snapshot).toHaveBeenCalledWith('sw-one', true)
  expect(screen.getByText('swarm.schedule.unavailable')).toBeTruthy()
  fireEvent.click(tabs.getByRole('button', { name: 'swarm.drawer.tasksAndOutputs' }))
  expect(screen.queryByText('swarm.schedule.unavailable')).toBeNull()
  expect(screen.getByRole('textbox')).toBe(draft)
  expect(draft.value).toBe('Keep the group draft')
})

it('opens the live 3D studio tab by default on desktop', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('group')
  expect(screen.getByRole('button', { name: 'swarm.studio.title' }).getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByRole('region', { name: 'swarm.studio.title' })).toBeTruthy()
})

it('lists real task state in the right workbench without replacing the conversation', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const chat = screen.getByRole('textbox')
  fireEvent.change(chat, { target: { value: 'Main draft' } })
  showTasks()
  const list = screen.getByRole('list', { name: 'swarm.drawer.tasksAndOutputs' })
  expect(within(list).getByRole('button', { name: /Build page/ }).textContent).toContain('swarm.managed.state.waiting_user')
  expect(list.closest('aside')?.className).toBe('swarm-collaboration-pane')
  expect(document.querySelector('.swarm-board-columns')).toBeNull()
  expect(document.querySelector('.swarm-managed > .tt-pagehead')).toBeNull()
  expect(screen.getByRole('textbox')).toBe(chat)
  expect((chat as HTMLTextAreaElement).value).toBe('Main draft')
  fireEvent.click(within(list).getByRole('button', { name: /Build page/ }))
  expect(screen.getByRole('textbox')).toBe(chat)
  expect(document.querySelector('.swarm-work-detail')?.closest('aside')).toBeTruthy()
  expect(test.api).not.toHaveBeenCalled()
})

it('opens an assigned member through its existing task page without sending or launching', () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.relations.openWork' }))
  expect(test.openTask).toHaveBeenCalledWith('tasks', 'task')
  expect(test.api).not.toHaveBeenCalled()
})
it.each(['directory', 'author'])('selects a member via %s while keeping the Main draft private', async source => {
  test.data!.work[0].attempt!.sessionId = 'real-session'
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('main')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@leader Keep this Main draft' } })
  if (source === 'directory') chooseConversation('work')
  else { chooseConversation('group'); fireEvent.click(within(screen.getByRole('log')).getAllByRole('button', { name: 'frontend' })[0]) }
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('work')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Member instruction' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledOnce())
  expect(test.api.mock.calls[0][2]).toMatchObject({ workId: 'work', taskRevision: 1, text: 'Member instruction' })
  chooseConversation('main')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('@leader Keep this Main draft')
})
it('keeps independent drafts when explicitly switching Main and member chats', () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('main')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Main draft' } })
  chooseConversation('work')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@frontend Member draft' } })
  chooseConversation('main')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Main draft')
  chooseConversation('work')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('@frontend Member draft')
  expect(test.api).not.toHaveBeenCalled()
})

it.each([false, true])('keeps undispatched plans local and routes adjustments to Main (phone=%s)', phone => {
  test.phone = phone
  test.data = { ...test.data!, work: test.data!.work.map(item => ({ ...item, task_id: null, revision: null, attempt: null })) }
  const term = vi.fn()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={term} />)
  expect(screen.queryByRole('button', { name: 'swarm.relations.openWork' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'swarm.relations.chat' })).toBeNull()
  showTasks()
  fireEvent.click(screen.getByRole('button', { name: /Build page/ }))
  const detail = phone ? within(screen.getByRole('dialog')) : within(document.querySelector('.swarm-work-detail') as HTMLElement)
  expect(detail.getByText('Full instructions').closest('details')?.open).toBe(false)
  chooseConversation('main')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('main')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('main')
  expect(test.openTask).not.toHaveBeenCalled()
  expect(term).not.toHaveBeenCalled()
  expect(test.api).not.toHaveBeenCalled()
})
it('keeps the selected member stable while editing recognized mentions', () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('work')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@MAIN This is for Main' } })
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('work')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '@frontend This is for the member' } })
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('work')
  expect(test.api).not.toHaveBeenCalled()
})

it('keeps the team and shared chat in one workspace and scopes real task posts by member', () => {
 test.data = { ...test.data!, posts: [{id:1,author:'frontend',text:'Member evidence',taskId:'task',createdMs:20},{id:2,author:'old-member',text:'Archived task post',taskId:'old-task',createdMs:15}] }
 render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
 showWorkspace()
 const workspace = screen.getByRole('navigation',{name:'swarm.managed.workspace'})
 expect(within(workspace).queryByRole('button',{name:'swarm.managed.tab.chat'})).toBeNull()
 expect(screen.queryByRole('region',{name:'swarm.relations.title'})).toBeNull()
 chooseConversation('group')
 expect(screen.getByText('Member evidence')).toBeTruthy()
 chooseConversation('work')
 expect(screen.getByText('Member evidence')).toBeTruthy()
 expect(screen.queryByText('Main response')).toBeNull()
 expect(screen.queryByText('Archived task post')).toBeNull()
 chooseConversation('main')
 expect(screen.queryByText('Main response')).toBeNull()
 expect(screen.queryByText('Archived task post')).toBeNull()
 chooseConversation('group')
 expect(screen.getByText('Archived task post')).toBeTruthy()
 expect(test.api).not.toHaveBeenCalled()
})
it('opens phone collaboration as a secondary page and preserves the mounted conversation', () => {
  test.phone = true
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('navigation', { name: 'swarm.managed.workspace' })).toBeNull()
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: 'Main phone draft' } })
  showWorkspace()
  expect(screen.queryByRole('dialog')).toBeTruthy()
  expect(screen.getByRole('textbox')).toBe(input)
  fireEvent.click(screen.getByRole('button', { name: 'test.back' }))
  expect(screen.queryByRole('navigation', { name: 'swarm.managed.workspace' })).toBeNull()
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Main phone draft')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('group')
})

it('keeps the member identity in the phone heading and has a dedicated settings trigger in the directory', () => {
  test.phone = true
  test.data = { ...snapshot(), memberProtocol: 1, members: [{ id: 'member', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Build', workId: 'work', taskId: 'task', taskRevision: 1, state: 'waiting_user', memoryPath: '', roundCount: 1 }] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('member')
  const heading = document.querySelector('.swarm-conversation-head')!
  expect(heading.querySelector('strong')?.textContent).toBe('frontend')
  expect(heading.querySelector('.swarm-detail-actions')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.conversation.list' }))
  openMemberSettings('member')
  expect(screen.getByRole('form', { name: 'swarm.settings.memberConfig' })).toBeTruthy()
  expect(test.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('opens a concrete current conversation only after reading its real task identity', async () => {
 const session = vi.fn()
 test.api.mockResolvedValueOnce({data:{task:{id:'task',revision:1,executor:'codex'},attempts:[{id:'run',revision:1,state:'succeeded',sessionId:'real-session'}]}})
 render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
 chooseConversation('work')
 fireEvent.click(screen.getByRole('button',{name:'swarm.managed.openSession'}))
 await waitFor(()=>expect(session).toHaveBeenCalledWith('real-session'))
 expect(test.api).toHaveBeenCalledOnce()
 expect(test.api).toHaveBeenCalledWith('GET','/agent/tasks/task')
 expect(test.openTask).not.toHaveBeenCalled()
})
it.each(['closed','changed','revision'])('keeps a %s conversation on its real task detail instead of opening an obsolete session', async kind => {
 const session = vi.fn()
 test.api.mockResolvedValueOnce({data:{task:{id:'task',revision:1,executor:'codex'},sessionClosure:kind==='closed'?{state:'closed'}:null,attempts:[{id:kind==='changed'?'new-run':'run',revision:kind==='revision'?0:1,sessionId:'obsolete'}]}})
 render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
 chooseConversation('work')
 fireEvent.click(screen.getByRole('button',{name:'swarm.managed.openSession'}))
 await waitFor(()=>expect(test.openTask).toHaveBeenCalledWith('tasks','task'))
 expect(session).not.toHaveBeenCalled()
 expect(test.api).toHaveBeenCalledOnce()
})

it('enters a bound native conversation instead of creating a new agent', async () => {
 test.data!.work[0].executor = 'native'
 const session = vi.fn()
 test.api.mockResolvedValueOnce({data:{task:{id:'task',revision:1,executor:'native',nativeSession:{id:'native-session',conversationId:'native-conversation'}},attempts:[{id:'run',revision:1,state:'succeeded'}]}})
 render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
 chooseConversation('work')
 fireEvent.click(screen.getByRole('button',{name:'swarm.managed.openSession'}))
 await waitFor(()=>expect(test.openTask).toHaveBeenCalledWith('session','native-session'))
 expect(session).not.toHaveBeenCalled()
 expect(test.api).toHaveBeenCalledWith('GET','/agent/tasks/task')
 expect(test.api).toHaveBeenCalledOnce()
})

it('does not open an obsolete session when the same member advances while its identity read is pending', async () => {
 let resolve!: (value: unknown) => void
 test.api.mockReturnValueOnce(new Promise(value => { resolve = value }))
 const session = vi.fn()
 const view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
 chooseConversation('work')
 fireEvent.click(screen.getByRole('button', {name:'swarm.managed.openSession'}))
 expect(test.api).toHaveBeenCalledWith('GET','/agent/tasks/task')
 test.data = {...test.data!,work:test.data!.work.map(work=>({...work,revision:2,attempt:{...work.attempt!,runId:'run-new'}}))}
 view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
 resolve({data:{task:{id:'task',revision:1,executor:'codex'},attempts:[{id:'run',revision:1,sessionId:'obsolete-session'}]}})
 await waitFor(()=>expect(test.openTask).toHaveBeenCalledWith('tasks','task'))
 expect(session).not.toHaveBeenCalled()
 expect(test.api).toHaveBeenCalledOnce()
})


it('opens phone contacts as a secondary page and returns to the selected member thread', () => {
  test.phone = true
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.conversation.list' }))
  const contacts = screen.getByRole('dialog')
  expect(within(contacts).getByRole('navigation', { name: 'swarm.conversation.list' })).toBeTruthy()
  fireEvent.click(within(contacts).getByRole('button', { name: 'frontend', pressed: false }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('work')
  expect(document.activeElement?.tagName).not.toBe('TEXTAREA')
})

it('does not open a recorded CLI session missing from the shared live-session overview', async () => {
  const session = vi.fn()
  test.api.mockResolvedValueOnce({ data: { task: { id: 'task', revision: 1, executor: 'codex' }, attempts: [{ id: 'run', revision: 1, sessionId: 'gone-session' }] } })
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={session} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'task'))
  expect(session).not.toHaveBeenCalled()
})


it('keeps directory members visible before a session is available', () => {
  test.data!.work[0].attempt!.sessionId = 'real-session'
  test.data!.work.push({ ...test.data!.work[0], id: 'gone', member_name: 'old-role', attempt: { ...test.data!.work[0].attempt!, sessionId: 'gone-session' } }, { ...test.data!.work[0], id: 'planned', member_name: 'future-role', task_id: null, attempt: null })
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByRole('button', { name: 'old-role', pressed: false })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'future-role', pressed: false })).toBeTruthy()
  expect(screen.queryAllByRole('combobox')).toHaveLength(0)
})

it('keeps planned current roles selectable in the directory', () => {
  registeredTeam()
  test.data!.target = { projectId: 'project' }
  test.data!.members!.push(
    { id: 'analyst', swarm_id: 'sw-one', name: 'analysis-code', executor: 'claude', dutyPreview: 'Analyze', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0 },
    { id: 'operator', swarm_id: 'sw-one', name: 'operations-code', executor: 'codex', dutyPreview: 'Reply', workId: null, taskId: null, taskRevision: null, state: 'queued', memoryPath: '', roundCount: 0 },
    { id: 'retired', swarm_id: 'sw-one', name: 'Retired data', executor: 'native', dutyPreview: 'Old', workId: null, taskId: null, taskRevision: null, state: 'closed', memoryPath: '', roundCount: 2 },
  )
  const roles = [
    { id: 'writer', memberId: 'role', name: 'Content', executor: 'codex', duty: 'Write' },
    { id: 'analysis', memberId: 'analyst', name: 'Analysis', executor: 'claude', duty: 'Analyze' },
    { id: 'operations', memberId: 'operator', name: 'Comments', executor: 'codex', duty: 'Reply' },
  ]
  const terminal = vi.fn()
  render(<ManagedSwarm id="sw-one" projectId="project" roles={roles} onBack={vi.fn()} openTerm={terminal} />)
  fireEvent.click(screen.getByRole('button', { name: 'Analysis', pressed: false }))
  expect(screen.getByRole('button', { name: 'Analysis', pressed: true })).toBeTruthy()
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('analyst')
  expect(screen.getByPlaceholderText('swarm.member.startPlaceholder')).toBeTruthy()
  expect(terminal).not.toHaveBeenCalled()
  expect(test.api).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Comments', pressed: false }))
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('operator')
})

it('keeps a missing historical recipient draft out of Main without deleting it', () => {
  const saved = JSON.stringify({ draft: 'Keep this request', scope: 'gone', recipient: 'gone' })
  localStorage.setItem('roami.swarm.draft:/agent/swarms/sw-one', saved)
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('group')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('')
  expect((screen.getByRole('button', { name: 'common.send' }) as HTMLButtonElement).disabled).toBe(true)
  expect(localStorage.getItem('roami.swarm.draft:/agent/swarms/sw-one')).toBe(saved)
  expect(test.api).not.toHaveBeenCalled()
})

function registeredTeam() {
  test.data!.memberProtocol = 1
  test.data!.work[0].memberId = 'role'
  test.data!.work[0].attempt!.sessionId = 'real-session'
  test.api.mockImplementation((method: string) => Promise.resolve({ data: method === 'GET' ? { task: { id: 'task', revision: 1, executor: 'codex' }, attempts: [{ id: 'run', revision: 1, sessionId: 'real-session' }] } : {} }))
  test.data!.members = [{ id: 'role', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Maintain the interface', workId: 'work', taskId: 'task', taskRevision: 1, state: 'waiting_user', memoryPath: 'members/role/memory.md', roundCount: 3 }]
}
it('restores an exact old work draft to the stable role without changing its destination', async () => {
  registeredTeam()
  localStorage.setItem('roami.swarm.draft:/agent/swarms/sw-one', JSON.stringify({ draft: 'Keep working', scope: 'work' }))
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('role')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('role')
  expect((await screen.findByRole('textbox') as HTMLTextAreaElement).value).toBe('Keep working')
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledTimes(2))
  expect(test.api.mock.calls[1][2]).toMatchObject({ audience: 'member', recipientMemberId: 'role', workId: 'work', taskRevision: 1 })
  expect(within(screen.getByRole('navigation', { name: 'swarm.conversation.list' })).getAllByRole('button', { name: 'frontend' })).toHaveLength(1)
})
it('keeps an idle registered role visible and lets it start directly without routing through Main', () => {
  registeredTeam(); test.data!.work = []
  Object.assign(test.data!.members![0], { workId: null, taskId: null, taskRevision: null, state: 'unassigned' })
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'frontend', pressed: false }))
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('role')
  expect(screen.getByPlaceholderText('swarm.member.startPlaceholder')).toBeTruthy()
  expect(screen.getByText('swarm.member.unassignedStart')).toBeTruthy()
  expect(test.api).not.toHaveBeenCalled()
})
it('does not reconstruct people from tasks when the registered team response is incomplete', () => {
  registeredTeam(); delete test.data!.members
  localStorage.setItem('roami.swarm.draft:/agent/swarms/sw-one', JSON.stringify({ draft: 'Do not redirect', scope: 'work' }))
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('option', { name: 'frontend' })).toBeNull()
  expect((screen.getByRole('button', { name: 'common.send' }) as HTMLButtonElement).disabled).toBe(true)
  expect(test.api).not.toHaveBeenCalled()
})
it('a failed deferred lookup returns to the current task instead of the old task', async () => {
  registeredTeam()
  let reject!: (reason: Error) => void
  test.api.mockImplementationOnce(() => new Promise((_resolve, failure) => { reject = failure }))
  const terminal = vi.fn(), view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('role')
  test.data = { ...test.data!, work: [{ ...test.data!.work[0], task_id: 'current-task' }], members: [{ ...test.data!.members![0], taskId: 'current-task' }] }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  reject(new Error('network failed'))
  fireEvent.click(await screen.findByRole('button', { name: 'swarm.managed.openTask' }))
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'current-task'))
  expect(test.openTask).not.toHaveBeenCalledWith('tasks', 'task')
  expect(terminal).not.toHaveBeenCalled()
})
it('opens member settings as a single minimalist form and preserves the chat recipient and draft', async () => {
  registeredTeam()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('role')
  fireEvent.change(await screen.findByRole('textbox'), { target: { value: 'Preserve this draft' } })
  expect(test.api.mock.calls.some(call => call[1].includes('/members/'))).toBe(false)
  openMemberSettings('role')
  expect(screen.getByRole('form', { name: 'swarm.settings.memberConfig' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'swarm.workspace.retire' })).toBeTruthy()
  expect(test.api.mock.calls.some(call => call[1].includes('/members/'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'common.close' }))
  expect((await screen.findByRole('textbox') as HTMLTextAreaElement).value).toBe('Preserve this draft')
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('role')
})

it.each([false, true])('shows a queued model retry in team chats and clears it after recovery (phone=%s)', phone => {
  test.phone = phone
  test.data!.mainState = 'queued'
  test.data!.mainModelWait = { retryAtMs: 1795080000000 }
  const view = <ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />
  const { rerender } = render(view)
  expect(screen.getByText('swarm.chat.mainModelWait').getAttribute('role')).toBe('status')
  if (!phone) {
    chooseConversation('main')
    expect(screen.getByText('swarm.chat.mainModelWait')).toBeTruthy()
    chooseConversation('work')
    expect(screen.queryByText('swarm.chat.mainModelWait')).toBeNull()
    chooseConversation('main')
  }
  test.data = { ...test.data!, mainState: 'running', mainModelWait: null }
  rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByText('swarm.chat.mainModelWait')).toBeNull()
})

it.each(['executor', 'project', 'unknown closure'])('keeps a %s mismatch on task details instead of opening a session', async mismatch => {
  test.data!.target = { projectId: 'bound-project' }
  const task = { id: 'task', revision: 1, executor: mismatch === 'executor' ? 'claude' : 'codex', projectId: mismatch === 'project' ? 'another-project' : 'bound-project' }
  test.api.mockResolvedValueOnce({ data: { task, attempts: [{ id: 'run', revision: 1, sessionId: 'real-session' }], sessionClosure: mismatch === 'unknown closure' ? { state: 'unknown' } : null } })
  const terminal = vi.fn()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'task'))
  expect(terminal).not.toHaveBeenCalled()
})

it('retains the role without opening a live session belonging to another executor', async () => {
  test.data!.work[0].attempt!.sessionId = 'real-session'
  test.data!.work[0].executor = 'claude'
  const terminal = vi.fn()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('work')
  expect(screen.getByRole('button', { name: 'frontend', pressed: true })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'task'))
  expect(terminal).not.toHaveBeenCalled()
})


it.each([false, true])('opens the original legacy member using host project identity (phone=%s)', async phone => {
  test.phone = phone
  test.data!.target = { projectId: 'bound-project' }
  test.sessions[0].projectKey = 'bound-project'
  test.api.mockResolvedValueOnce({ data: { task: { id: 'task', revision: 1, executor: 'codex', projectId: null, origin_conversation_id: 'main' }, attempts: [{ id: 'run', revision: 1, sessionId: 'real-session' }] } })
  const terminal = vi.fn()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  await waitFor(() => expect(terminal).toHaveBeenCalledWith('real-session'))
  expect(test.openTask).not.toHaveBeenCalled()
})

it.each(['missing project', 'other project', 'other Main', 'explicit conflict', 'host conflict', 'native alias', 'dormant', 'ambiguous session'])('rejects legacy session entry with %s', async mismatch => {
  test.data!.target = { projectId: 'bound-project' }
  test.sessions[0].projectKey = ['other project', 'host conflict'].includes(mismatch) ? 'another-project' : mismatch === 'missing project' ? undefined : 'bound-project'
  if (mismatch === 'dormant') test.sessions[0].dormant = true
  if (mismatch === 'ambiguous session') test.sessions.push({ ...test.sessions[0] })
  test.api.mockResolvedValueOnce({ data: { task: { id: 'task', revision: 1, executor: 'codex', nativeSession: mismatch === 'native alias' ? { id: 'native', conversationId: 'worker' } : null, projectId: mismatch === 'explicit conflict' ? 'another-project' : mismatch === 'host conflict' ? 'bound-project' : null, origin_conversation_id: mismatch === 'other Main' ? 'another-main' : 'main' }, attempts: [{ id: 'run', revision: 1, sessionId: 'real-session' }] } })
  const terminal = vi.fn()
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'task'))
  expect(terminal).not.toHaveBeenCalled()
})


it.each(['project', 'Main'])('rejects a %s binding changed during the session lookup', async changed => {
  test.data!.target = { projectId: 'bound-project' }
  test.sessions[0].projectKey = 'bound-project'
  let resolve!: (value: unknown) => void
  test.api.mockImplementationOnce(() => new Promise(done => { resolve = done }))
  const terminal = vi.fn(), view = render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  chooseConversation('work')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.managed.openSession' }))
  test.data = { ...test.data!, ...(changed === 'project' ? { target: { projectId: 'another-project' } } : { mainConversationId: 'another-main' }) }
  view.rerender(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={terminal} />)
  resolve({ data: { task: { id: 'task', revision: 1, executor: 'codex', projectId: null, origin_conversation_id: 'main' }, attempts: [{ id: 'run', revision: 1, sessionId: 'real-session' }] } })
  await waitFor(() => expect(test.openTask).toHaveBeenCalledWith('tasks', 'task'))
  expect(terminal).not.toHaveBeenCalled()
})

it('focuses bound roles while retaining unknown history and exact task routing', async () => {
  const current = snapshot().work[0]; current.attempt!.sessionId = 'real-session'
  test.sessions[0].projectKey = 'project'
  test.api.mockImplementation((method: string) => Promise.resolve({ data: method === 'GET' ? { task: { id:'task', revision:1, executor:'codex', projectId:'project' }, attempts:[{ id:'run', revision:1, sessionId:'real-session' }] } : {} }))
  test.data = { ...snapshot(), target: { projectId: 'project' }, memberProtocol: 1, members: [
    { id: 'member', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Build', workId: 'work', taskId: 'task', taskRevision: 1, state: 'waiting_user', memoryPath: '', roundCount: 1 },
    { id: 'old', swarm_id: 'sw-one', name: 'old-run', executor: 'codex', dutyPreview: 'Old', workId: 'old-work', taskId: 'old-task', taskRevision: 1, state: 'unknown', memoryPath: '', roundCount: 1 },
  ], work: [current, { ...current, id: 'old-work', task_id: 'old-task', title: 'Old unknown work', state: 'unknown' }] }
  const roles = [{ id: 'writer', name: 'Content', executor: 'codex', duty: 'Daily content', memberId: 'member' }]
  render(<ManagedSwarm id="sw-one" projectId="project" roles={roles} onBack={vi.fn()} openTerm={vi.fn()} />)
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  expect(within(directory).getByRole('button', { name: 'Content' })).toBeTruthy()
  // Historical noise is kept out of the clean left member sidebar.
  expect(within(directory).queryByText('old-run')).toBeNull()
  fireEvent.click(within(directory).getByRole('button', { name: 'Content' }))
  fireEvent.change(await screen.findByRole('textbox'), { target: { value: 'Continue this role' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/messages', expect.objectContaining({ audience: 'member', recipientMemberId: 'member', text: 'Continue this role', workId: 'work', taskRevision: 1 })))
  showTasks()
  expect(screen.queryByRole('button', { name: /Old unknown work/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.member.includeHistory' }))
  expect(screen.getByRole('button', { name: /Old unknown work/ })).toBeTruthy()
  expect(test.data.members).toHaveLength(2)
  expect(test.data.work[1].state).toBe('unknown')
})

it('only offers current project members as group recipients and keeps historical posts visible', async () => {
  const current = snapshot().work[0]
  test.data = { ...snapshot(), target: { projectId: 'project' }, memberProtocol: 1, currentMemberIds: ['member'], members: [
    { id: 'member', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Build', workId: 'work', taskId: 'task', taskRevision: 1, state: 'waiting_user', memoryPath: '', roundCount: 1 },
    { id: 'old', swarm_id: 'sw-one', name: 'past-frontend', executor: 'codex', dutyPreview: 'Old', workId: 'old-work', taskId: 'old-task', taskRevision: 1, state: 'failed', memoryPath: '', roundCount: 1 },
  ], work: [current, { ...current, id: 'old-work', task_id: 'old-task', title: 'Old work', state: 'failed' }],
  posts: [{ id: 1, author: 'past-frontend', text: 'Historical post', taskId: 'old-task', createdMs: 1 }] }
  render(<ManagedSwarm id="sw-one" projectId="project" onBack={vi.fn()} openTerm={vi.fn()} />)
  chooseConversation('group')
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: '@' } })
  expect(screen.getByRole('button', { name: '@leader' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '@frontend' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: '@past-frontend' })).toBeNull()
  const log = within(screen.getByRole('log'))
  expect(log.getByText('Historical post')).toBeTruthy()
  const historical = log.getByText('Historical post').closest('article') as HTMLElement
  expect(within(historical).queryByRole('button', { name: 'swarm.managed.replyMember' })).toBeNull()

  fireEvent.change(input, { target: { value: '@past-frontend Continue the old task' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  expect(test.error).toHaveBeenCalledWith('swarm.member.recipientUnavailable')
  expect(test.api).not.toHaveBeenCalled()

  fireEvent.change(input, { target: { value: '@frontend Continue this role' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/messages', expect.objectContaining({ text: '@frontend Continue this role', workId: 'work', taskRevision: 1 })))
})

it.each([
  { target: { projectId: 'foreign-project' } },
  { target: { kind: 'project', projectId: 'project' }, scope: { kind: 'unbound' } },
  { target: { kind: 'project', projectId: 'project' }, scope: { kind: 'project', projectId: 'foreign-project' } },
] as Partial<SwarmSnapshot>[])('blocks embedded dialogue when swarm ownership disagrees with the project: %j', identity => {
  test.data = { ...snapshot(), memberProtocol: 1, ...identity }
  render(<ManagedSwarm id="sw-one" projectId="project" roles={[{ id: 'writer', memberId: 'member', name: 'Content', executor: 'codex', duty: 'Write' }]} onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByRole('alert').textContent).toContain('swarm.member.registryUnavailable')
  expect(screen.queryByRole('textbox')).toBeNull()
  expect(screen.queryByRole('navigation', { name: 'swarm.conversation.list' })).toBeNull()
  expect(screen.queryByText('Task update')).toBeNull()
  expect(test.api).not.toHaveBeenCalled()
})

it('updates the project roster when an event changes only the confirmed membership', () => {
  const members = [
    { id: 'first', swarm_id: 'sw-one', name: 'First role', executor: 'codex', dutyPreview: '', workId: null, taskId: null, taskRevision: null, state: 'idle', memoryPath: '', roundCount: 1 },
    { id: 'second', swarm_id: 'sw-one', name: 'Second role', executor: 'codex', dutyPreview: '', workId: null, taskId: null, taskRevision: null, state: 'idle', memoryPath: '', roundCount: 1 },
  ]
  test.data = { ...snapshot(), target: { projectId: 'project' }, memberProtocol: 1, members, currentMemberIds: ['first'] }
  const back = vi.fn(), open = vi.fn()
  const view = () => <ManagedSwarm id="sw-one" projectId="project" onBack={back} openTerm={open} />
  const { rerender } = render(view())
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  const current = () => Array.from(directory.querySelectorAll('.swarm-conversation-choice'), button => button.getAttribute('aria-label'))
  expect(current()).toEqual(['swarm.managed.tab.chat', 'Main', 'First role'])
  test.data = { ...test.data, currentMemberIds: ['second'] }
  rerender(view())
  expect(current()).toEqual(['swarm.managed.tab.chat', 'Main', 'Second role'])
  test.data = { ...test.data, currentMemberIds: null }
  rerender(view())
  expect(current()).toEqual(['swarm.managed.tab.chat', 'Main'])
  expect(screen.getByText('swarm.member.registryUnavailable').getAttribute('role')).toBe('status')
  expect(screen.getByRole('button', { name: 'agent.retry' })).toBeTruthy()
})

it('puts Group before Main, then the current members', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  const buttons = [...directory.querySelectorAll('.swarm-conversation-choice')]
  expect(buttons.map(button => button.getAttribute('aria-label'))).toEqual(['swarm.managed.tab.chat', 'Main', 'frontend'])
})
it('defaults to active work, filters by real state, and remembers the selection', () => {
  test.data!.work.push({ ...test.data!.work[0], id: 'active', title: 'In progress', state: 'running', attempt: { runId: 'active-run', state: 'running' } }, { ...test.data!.work[0], id: 'finished', title: 'Verified output', state: 'succeeded' })
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  showWorkspace()
  expect(screen.getByRole('button', { name: 'agent.task.filter.active' }).getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByRole('button', { name: /In progress/ })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Build page|Verified output/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'agent.task.filter.attention' }))
  expect(screen.getByRole('button', { name: /Build page/ })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /In progress|Verified output/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'agent.task.filter.all' }))
  expect(document.querySelectorAll('.swarm-task-row')).toHaveLength(3)
  view.unmount()
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByRole('button', { name: 'agent.task.filter.all' }).getAttribute('aria-pressed')).toBe('true')
  expect(document.querySelectorAll('.swarm-task-row')).toHaveLength(3)
})


it('starts with the right studio drawer open on desktop and toggles cleanly with resize separator', () => {
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByRole('button', { name: 'swarm.settings.title' }).closest('.swarm-conversation-head')).toBeTruthy()
  const toggle = screen.getByRole('button', { name: 'swarm.workspace.open' })
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  const header = document.querySelector('.swarm-workbench-head') as HTMLElement
  expect(within(header).getByRole('button', { name: 'swarm.studio.title' })).toBeTruthy()
  expect(within(header).getByRole('button', { name: 'swarm.drawer.tasksAndOutputs' })).toBeTruthy()
  expect(within(header).getByRole('button', { name: 'swarm.schedule.title' })).toBeTruthy()
  expect(screen.getByRole('separator', { name: 'workspace.resizeInspector' })).toBeTruthy()
  fireEvent.click(within(header).getByRole('button', { name: 'workspace.collapsePanel' }))
  expect(screen.queryByRole('separator')).toBeNull()
  expect(screen.getByRole('button', { name: 'swarm.workspace.open' }).getAttribute('aria-expanded')).toBe('false')
})


it('retains a group draft across a compact remount without replaying the old Main request', () => {
  const changed = vi.fn()
  const props = { id: 'sw-one', embedded: true, onBack: vi.fn(), openTerm: vi.fn(), renderMain: (cid: string) => <div>{'original ' + cid}</div>, mainRequest: 'group-remount-integration', onRecipientChange: changed }
  const view = render(<ManagedSwarm {...props} />)
  chooseConversation('group')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Keep this group draft' } })
  expect(changed).toHaveBeenLastCalledWith('group')
  view.unmount()
  test.phone = true
  render(<ManagedSwarm {...props} />)
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('group')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Keep this group draft')
  expect(test.api).not.toHaveBeenCalled()
})

it('honors a fresh Main entry after a saved group selection without sending the draft', () => {
  const props = { id: 'sw-one', onBack: vi.fn(), openTerm: vi.fn(), renderMain: (cid: string) => <div>{'original ' + cid}</div>, mainRequest: 'explicit-main-first' }
  const view = render(<ManagedSwarm {...props} />)
  chooseConversation('group')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Unsent group draft' } })
  view.rerender(<ManagedSwarm {...props} mainRequest="explicit-main-next" />)
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('main')
  expect(screen.getByText('original main')).toBeTruthy()
  chooseConversation('group')
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('Unsent group draft')
  expect(test.api).not.toHaveBeenCalled()
})

it.each([false, true])('offers unified pause auto-wake switch through settings with the drawer closed (phone=%s)', async phone => {
  test.phone = phone
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('switch', { name: 'swarm.settings.pauseAutoWake' })).toBeNull()
  openTeamSettings()
  const toggle = screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' })
  expect(toggle.getAttribute('aria-checked')).toBe('false')
  fireEvent.click(toggle)
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/control', expect.objectContaining({ action: 'pause', expectedRevision: 2 })))
  expect(test.confirm).not.toHaveBeenCalled()
})
it('disables the auto-wake switch while stopping and resumes cleanly once paused', async () => {
  test.data = { ...test.data!, paused: true, workPause: { state: 'stopping' } }
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamSettings()
  expect((screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }) as HTMLButtonElement).disabled).toBe(true)
  test.data = { ...test.data!, workPause: { state: 'paused' }, revision: 3 }
  view.rerender(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/control', expect.objectContaining({ action: 'resume_work', expectedRevision: 3 })))
})
it('retries an unconfirmed auto-wake pause with the same command key', async () => {
  test.api.mockRejectedValueOnce(new Error('network'))
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamSettings()
  fireEvent.click(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }))
  await waitFor(() => expect(test.error).toHaveBeenCalledWith('swarm.managed.actionFailed'))
  await waitFor(() => expect((screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }) as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledTimes(2))
  expect(test.api.mock.calls[1][2]).toEqual(test.api.mock.calls[0][2])
})

it('renders the group protocol: identity, actionable kind, reply quote, and recipient without execution-run noise', () => {
  test.data = { ...test.data!, memberProtocol: 1, currentMemberIds: ['member'], members: [
    { id: 'member', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Build', workId: 'work', taskId: 'task', taskRevision: 1, state: 'waiting_user', memoryPath: '', roundCount: 1 },
  ], posts: [
    { id: 1, author: 'frontend', authorKind: 'member', kind: 'question', text: 'Need input', recipientMemberId: 'member', sourceRevision: 3, sourceRunId: 'run-1', createdMs: 10 },
    { id: 2, author: 'human', authorKind: 'human', kind: 'reply', text: 'Here is the answer', replyTo: 1, createdMs: 20 },
  ] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const log = within(screen.getByRole('log'))
  expect(log.getByText('swarm.chat.kind.question')).toBeTruthy()
  expect(log.getByText('swarm.chat.toMember')).toBeTruthy()
  expect(log.queryByText(/swarm.chat.sourceRevision/)).toBeNull()
  expect(log.queryByText('swarm.chat.sourceRun')).toBeNull()
  expect(log.getAllByText('Need input').length).toBeGreaterThan(0)
  expect(log.getByText('Here is the answer')).toBeTruthy()
})

it('shows a member execution report in the group and redacts internal ids', () => {
  test.data = { ...test.data!, work: test.data!.work.map(item => ({ ...item, attempt: { ...item.attempt!, summary: 'Verified sw-0123456789abcdef0123456789abcdef and 666ca19d…e6ae63' } })) }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const log = within(screen.getByRole('log'))
  expect(log.getByText(/Verified/).textContent).toContain('swarm.chat.internalId')
  expect(log.queryByText(/sw-0123456789abcdef/)).toBeNull()
  expect(log.queryByText(/e6ae63/)).toBeNull()
})

it('loads earlier group posts before the oldest snapshot post', async () => {
  test.data = { ...test.data!, posts: Array.from({ length: 100 }, (_, index) => ({ id: index + 2, author: 'human', text: 'Post ' + index, createdMs: index })) }
  test.api.mockResolvedValueOnce({ data: { posts: [{ id: 1, author: 'human', text: 'Older post', createdMs: 0 }], hasMore: false } })
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.earlier' }))
  await waitFor(() => expect(screen.getByText('Older post')).toBeTruthy())
  expect(test.api).toHaveBeenCalledWith('GET', '/agent/swarms/sw-one/posts?before=2&limit=50')
  expect(screen.queryByRole('button', { name: 'swarm.chat.earlier' })).toBeNull()
  expect(screen.getByText('swarm.chat.noEarlier')).toBeTruthy()
})

it('lists retired members and restores one at the current revision', async () => {
  const retired = { id: 'old', swarm_id: 'sw-one', name: 'past-frontend', executor: 'codex', dutyPreview: 'Old', workId: null, taskId: null, taskRevision: null, state: 'idle', memoryPath: '', roundCount: 2, retiredAtMs: 10 }
  test.data = { ...test.data!, memberProtocol: 1, members: [], retiredMembers: [retired] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  fireEvent.click(within(directory).getByText('swarm.member.retiredCount'))
  openMemberSettings('old')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.member.restore' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/members/lifecycle', expect.objectContaining({ action: 'restore', memberIds: ['old'], expectedRevision: 2 })))
  expect(test.confirm).not.toHaveBeenCalled()
})

it('retires a member whose task is waiting for dispatch and leaves the runtime hint hidden', async () => {
  registeredTeam()
  Object.assign(test.data!.work[0], { task_id: null, revision: null, attempt: null, state: 'waiting_dependencies' })
  Object.assign(test.data!.members![0], { taskId: null, taskRevision: null, state: 'waiting_dependencies' })
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  openMemberSettings('role')
  expect(screen.queryByText('swarm.settings.runtimeHint')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.workspace.retire' }))
  await waitFor(() => expect(test.refresh).toHaveBeenCalled())
  expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/members/lifecycle', expect.objectContaining({ action: 'retire', memberIds: ['role'], expectedRevision: 2, removeFromDelegation: true }))
  expect(test.confirm).not.toHaveBeenCalled()
})

it.each([
  ['autoWakePause', false, 'SWARM_PLAN_CHANGED', 'swarm.error.revisionConflict'],
  ['autoWakeResume', true, 'SWARM_WORK_ALREADY_PAUSED', 'swarm.error.workAlreadyPaused'],
  ['swarm.managed.stop', false, 'SWARM_WORK_ALREADY_PAUSED', 'swarm.error.workAlreadyPaused'],
  ['swarm.archive', false, 'SWARM_PLAN_CHANGED', 'swarm.error.revisionConflict'],
])('shows the reason %s was rejected', async (action, paused, code, key) => {
  test.data!.paused = paused
  test.api.mockRejectedValueOnce({ status: 409, apiError: { code } })
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  if (action === 'swarm.managed.stop' || action === 'swarm.archive') openTeamAction(action)
  else {
    openTeamSettings()
    fireEvent.click(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }))
  }
  if (test.confirm.mock.calls.length) confirmAction()
  await waitFor(() => expect(test.error).toHaveBeenCalledWith(key))
  expect(test.refresh).toHaveBeenCalledTimes(1)
})

it('confirms before archiving and sends the archive control on approval', async () => {
  render(<ManagedSwarm id="sw-one" onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamAction('swarm.archive')
  expect(test.confirm).toHaveBeenCalledOnce()
  const config = test.confirm.mock.calls[0][0] as { title: string; content: string; onOk: () => Promise<void> }
  expect(config.title).toBe('swarm.archiveConfirmTitle')
  expect(config.content).toBe('swarm.archiveConfirmContent')
  await config.onOk()
  expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/control', expect.objectContaining({ action: 'archive' }))
})

it('keeps the boundary post when a live snapshot advances past the loaded window', async () => {
  const posts = (from: number) => Array.from({ length: 100 }, (_, index) => ({ id: from + index, author: 'human', text: 'Post ' + (from + index), createdMs: from + index }))
  test.data = { ...test.data!, posts: posts(2) }
  test.api.mockResolvedValueOnce({ data: { posts: [{ id: 1, author: 'human', text: 'Older post', createdMs: 0 }], hasMore: false } })
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.earlier' }))
  await waitFor(() => expect(screen.getByText('Older post')).toBeTruthy())
  test.data = { ...test.data!, posts: posts(3) }
  view.rerender(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByText('Post 2')).toBeTruthy()
})

it('keeps a member summary even when the same run also produced progress posts', () => {
  test.data = { ...test.data!, posts: [{ id: 1, author: 'frontend', authorKind: 'member', kind: 'progress', text: 'Still running', sourceRunId: 'run', createdMs: 1 }] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const log = within(screen.getByRole('log'))
  expect(log.getByText('Still running')).toBeTruthy()
  expect(log.getByText('Reported outcome')).toBeTruthy()
})

it('offers earlier paging when the live snapshot grows from 99 to 100 posts', () => {
  const posts = (count: number) => Array.from({ length: count }, (_, index) => ({ id: index + 1, author: 'human', text: 'Post ' + (index + 1), createdMs: index }))
  test.data = { ...test.data!, posts: posts(99) }
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.queryByRole('button', { name: 'swarm.chat.earlier' })).toBeNull()
  test.data = { ...test.data!, posts: posts(100) }
  view.rerender(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByRole('button', { name: 'swarm.chat.earlier' })).toBeTruthy()
})

it('keeps an unsaved group draft in the workspace store when storage is unavailable', () => {
  const store = new WorkspaceStateStore()
  const wrapper = ({ children }: { children: React.ReactNode }) => <WorkspaceStateProvider store={store}>{children}</WorkspaceStateProvider>
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />, { wrapper })
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'draft survives memory' } })
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota') })
  view.unmount()
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />, { wrapper })
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('draft survives memory')
})

it('does not arm the reload guard for an empty group chat', () => {
  const store = new WorkspaceStateStore()
  const wrapper = ({ children }: { children: React.ReactNode }) => <WorkspaceStateProvider store={store}>{children}</WorkspaceStateProvider>
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />, { wrapper })
  expect(store.hasDrafts()).toBe(false)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Protected draft' } })
  expect(store.hasDrafts()).toBe(true)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '' } })
  expect(store.hasDrafts()).toBe(false)
})

it('never silently drops history beyond one thousand loaded posts', async () => {
  const older = Array.from({ length: 1001 }, (_, index) => ({ id: index + 1, author: 'human', text: 'Older ' + (index + 1), createdMs: index }))
  const latest = (from: number) => Array.from({ length: 100 }, (_, index) => ({ id: from + index, author: 'human', text: 'Latest ' + (from + index), createdMs: from + index }))
  test.data = { ...test.data!, posts: latest(1002) }
  test.api.mockResolvedValueOnce({ data: { posts: older, hasMore: false } })
  const view = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.earlier' }))
  await waitFor(() => expect(screen.getByText('Older 1')).toBeTruthy())
  test.data = { ...test.data!, posts: latest(1003) }
  view.rerender(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getByText('Older 1')).toBeTruthy()
})

it('keeps the team paused after the host rejects resume and offers only the latest paused members for inspection', async () => {
  registeredTeam()
  test.data!.members![0].intakePaused = true
  test.data!.paused = true
  test.data!.workPause = { state: 'paused' }
  test.api.mockRejectedValueOnce(Object.assign(new Error('SWARM_MEMBER_INTAKE_PAUSED'), { status: 409, apiError: { code: 'SWARM_MEMBER_INTAKE_PAUSED' } }))
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  openTeamSettings()
  fireEvent.click(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }))
  expect(await screen.findByText('swarm.workspace.resumeIntakeBlocked')).toBeTruthy()
  const panel = document.querySelector('.swarm-management-panel') as HTMLElement
  fireEvent.click(within(panel).getByRole('button', { name: 'frontend' }))
  expect(screen.getByRole('form', { name: 'swarm.settings.memberConfig' })).toBeTruthy()
})

it('keeps known private records out of the group while preserving legacy shared records', () => {
  test.data = { ...snapshot(), posts: [
    { id: 1, author: 'human', text: 'Shared from older host', createdMs: 1, recipientMemberId: 'old' },
    { id: 2, author: 'human', text: 'Private from newer host', createdMs: 2, recipientMemberId: 'current', audience: 'member' },
  ] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const log = within(screen.getByRole('log'))
  expect(log.getByText('Shared from older host')).toBeTruthy()
  expect(screen.queryByText('Private from newer host')).toBeNull()
})

it('sends recipientMemberId for group @mentions with role display names and unassigned members', async () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    target: { projectId: 'proj-1' },
    currentMemberIds: ['m-x'],
    members: [
      { id: 'm-x', swarm_id: 'sw-one', name: 'x-content-r2', executor: 'claude', dutyPreview: 'X ops', workId: 'work', taskId: 'task', taskRevision: 1, state: 'succeeded', memoryPath: '', roundCount: 1 },
      { id: 'm-new', swarm_id: 'sw-one', name: 'New Helper', executor: 'codex', dutyPreview: 'Help', workId: null, taskId: null, taskRevision: null, state: 'unassigned', memoryPath: '', roundCount: 0 },
    ],
    work: [{ ...snapshot().work[0], memberId: 'm-x', member_name: 'x-content-r2', executor: 'claude', state: 'succeeded' }],
  }
  const roles = [{ id: 'x', name: 'X维护', executor: 'claude', duty: 'X channel', memberId: 'm-x' }]
  render(<ManagedSwarm id="sw-one" projectId="proj-1" roles={roles} embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: '@X维护 整理今日推文' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/messages', {
    text: '@X维护 整理今日推文', workId: 'work', taskRevision: 1, recipientMemberId: 'm-x', commandKey: expect.any(String),
  }))

  fireEvent.change(input, { target: { value: '@New Helper check landing page' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/messages', {
    text: '@New Helper check landing page', recipientMemberId: 'm-new', commandKey: expect.any(String),
  }))
})

it('retires a delegated member directly with removeFromDelegation without confirmation prompts', async () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    members: [
      { id: 'role', swarm_id: 'sw-one', name: 'frontend', executor: 'codex', dutyPreview: 'Build', workId: 'work', taskId: 'task', taskRevision: 1, state: 'succeeded', memoryPath: '', roundCount: 1 },
    ],
    work: [{ ...snapshot().work[0], memberId: 'role', state: 'succeeded' }],
  }
  test.api.mockResolvedValueOnce({ data: {} })
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  openMemberSettings('role')
  fireEvent.click(screen.getByRole('button', { name: 'swarm.workspace.retire' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/members/lifecycle', expect.objectContaining({
    action: 'retire', memberIds: ['role'], removeFromDelegation: true,
  })))
  expect(test.confirm).not.toHaveBeenCalled()
})

it('shows group member summary, live processing strip, mid-sentence @mention, and inline mention button', () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    members: [
      { id: 'm-x', swarm_id: 'sw-one', name: 'X维护', executor: 'claude', dutyPreview: 'X', workId: 'work', taskId: 'task', taskRevision: 2, state: 'running', memoryPath: '', roundCount: 2 },
    ],
    work: [{ ...snapshot().work[0], memberId: 'm-x', member_name: 'X维护', executor: 'claude', state: 'running', revision: 2, attempt: { runId: 'run-2', state: 'running', summary: 'Done X' } }],
    posts: [
      { id: 1, author: 'human', authorKind: 'human', text: '进度如何', createdMs: 10, mainTurn: { id: 'turn-1', conversationId: snapshot().mainConversationId!, state: 'running' } },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  expect(screen.getAllByText('swarm.chat.groupMembersActive').length).toBeGreaterThan(0)
  expect(screen.getByText('swarm.chat.activeProcessing')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'swarm.chat.you' })).toBeNull()
  expect(screen.queryByText('swarm.chat.sourceRun')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.mentionMember' }))
  const input = screen.getByRole('textbox') as HTMLTextAreaElement
  expect(input.value).toBe('@X维护 ')
  fireEvent.change(input, { target: { value: '请 @le' } })
  fireEvent.click(screen.getByRole('button', { name: '@leader' }))
  expect(input.value).toBe('请 @leader ')
})

it('groups consecutive same-author messages within 3 minutes and ungroups after 3 minutes', () => {
  const baseMs = 1_700_000_000_000
  test.data = {
    ...snapshot(),
    work: [],
    posts: [
      { id: 1, author: 'main', authorKind: 'main', text: 'First update', createdMs: baseMs },
      { id: 2, author: 'main', authorKind: 'main', text: 'Second update within 2 min', createdMs: baseMs + 120_000 },
      { id: 3, author: 'main', authorKind: 'main', text: 'Third update after 5 min', createdMs: baseMs + 420_000 },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const articles = [...document.querySelectorAll('.swarm-chat-message')]
  expect(articles).toHaveLength(3)
  expect(articles[0].getAttribute('data-grouped')).toBe('false')
  expect(articles[1].getAttribute('data-grouped')).toBe('true')
  expect(articles[2].getAttribute('data-grouped')).toBe('false')
})

it('supports quote reply with dismissible composer bar and sends replyTo', async () => {
  test.api.mockResolvedValueOnce({ data: { kind: 'message', turnId: 'turn-q1' } })
  test.data = {
    ...snapshot(),
    work: [],
    posts: [
      { id: 42, author: 'main', authorKind: 'main', text: 'Check the staging build logs', createdMs: 1000 },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.chat.quoteReply' }))
  expect(document.querySelector('.swarm-reply-bar')?.textContent).toContain('Check the staging build logs')
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Logs look clean now' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(test.api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-one/messages', expect.objectContaining({
    text: 'Logs look clean now',
    replyTo: 42,
  })))
  expect(document.querySelector('.swarm-reply-bar')).toBeNull()
  expect(screen.getByText('Logs look clean now')).toBeTruthy()
})

it('pins deliverables at the top of the tasks and outputs drawer and supports schedule tab', () => {
  test.data = {
    ...snapshot(),
    work: [{
      ...snapshot().work[0],
      evidence: {
        artifacts: [{ id: 'art-1', name: 'weekly-report.pdf', mimeType: 'application/pdf', sizeBytes: 1200, sha256: 'a'.repeat(64), downloadUrl: '/api/agent/artifacts/art-1/content' }],
        verification: null,
      },
    }],
  }
  test.snapshot.mockImplementation(() => ({
    data: test.data,
    error: false,
    refresh: test.refresh,
    pulse: {
      swarmId: 'sw-one',
      revision: 2,
      archived: false,
      state: 'healthy',
      counts: {},
      goal: null,
      schedule: { enabled: true, timezone: 'Asia/Shanghai', pulseIntervalMs: 900_000, slots: [{ slot: 'morning', dailyAt: '09:00', weekdays: [1, 2, 3, 4, 5] }], quietHours: null, slotsCount: 1, nextSlot: 'morning', nextDueMs: null, lastFiredMs: null, lastFiredSlot: null, lastOutcome: null, configEpoch: 1 },
      history: [],
      members: [],
      approvals: [],
      recovery: { breakerOpen: false, breakerAttempts: 0, openedAtMs: null, reason: null, unresolvedCount: 0, blocked: false, lastAttempt: null },
    },
    pulseFailed: false,
    refreshPulse: test.refresh,
  }))
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  showWorkspace()
  const outputs = document.querySelector('.swarm-pinned-outputs') as HTMLElement
  expect(outputs).toBeTruthy()
  expect(within(outputs).getByRole('link', { name: /weekly-report\.pdf/ })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'swarm.schedule.title' }))
  expect(screen.getByText('Asia/Shanghai')).toBeTruthy()
})

it('renders 4-state member status dots, strips -r suffixes, and supports autoWakePaused', () => {
  test.data = {
    ...snapshot(),
    autoWakePaused: true,
    memberProtocol: 1,
    members: [
      { id: 'm1', swarm_id: 'sw-one', name: 'analyst-r2', executor: 'claude', dutyPreview: 'Analyze', workId: null, taskId: null, taskRevision: null, state: 'idle', chatState: 'working', model: 'anthropic/claude-sonnet-4-5', memoryPath: '', roundCount: 1 },
      { id: 'm2', swarm_id: 'sw-one', name: 'writer', executor: 'codex', dutyPreview: 'Write', workId: null, taskId: null, taskRevision: null, state: 'closed', chatState: 'offline', model: 'openai/gpt-5.4', memoryPath: '', roundCount: 1 },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  expect(within(directory).getByRole('button', { name: 'analyst' })).toBeTruthy()
  expect(within(directory).getByText('claude-sonnet-4-5')).toBeTruthy()
  expect(within(directory).getByText('gpt-5.4')).toBeTruthy()
  expect(directory.querySelector('.swarm-status-dot[data-chat-state="working"]')).toBeTruthy()
  expect(directory.querySelector('.swarm-status-dot[data-chat-state="offline"]')).toBeTruthy()
  expect(directory.querySelector('.swarm-add-member-btn')).toBeTruthy()
  openTeamSettings()
  expect(screen.getByRole('switch', { name: 'swarm.settings.pauseAutoWake' }).getAttribute('aria-checked')).toBe('true')
})

it('navigates mid-sentence @mention popover with ArrowDown and Enter', () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    members: [
      { id: 'm1', swarm_id: 'sw-one', name: 'designer', executor: 'claude', dutyPreview: 'Design', workId: null, taskId: null, taskRevision: null, state: 'idle', memoryPath: '', roundCount: 0 },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const input = screen.getByRole('textbox') as HTMLTextAreaElement
  fireEvent.change(input, { target: { value: '请帮我 @' } })
  expect(screen.getByRole('button', { name: '@swarm.chat.mentionAllHandle' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '@leader' })).toBeTruthy()
  expect(screen.getByRole('button', { name: '@designer' })).toBeTruthy()
  fireEvent.keyDown(input, { key: 'ArrowDown' })
  fireEvent.keyDown(input, { key: 'ArrowDown' })
  fireEvent.keyDown(input, { key: 'Enter' })
  expect(input.value).toBe('请帮我 @designer ')
})

it('shows sent group message immediately before snapshot refresh settles and reconciles cleanly', async () => {
  let resolveRefresh!: () => void
  test.refresh.mockImplementationOnce(() => new Promise<void>(resolve => { resolveRefresh = resolve }))
  test.api.mockResolvedValueOnce({ data: { kind: 'message', turnId: 'turn-fast-1' } })
  const base = snapshot()
  test.data = { ...base, posts: [] }
  const { rerender } = render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: '大家今天都干了啥' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect(within(screen.getByRole('log')).getByText('大家今天都干了啥')).toBeTruthy())
  expect((screen.getByRole('textbox') as HTMLTextAreaElement).value).toBe('')
  test.data = {
    ...base,
    posts: [{
      id: 901, author: 'human', authorKind: 'human', text: '大家今天都干了啥', createdMs: Date.now(),
      deliveryState: 'accepted', mainTurn: { id: 'turn-fast-1', conversationId: base.mainConversationId!, state: 'running' },
    }],
  }
  resolveRefresh()
  rerender(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  await waitFor(() => expect(within(screen.getByRole('log')).getAllByText('大家今天都干了啥')).toHaveLength(1))
})

it('does not append slash commands as phantom local group posts', async () => {
  test.api.mockResolvedValueOnce({ data: { kind: 'status', text: 'ok' } })
  test.api.mockResolvedValueOnce({ data: { kind: 'compaction', operationId: 'op-1', state: 'queued' } })
  test.data = { ...snapshot(), posts: [] }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const input = screen.getByRole('textbox')
  fireEvent.change(input, { target: { value: '/status' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect((input as HTMLTextAreaElement).value).toBe(''))
  expect(screen.queryByText('/status')).toBeNull()
  fireEvent.change(input, { target: { value: '/compact' } })
  fireEvent.click(screen.getByRole('button', { name: 'common.send' }))
  await waitFor(() => expect((input as HTMLTextAreaElement).value).toBe(''))
  expect(screen.queryByText('/compact')).toBeNull()
})

it('jumps from the 3D studio live caption to the collaboration feed tab and filters agent/dm/all flows', () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    members: [
      { id: 'm-x', swarm_id: 'sw-one', name: 'X维护', executor: 'claude', dutyPreview: '内容运营', workId: 'w-x', taskId: 't-x', taskRevision: 1, state: 'running', chatState: 'working', memoryPath: '', roundCount: 1 },
      { id: 'm-data', swarm_id: 'sw-one', name: '数据分析', executor: 'claude', dutyPreview: '数据复盘', workId: null, taskId: null, taskRevision: null, state: 'idle', chatState: 'idle', memoryPath: '', roundCount: 1 },
    ],
    work: [
      { ...snapshot().work[0], id: 'w-x', memberId: 'm-x', member_name: 'X维护', executor: 'claude', title: '撰写英文产品推文', task_id: 't-x', state: 'running', attempt: null },
    ],
    posts: [
      { id: 1, author: 'human', authorKind: 'human', text: '都干啥了', createdMs: 1000 },
      { id: 2, author: 'X维护', authorKind: 'member', taskId: 't-x', text: '推文初稿已写好，请 @数据分析 核对数字', createdMs: 2000 },
    ],
    recentDirectMessages: [
      { id: 3, author: 'X维护', authorKind: 'member', authorMemberId: 'm-x', recipientMemberId: 'm-data', recipientName: '数据分析', text: '昨日 Star 净增是 48 吗？', createdMs: 3000 },
    ],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  const caption = screen.getByRole('button', { name: 'swarm.studio.openFeed' })
  expect(caption.textContent).toContain('昨日 Star 净增是 48 吗？')
  expect(document.querySelector('.swarm-studio-bubble')).toBeNull()
  fireEvent.click(caption)

  expect(screen.getByRole('button', { name: 'swarm.feed.title' }).getAttribute('aria-pressed')).toBe('true')
  const feed = screen.getByRole('region', { name: 'swarm.feed.title' })
  // Top compact active strip shows only the working member pill
  const workingStrip = within(feed).getByRole('region', { name: 'swarm.studio.whoIsWorking' })
  expect(within(workingStrip).getByRole('button', { name: /X维护/ })).toBeTruthy()
  expect(within(workingStrip).queryByRole('button', { name: /数据分析/ })).toBeNull()
  // Default filter is 'agent': shows DM + agent group post, excludes human chatter
  const feedList = within(feed).getByRole('list', { name: 'swarm.feed.liveTitle' })
  expect(within(feedList).getByText('昨日 Star 净增是 48 吗？')).toBeTruthy()
  expect(within(feedList).getByText(/推文初稿已写好/)).toBeTruthy()
  expect(within(feedList).queryByText('都干啥了')).toBeNull()

  // Switch to 'dm': shows only direct message
  fireEvent.click(within(feed).getByRole('button', { name: 'swarm.feed.filter.dm' }))
  expect(within(feedList).getByText('昨日 Star 净增是 48 吗？')).toBeTruthy()
  expect(within(feedList).queryByText(/推文初稿已写好/)).toBeNull()

  // Switch to 'all': shows human chatter too
  fireEvent.click(within(feed).getByRole('button', { name: 'swarm.feed.filter.all' }))
  expect(within(feedList).getByText('都干啥了')).toBeTruthy()
  expect(within(feedList).getByText('昨日 Star 净增是 48 吗？')).toBeTruthy()

  // Clicking a DM feed row opens that member's conversation
  fireEvent.click(within(feedList).getByText('昨日 Star 净增是 48 吗？').closest('button')!)
  expect(document.querySelector('.swarm-conversation-pane')?.getAttribute('data-recipient')).toBe('m-data')
})

it('inserts quick @mention pills into the group composer at the cursor and cleans UUID models and closed-session notices', () => {
  test.data = {
    ...snapshot(),
    memberProtocol: 1,
    members: [
      { id: 'm-x', swarm_id: 'sw-one', name: 'X维护-r2', executor: 'claude', dutyPreview: '内容运营', model: '8262b57d-14d7-46c6-a394-97ecdd0c0d21', workId: 'w-x', taskId: 't-x', taskRevision: 1, state: 'running', chatState: 'working', memoryPath: '', roundCount: 1 },
      { id: 'm-bili', swarm_id: 'sw-one', name: 'B站维护', executor: 'claude', dutyPreview: '视频发布', model: '8262b57d-14d7-46c6-a394-97ecdd0c0d21', workId: 'w-bili', taskId: 't-bili', taskRevision: 1, state: 'failed', chatState: 'offline', memoryPath: '', roundCount: 1 },
    ],
    work: [
      { ...snapshot().work[0], id: 'w-x', memberId: 'm-x', member_name: 'X维护-r2', executor: 'claude', task_id: 't-x', state: 'running', attempt: { runId: 'run-x', state: 'running', summary: '推文已就绪' } },
      { ...snapshot().work[0], id: 'w-bili', memberId: 'm-bili', member_name: 'B站维护', executor: 'claude', task_id: 't-bili', state: 'failed', attempt: { runId: 'run-bili', state: 'failed', summary: 'SESSION_TARGET_NOT_FOUND' } },
    ],
    posts: [],
  }
  render(<ManagedSwarm id="sw-one" embedded onBack={vi.fn()} openTerm={vi.fn()} />)
  // UUID never leaks into sidebar or group chat; graceful engine + duty fallback is shown
  expect(document.body.textContent).not.toContain('8262b57d-14d7-46c6-a394-97ecdd0c0d21')
  const directory = screen.getByRole('navigation', { name: 'swarm.conversation.list' })
  expect(within(directory).getByText('Claude · 内容运营')).toBeTruthy()

  // Group chat hides debug "swarm.managed.report" wrapper and renders closed session as inline notice banner
  const log = screen.getByRole('log')
  expect(within(log).queryByText('swarm.managed.report')).toBeNull()
  expect(within(log).getByText('推文已就绪')).toBeTruthy()
  const notice = log.querySelector('.swarm-sys-notice') as HTMLElement
  expect(notice).toBeTruthy()
  expect(notice.textContent).toContain('B站维护')
  expect(notice.textContent).toContain('swarm.chat.sessionClosedNotice')
  expect(within(notice).getByRole('button', { name: 'swarm.sessionRecovery.action' })).toBeTruthy()

  // Quick @mention pills insert @name at cursor
  const pills = document.querySelector('.swarm-quick-mentions') as HTMLElement
  expect(pills).toBeTruthy()
  const input = screen.getByRole('textbox') as HTMLTextAreaElement
  fireEvent.click(within(pills).getByText('@swarm.chat.mentionAllHandle').closest('button')!)
  expect(input.value).toBe('@swarm.chat.mentionAllHandle ')
  fireEvent.click(within(pills).getByText('@X维护').closest('button')!)
  expect(input.value).toBe('@swarm.chat.mentionAllHandle @X维护 ')
})
