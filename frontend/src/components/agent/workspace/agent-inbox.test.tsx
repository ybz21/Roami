// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import AgentHomePage from './AgentHomePage'
import AgentInbox from './AgentInbox'
import { api } from '../../../api'
import { clearAgentDataCache } from './agent-data-cache'
vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string, args?: { member?: string }) => args?.member ? `${key} ${args.member}` : key, locale: 'en-US' }) }))
vi.mock('../../MobileSubPage', () => ({ default: ({ children }: { children: React.ReactNode }) => children }))
afterEach(() => { cleanup(); clearAgentDataCache(); vi.resetAllMocks() })
const notices = [
  { id: 4, conversation_id: 'main', branch_id: 'branch', message_id: 'message', title: 'New report', summary: 'Report ready: [交付文件](/api/file/raw?path=%2Fproject%2Fa-very-long-path', created_ms: 1, read: false },
  { id: 2, conversation_id: 'main', branch_id: 'branch', title: 'Old report', summary: '', created_ms: 1, read: true },
]
const inbox = () => ({ conversations: [{ id: 'main', title: 'Home', active_branch_id: 'branch', updated_ms: 0 }], notices: [], unread: 1, cursor: 4, unavailable: false, refresh: vi.fn() })
it.each([null, undefined, ''])('keeps notices without a summary readable and navigable (%s)', async summary => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({ data: path.includes('/summary')
    ? { conversationId: 'main', unread: 1, cursor: 5 }
    : { items: [{ ...notices[0], id: 5, title: 'No preview', summary }, ...notices], nextCursor: null } }))
  const select = vi.fn()
  render(<AgentInbox inbox={inbox()} select={select} />)
  const notice = await screen.findByRole('button', { name: /No preview/ })
  expect(notice.querySelector('span')?.textContent).toBe('')
  expect(screen.getByText('Report ready: 交付文件')).toBeTruthy()
  fireEvent.click(notice)
  await waitFor(() => expect(select).toHaveBeenCalledWith('main', 'branch', 'message'))
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=main', { eventId: 5 }))
})
it('loads a short page only when opened and applies Unread on the server', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({ data: { items: path.includes('unreadOnly=true') ? notices.slice(0, 1) : notices, nextCursor: null } }))
  const select = vi.fn()
  render(<AgentInbox inbox={inbox()} select={select} />)
  expect(screen.queryByRole('heading', { name: 'agent.notification.reminders' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'agent.notification.messages' })).toBeNull()
  expect(await screen.findByText('Report ready: 交付文件')).toBeTruthy()
  expect(screen.queryByText(/%2Fproject/)).toBeNull()
  expect(await screen.findByText('Old report')).toBeTruthy()
  expect(api).toHaveBeenCalledTimes(1)
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.includes('/agent/notifications/summary'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.unread' }))
  await screen.findByText('New report')
  expect(screen.queryByText('Old report')).toBeNull()
  fireEvent.click(screen.getByText('New report'))
  await waitFor(() => expect(select).toHaveBeenCalledWith('main', 'branch', 'message'))
})
it('marks all notices through the observed watermark without downloading every page', async () => {
  vi.mocked(api).mockResolvedValue({ data: { items: notices, nextCursor: '2' } })
  const state = inbox()
  render(<AgentInbox inbox={state} select={vi.fn()} />)
  await screen.findByText('New report')
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  await waitFor(() => expect(state.refresh).toHaveBeenCalled())
  expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=main', { eventId: 4 })
  expect(vi.mocked(api).mock.calls.some(call => call[1].includes('before='))).toBe(false)
})
it('exposes a failed read acknowledgement without claiming success', async () => {
  vi.mocked(api).mockImplementation(async method => { if (method === 'POST') throw new Error('offline'); return { data: { items: notices, nextCursor: null } } })
  render(<AgentInbox inbox={inbox()} select={vi.fn()} />)
  await screen.findByText('New report')
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
})
it('does not report an empty inbox while the first page is pending or failed', async () => {
  vi.mocked(api).mockRejectedValue(new Error('offline'))
  render(<AgentInbox inbox={inbox()} select={vi.fn()} />)
  expect(screen.queryByText('agent.noNotifications')).toBeNull()
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByText('agent.noNotifications')).toBeNull()
})

it('scopes a conversation workspace on the server and acknowledges only that conversation', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({ data: path.includes('/summary') ? { conversationId: 'main', unread: 1, cursor: 4 } : { items: [...notices, { ...notices[0], id: 5, conversation_id: 'project-main', title: 'Another project' }], nextCursor: null } }))
  render(<AgentInbox conversationId="main" inbox={inbox()} select={vi.fn()} />)
  await screen.findByText('New report')
  expect(screen.queryByText('Another project')).toBeNull()
  expect(api).toHaveBeenCalledWith('GET', expect.stringContaining('conversationId=main'), undefined, expect.anything())
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=main', { eventId: 4 }))
  expect(vi.mocked(api).mock.calls.some(([method, path]) => method === 'POST' && path === '/agent/notifications/read')).toBe(false)
})

it('limits the Home entry to its own instance even if a response includes another delivery', async () => {
  vi.mocked(api).mockImplementation(async () => ({ data: { items: [...notices, { ...notices[0], id: 900, conversation_id: 'project-main', title: 'Project delivery' }], nextCursor: null } }))
  const state = inbox(), select = vi.fn()
  render(<AgentInbox inbox={state} select={select} />)
  await screen.findByText('New report')
  expect(screen.queryByText('Project delivery')).toBeNull()
  expect(vi.mocked(api).mock.calls.every(([, path]) => path.includes('conversationId=main'))).toBe(true)
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.includes('/agent/notifications/summary'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=main', { eventId: 4 }))
  fireEvent.click(screen.getByText('New report'))
  await waitFor(() => expect(select).toHaveBeenCalledWith('main', 'branch', 'message'))
})

it('reuses upper inbox summary on Home without polling /agent/notifications/summary, and fetches summary for non-Home conversations', async () => {
  vi.mocked(api).mockResolvedValue({ data: { items: notices, nextCursor: null } })
  const homeState = { ...inbox(), unread: 0, cursor: 12 }
  const view = render(<AgentInbox inbox={homeState} select={vi.fn()} />)
  await screen.findByText('New report')
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.includes('/agent/notifications/summary'))).toBe(false)
  expect((screen.getByRole('button', { name: 'agent.notification.readAll' }) as HTMLButtonElement).disabled).toBe(true)

  view.rerender(<AgentInbox inbox={{ ...homeState, unread: 2, cursor: 12 }} select={vi.fn()} />)
  const readAll = screen.getByRole('button', { name: 'agent.notification.readAll' }) as HTMLButtonElement
  expect(readAll.disabled).toBe(false)
  fireEvent.click(readAll)
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=main', { eventId: 12 }))
  expect(vi.mocked(api).mock.calls.some(([, path]) => path.includes('/agent/notifications/summary'))).toBe(false)

  vi.mocked(api).mockClear()
  const projectNotice = { ...notices[0], id: 7, conversation_id: 'project-main', title: 'Project update' }
  vi.mocked(api).mockImplementation(async (_method, path) => ({
    data: path.includes('/summary')
      ? { conversationId: 'project-main', unread: 1, cursor: 20 }
      : { items: [projectNotice], nextCursor: null },
  }))
  view.rerender(<AgentInbox conversationId="project-main" inbox={homeState} select={vi.fn()} />)
  await screen.findByText('Project update')
  expect(api).toHaveBeenCalledWith('GET', '/agent/notifications/summary?conversationId=project-main', undefined, expect.anything())
  fireEvent.click(screen.getByRole('button', { name: 'agent.notification.readAll' }))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/notifications/read?conversationId=project-main', { eventId: 20 }))
})

it('loads the source project inbox when opened by a system notice', async () => {
  const alert = { ...notices[0], conversation_id: 'project-main', message_id: null, summary: 'Background task failed' }
  vi.mocked(api).mockImplementation(async (_method, path) => ({ data: path.includes('/summary')
    ? { conversationId: 'project-main', unread: 1, cursor: alert.id }
    : { items: [alert, ...notices], nextCursor: null } }))
  render(<AgentHomePage node={null} page={{ view: 'notifications', origin: 'home/project-main', task: '' }} inbox={inbox()} projects={[]} select={vi.fn()} onSession={vi.fn()} onChanged={vi.fn()} />)
  expect(await screen.findByText('Background task failed')).toBeTruthy()
  expect(screen.queryByText('Report ready: 交付文件')).toBeNull()
  expect(api).toHaveBeenCalledWith('GET', expect.stringContaining('conversationId=project-main'), undefined, expect.anything())
})

it('does not fetch an owner-wide inbox before the Home instance is known or after it fails', async () => {
  const state = { ...inbox(), conversations: [] }
  const view = render(<AgentInbox inbox={state} select={vi.fn()} />)
  expect(api).not.toHaveBeenCalled()
  view.rerender(<AgentInbox inbox={{ ...state, unavailable: true }} select={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'agent.retry' }))
  expect(state.refresh).toHaveBeenCalledOnce()
  expect(api).not.toHaveBeenCalled()
})

it('discards the previous instance while the next instance is loading', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => path.includes('conversationId=next') ? new Promise(() => {}) : { data: { items: notices, nextCursor: null } })
  const view = render(<AgentInbox inbox={inbox()} select={vi.fn()} />)
  await screen.findByText('New report')
  view.rerender(<AgentInbox inbox={{ ...inbox(), conversations: [{ ...inbox().conversations[0], id: 'next' }] }} select={vi.fn()} />)
  expect(screen.queryByText('New report')).toBeNull()
  expect(api).toHaveBeenCalledWith('GET', expect.stringContaining('conversationId=next'), undefined, expect.anything())
})


it('translates runtime notice codes and keeps legacy summaries as the fallback', async () => {
  const alerts = [
    { id: 9, notice_code: 'CONTEXT_COMPACT_STALLED', notice_args: { member: 'Verifier' } },
    { id: 8, notice_code: 'MEMBER_RETIREMENT_SUGGESTED', notice_args: { member: 'Verifier' } },
    { id: 7, notice_code: 'TURN_WATCHDOG_TIMEOUT' },
    { id: 6, notice_code: 'TASK_QUEUE_STARVATION' },
    { id: 5, notice_code: 'SCHEDULED_WAKE_BLOCKED' },
    { id: 4, notice_code: 'SCHEDULED_WAKE_FAILED' },
    { id: 12, notice_code: 'ACTION_APPROVAL_SLA' },
    { id: 11, notice_code: 'ACTION_APPROVAL_REJECTED' },
    { id: 10, notice_code: 'ACTION_APPROVAL_NEEDS_HUMAN' },
    { id: 3, notice_code: 'NEWER_RUNTIME_NOTICE', summary: 'Fallback notice' },
  ].map(alert => ({ ...notices[0], summary: '', ...alert }))
  vi.mocked(api).mockResolvedValue({ data: { items: alerts, nextCursor: null } })
  render(<AgentInbox inbox={inbox()} select={vi.fn()} />)
  expect(await screen.findByText('agent.notification.turnTimeout')).toBeTruthy()
  expect(screen.getByText('agent.notification.memberRetirementSuggested Verifier')).toBeTruthy()
  expect(screen.getByText('agent.notification.contextCompactStalled Verifier')).toBeTruthy()
  expect(screen.getByText('agent.notification.taskQueueStarvation')).toBeTruthy()
  expect(screen.getByText('agent.notification.scheduledWakeBlocked')).toBeTruthy()
  expect(screen.getByText('agent.notification.scheduledWakeFailed')).toBeTruthy()
  expect(screen.getByText('agent.notification.approvalSla')).toBeTruthy()
  expect(screen.getByText('agent.notification.approvalRejected')).toBeTruthy()
  expect(screen.getByText('agent.notification.approvalNeedsHuman')).toBeTruthy()
  expect(screen.getByText('Fallback notice')).toBeTruthy()
})

it('opens a native scheduled task notice from the node inbox', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({
    data: path.includes('scope=cron')
      ? { items: [{ id: 7, type: 'cron.done', label: 'Nightly / 100% report', body: 'report.md', at: 1796640000, read: false }] }
      : path.includes('/summary') ? { conversationId: 'main', unread: 0, cursor: 0 }
        : { items: [], nextCursor: null },
  }))
  const close = vi.fn()
  render(<AgentInbox includeScheduled inbox={inbox()} select={vi.fn()} onNavigate={close} />)
  fireEvent.click(await screen.findByRole('button', { name: /cron.noticeDone/ }))
  expect(location.hash).toContain('#/capabilities/plugins/roam.cron/runs/Nightly%20%2F%20100%25%20report')
  expect(close).toHaveBeenCalled()
  expect(api).toHaveBeenCalledWith('POST', '/inbox/read', { ids: [7] })
  history.replaceState(history.state, '', location.pathname)
})

it('merges scheduled and agent notices into one reverse-chronological timeline', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({
    data: path.includes('scope=cron')
      ? {
          items: [
            { id: 1, type: 'cron.done', label: 'Old cron', body: 'old cron body', at: 100, read: true },
            { id: 2, type: 'cron.done', label: 'Latest cron', body: 'latest cron body', at: 300, read: false },
          ],
        }
      : path.includes('/summary') ? { conversationId: 'main', unread: 1, cursor: 10 }
        : {
            items: [
              { id: 10, conversation_id: 'main', branch_id: 'branch', message_id: 'm1', title: 'Middle agent notice', summary: 'middle', created_ms: 200_000, read: false },
              { id: 9, conversation_id: 'main', branch_id: 'branch', message_id: 'm0', title: 'Oldest agent notice', summary: 'oldest', created_ms: 50_000, read: true },
            ],
            nextCursor: null,
          },
  }))
  const { container } = render(<AgentInbox includeScheduled inbox={inbox()} select={vi.fn()} />)
  await screen.findByText('Middle agent notice')
  await screen.findByText('latest cron body')
  const items = Array.from(container.querySelectorAll('.agent-notice')).map(el => el.textContent || '')
  expect(items).toHaveLength(4)
  expect(items[0]).toContain('latest cron body')
  expect(items[1]).toContain('Middle agent notice')
  expect(items[2]).toContain('old cron body')
  expect(items[3]).toContain('Oldest agent notice')
})

it('beautifies JSON object payloads in scheduled notice bodies and falls back cleanly', async () => {
  vi.mocked(api).mockImplementation(async (_method, path) => ({
    data: path.includes('scope=cron')
      ? {
          items: [
            { id: 1, type: 'cron.error', label: 'Job A', body: JSON.stringify({ projectId: 'p1', error: 'Upstream timed out' }), at: 400, read: false },
            { id: 2, type: 'cron.done', label: 'Job B', body: JSON.stringify({ projectId: 'p2', summary: 'Daily digest ready' }), at: 300, read: false },
            { id: 3, type: 'cron.done', label: 'Job C', body: JSON.stringify({ projectId: 'p3', runId: 'r9' }), at: 200, read: false },
            { id: 4, type: 'cron.done', label: 'Job D', body: '{not valid json', at: 100, read: true },
          ],
        }
      : path.includes('/summary') ? { conversationId: 'main', unread: 0, cursor: 0 }
        : { items: [], nextCursor: null },
  }))
  render(<AgentInbox includeScheduled inbox={inbox()} select={vi.fn()} />)
  expect(await screen.findByText('Upstream timed out')).toBeTruthy()
  expect(screen.getByText('Daily digest ready')).toBeTruthy()
  expect(screen.getByText('agent.notification.scheduledPayloadFallback')).toBeTruthy()
  expect(screen.getByText('{not valid json')).toBeTruthy()
  expect(screen.queryByText(/projectId/)).toBeNull()
})
