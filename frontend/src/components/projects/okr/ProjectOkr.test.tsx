// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ReactElement, ReactNode } from 'react'
import ProjectOkr from './ProjectOkr'
import { ViewStateProvider, WorkspaceStateProvider } from '../../../view-state'
import { WorkspaceStateStore, type ViewStateScope } from '../../../workspace-state'
import { type Workspace } from './okr-workspace'

vi.mock('./OkrMainChat', () => ({ default: ({ onUpdated }: { onUpdated: () => void }) => <button onClick={onUpdated}>Complete discussion</button> }))
vi.mock('./OkrTrend', () => ({ default: () => <div data-testid="trend" /> }))
vi.mock('./OkrProjectFiles', () => ({ default: ({ dir, bundleRoot, openRequest }: { dir: string; bundleRoot?: string; openRequest?: { path: string; nonce: number } }) => <div data-testid="project-files" data-bundle-root={bundleRoot} data-open-path={openRequest?.path || ''}>{dir}</div> }))
vi.mock('../../swarm/useSwarmSnapshot', () => ({ useSwarmSnapshot: () => ({ data: null, error: false, refresh: vi.fn() }) }))
vi.mock('../../swarm/Swarm', () => ({ default: ({ initialSwarm }: { initialSwarm: string }) => <div data-testid="activities">{initialSwarm}</div> }))
vi.mock('../../swarm/SwarmV2Workspace', () => ({ default: ({ swarmId, onOpenFile }: { swarmId: string; onOpenFile?: (path: string, projectDir: string) => void }) => <div data-testid="swarm-v2-workspace" data-swarm-id={swarmId}><button type="button" onClick={() => onOpenFile?.('materials/post.md', '/project')}>Open artifact</button></div> }))
vi.mock('./OkrBuildWorkspace', () => ({ default: ({ projectId, initialSwarmId, onClose }: { projectId: string; initialSwarmId?: string; onClose: () => void }) => <div data-testid="okr-build-workspace" data-project={projectId} data-swarm={initialSwarmId || ''}><button type="button" onClick={onClose}>Close builder</button></div> }))

function panel(key: string) {
  fireEvent.click(screen.getByRole('tab', { name: 'okr.tab.' + ({ overview: 'okr', data: 'dashboard' }[key] || key) }))
}

const state = vi.hoisted(() => ({ phone: false, api: vi.fn() }))
let store: WorkspaceStateStore
let scope: ViewStateScope
const wrapper = ({ children }: { children: ReactNode }) => <WorkspaceStateProvider store={store}><ViewStateProvider scope={scope}>{children}</ViewStateProvider></WorkspaceStateProvider>
const mount = (element: ReactElement) => render(element, { wrapper })
vi.mock('../../../api', () => ({ api: state.api }))
vi.mock('../../../layout', () => ({ useLayout: () => ({ phone: state.phone }) }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ locale: 'en-US', t: (key: string, vars?: object) => key + (vars ? JSON.stringify(vars) : '') }) }))

const initial: Workspace = {
  projectId: 'stable-project', revision: 3, objective: 'Launch', startDate: '2026-11-01', endDate: '2026-11-30',
  metrics: [{ id: 'visits', name: 'Visits', unit: 'people', source: 'manual' }, { id: 'stars', name: 'Stars', unit: '', source: 'github', repo: 'owner/repo', field: 'stars' }],
  keyResults: [{ id: 'kr1', title: 'Reach people', metricId: 'visits', horizon: 'short', target: 100, mode: 'atLeast', dueDate: '2026-11-30' }],
  swarm: 'sw-11111111111111111111111111111111', autoCollect: false, observations: [], reviews: [], updatedAt: '2026-11-03T00:00:00Z',
}
const projectSwarm = { id: initial.swarm, name: 'real-team', target: { kind: 'project', projectId: initial.projectId } }
beforeEach(() => {
  localStorage.clear()
  store = new WorkspaceStateStore()
  scope = store.scope('page', 'okr')
  state.phone = false
  state.api.mockReset()
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [projectSwarm] } : { data: initial })
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks() })

it('offers only active swarms explicitly owned by the project in OKR settings', async () => {
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [
    projectSwarm,
    { ...projectSwarm, id: 'foreign', name: 'Foreign team', target: { kind: 'project', projectId: 'other' } },
    { ...projectSwarm, id: 'standalone', name: 'Standalone team', target: { kind: 'new_session', directory: '/project' } },
    { ...projectSwarm, id: 'archived', name: 'Archived team', archived: true },
  ] } : { data: initial })
  mount(<ProjectOkr projectId={initial.projectId} projectDir="/project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.mouseDown(screen.getByRole('combobox', { name: 'okr.swarm' }))
  expect((await screen.findAllByRole('option')).map(option => option.getAttribute('aria-label'))).toEqual(['real-team'])
})

it.each([false, true])('restores the project view after leaving the workspace (phone=%s)', async phone => {
  state.phone = phone
  const first = mount(<ProjectOkr projectId="stable-project" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  panel('data')
  fireEvent.click(screen.getByRole('tab', { name: 'okr.tab.files' }))
  await screen.findByTestId('project-files')
  first.unmount()
  mount(<ProjectOkr projectId="stable-project" />)
  expect(await screen.findByTestId('project-files')).toBeTruthy()
  expect(screen.getByRole('tab', { name: 'okr.tab.files' }).getAttribute('aria-selected')).toBe('true')
  panel('data')
  expect(screen.getByRole('tab', { name: 'okr.tab.dashboard' }).getAttribute('aria-selected')).toBe('true')
  cleanup()
  mount(<ProjectOkr projectId="another-project" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  expect(screen.getByRole('tab', { name: 'okr.tab.okr' }).getAttribute('aria-selected')).toBe('true')
})

it('keeps project navigation available and preserves a configuration draft across files', async () => {
  mount(<ProjectOkr projectId="stable-project" projectDir="/project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.change(screen.getByLabelText('okr.objective'), { target: { value: 'Unfinished goal edit' } })
  fireEvent.click(screen.getByRole('tab', { name: 'okr.tab.files' }))
  expect(await screen.findByTestId('project-files')).toHaveProperty('textContent', '/project')
  expect(screen.getByTestId('project-files').getAttribute('data-bundle-root')).toBeNull()
  fireEvent.click(screen.getByRole('tab', { name: 'okr.tab.okr' }))
  expect((screen.getByLabelText('okr.objective') as HTMLTextAreaElement).value).toBe('Unfinished goal edit')
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('keeps an unsaved configuration across route changes and clears the protected draft after saving', async () => {
  const first = mount(<ProjectOkr projectId="stable-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.change(screen.getByLabelText('okr.objective'), { target: { value: 'Route-safe draft' } })
  expect(store.hasDrafts()).toBe(true)
  first.unmount()
  mount(<ProjectOkr projectId="stable-project" />)
  expect(await screen.findByLabelText('okr.objective')).toHaveProperty('value', 'Route-safe draft')
  fireEvent.click(screen.getByRole('button', { name: 'okr.save' }))
  await waitFor(() => expect(store.hasDrafts()).toBe(false))
})

it('keeps an edited objective across 409, reloads revision and saves only configuration', async () => {
  let conflicted = false
  state.api.mockImplementation(async (method, path, body) => {
    if (path === '/agent/swarms') return { data: [projectSwarm] }
    if (method === 'PUT' && !conflicted) { conflicted = true; throw Object.assign(new Error('OKR_CONFLICT'), { status: 409 }) }
    if (method === 'PUT') return { data: { ...initial, ...body, revision: 9 } }
    return { data: { ...initial, revision: conflicted ? 8 : 3 } }
  })
  mount(<ProjectOkr projectId="stable-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.change(screen.getByLabelText('okr.objective'), { target: { value: 'My edited objective' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.save' }))
  expect(await screen.findByRole('alert')).toHaveProperty('textContent', expect.stringContaining('okr.conflict'))
  expect((screen.getByLabelText('okr.objective') as HTMLTextAreaElement).value).toBe('My edited objective')
  fireEvent.click(screen.getByRole('button', { name: 'okr.loadLatest' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect((screen.getByLabelText('okr.objective') as HTMLTextAreaElement).value).toBe('My edited objective')
  fireEvent.click(await screen.findByRole('button', { name: 'okr.save' }))
  await waitFor(() => expect(state.api.mock.calls.filter(c => c[0] === 'PUT')).toHaveLength(2))
  const body = state.api.mock.calls.filter(c => c[0] === 'PUT')[1][2]
  expect(body).toMatchObject({ revision: 8, objective: 'My edited objective' })
  expect(body).not.toHaveProperty('observations')
  expect(body).not.toHaveProperty('reviews')
})

it('uses a URL-backed phone page without pushing overlay history and returns to the stable project', async () => {
  state.phone = true
  history.replaceState(null, '', '#/projects/stable-project/okr?node=remote')
  const push = vi.spyOn(history, 'pushState')
  mount(<ProjectOkr projectId="stable-project" />)
  await screen.findByText('Launch')
  expect(push).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'common.back' }))
  expect(location.hash).toBe('#/projects/stable-project?node=remote')
  push.mockRestore()
})

it('creates a workspace with an arbitrary manual metric and key result at revision zero', async () => {
  state.api.mockImplementation(async (method, path, body) => {
    if (path === '/agent/swarms') return { data: [] }
    if (method === 'PUT') return { data: { ...body, projectId: 'new-project', revision: 1, observations: [], reviews: [], updatedAt: '2026-11-03T01:00:00Z' } }
    return { data: null }
  })
  mount(<ProjectOkr projectId="new-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.change(await screen.findByLabelText('okr.objective'), { target: { value: 'Meet the community' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.addMetric' }))
  fireEvent.change(screen.getByLabelText('okr.metricName'), { target: { value: 'Event attendees' } })
  fireEvent.change(screen.getByLabelText('okr.unit'), { target: { value: 'people' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.addKr' }))
  fireEvent.change(screen.getByLabelText('okr.krTitle'), { target: { value: 'Welcome attendees' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.save' }))
  await screen.findByRole('button', { name: 'okr.edit' })
  const body = state.api.mock.calls.find(call => call[0] === 'PUT')![2]
  expect(body).toMatchObject({ revision: 0, objective: 'Meet the community', metrics: [{ name: 'Event attendees', unit: 'people', source: 'manual' }], keyResults: [{ title: 'Welcome attendees', metricId: body.metrics[0].id, target: 1 }] })
  expect(body).not.toHaveProperty('observations')
  expect(state.api.mock.calls.some(call => call[1].endsWith('/collect'))).toBe(false)
})

it('updates visible snapshots every 30 seconds without loops, backs off errors and aborts hidden or unmounted reads', async () => {
  vi.useFakeTimers()
  let hidden = false
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
  let next = initial, fail = false, hold = false
  let finish!: (response: { data: Workspace }) => void
  state.api.mockImplementation(async (_method, path) => {
    if (path === '/agent/swarms') return { data: [] }
    if (fail) { fail = false; throw new Error('Offline') }
    if (hold) { hold = false; return new Promise(resolve => { finish = resolve }) }
    return { data: { ...next } }
  })
  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  const reads = () => state.api.mock.calls.filter(call => call[1] === '/projects/stable-project/okr')
  const view = mount(<ProjectOkr projectId="stable-project" />)
  await advance(0)
  expect(reads()).toHaveLength(1)
  next = { ...initial, objective: 'Ignored unchanged revision' }
  await advance(29_999)
  expect(reads()).toHaveLength(1)
  await advance(1)
  expect(reads()).toHaveLength(2)
  expect(screen.getByText('Launch')).toBeTruthy()
  next = { ...initial, revision: 4, objective: 'Automatic update' }
  await advance(30_000)
  expect(screen.getByText('Automatic update')).toBeTruthy()
  expect(reads()).toHaveLength(3)
  await advance(0)
  expect(reads()).toHaveLength(3)
  fail = true
  await advance(30_000)
  expect(reads()).toHaveLength(4)
  await advance(30_000)
  expect(reads()).toHaveLength(4)
  await advance(30_000)
  expect(reads()).toHaveLength(5)
  hold = true
  await advance(30_000)
  expect(reads()).toHaveLength(6)
  const signal = reads()[5][3].signal as AbortSignal
  hidden = true
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(signal.aborted).toBe(true)
  await advance(60_000)
  expect(reads()).toHaveLength(6)
  hidden = false
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')) })
  expect(reads()).toHaveLength(7)
  await act(async () => { finish({ data: { ...initial, revision: 99, objective: 'Aborted response' } }) })
  expect(screen.queryByText('Aborted response')).toBeNull()
  hold = true
  await advance(30_000)
  const lastSignal = reads()[7][3].signal as AbortSignal
  view.unmount()
  expect(lastSignal.aborted).toBe(true)
  await advance(60_000)
  expect(reads()).toHaveLength(8)
})

it('discards a poll when editing starts in flight and preserves the configuration draft', async () => {
  vi.useFakeTimers()
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
  let next = initial, hold = false
  let finish!: (response: { data: Workspace }) => void
  state.api.mockImplementation(async (method, path) => {
    if (path === '/agent/swarms') return { data: [] }
    if (method === 'POST') throw Object.assign(new Error('OKR_CONFLICT'), { status: 409 })
    if (hold) { hold = false; return new Promise(resolve => { finish = resolve }) }
    return { data: next }
  })
  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
  const reads = () => state.api.mock.calls.filter(call => call[0] === 'GET' && call[1] === '/projects/stable-project/okr')
  mount(<ProjectOkr projectId="stable-project" />)
  await advance(0)
  hold = true
  await advance(30_000)
  fireEvent.click(screen.getByRole('button', { name: 'okr.edit' }))
  fireEvent.change(screen.getByLabelText('okr.objective'), { target: { value: 'My configuration draft' } })
  next = { ...initial, revision: 4, objective: 'External revision four' }
  await act(async () => { finish({ data: next }) })
  await advance(60_000)
  expect(reads()).toHaveLength(2)
  expect(screen.queryByText('External revision four')).toBeNull()
  expect((screen.getByLabelText('okr.objective') as HTMLTextAreaElement).value).toBe('My configuration draft')
  fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
  await advance(30_000)
  expect(screen.getByText('External revision four')).toBeTruthy()

})


it('keeps a manual discussion refresh independent from the poll abort', async () => {
  vi.useFakeTimers()
  let hidden = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  const base = { ...initial, swarm: '' }
  let server = base, hold = false
  let finishPoll!: (response: { data: Workspace }) => void
  state.api.mockImplementation(async (_method, path) => {
    if (path === '/agent/swarms') return { data: [] }
    if (hold) { hold = false; return new Promise(resolve => { finishPoll = resolve }) }
    return { data: server }
  })
  const reads = () => state.api.mock.calls.filter(call => call[0] === 'GET' && call[1] === '/projects/stable-project/okr')
  mount(<ProjectOkr projectId="stable-project" />)
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  screen.getByRole('button', { name: 'okr.edit' })
  hold = true
  await act(async () => { await vi.advanceTimersByTimeAsync(30_000) })
  expect(reads()).toHaveLength(2)
  fireEvent.click(screen.getByRole('button', { name: 'okr.chatOpen' }))
  server = { ...base, revision: 4, objective: 'Manual refresh' }
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  fireEvent.click(screen.getByRole('button', { name: 'Complete discussion' }))
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  expect(reads()).toHaveLength(3)
  hidden = true
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')); await vi.advanceTimersByTimeAsync(0) })
  expect(screen.getByText('Manual refresh')).toBeTruthy()
  expect(screen.queryByText('okr.loadFailed')).toBeNull()
  await act(async () => { finishPoll({ data: { ...base, revision: 5, objective: 'Polled after abort' } }); await vi.advanceTimersByTimeAsync(0) })
  expect(screen.queryByText('Polled after abort')).toBeNull()
}, 15_000)

it.each([false, true])('adopts a goal saved by the discussion without silently overwriting a dirty builder (%s)', async dirty => {
  let saved = false
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [] } : { data: saved ? { ...initial, revision: 1 } : null })
  mount(<ProjectOkr projectId="new-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  await screen.findByLabelText('okr.objective')
  if (dirty) fireEvent.change(screen.getByLabelText('okr.objective'), { target: { value: 'My unsaved goal' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.chatOpen' }))
  const complete = await screen.findByRole('button', { name: 'Complete discussion' })
  saved = true
  fireEvent.click(complete)
  if (dirty) {
    await screen.findByText('okr.discussionUpdated')
    expect((screen.getByLabelText('okr.objective') as HTMLTextAreaElement).value).toBe('My unsaved goal')
    fireEvent.click(screen.getByRole('button', { name: 'okr.adoptUpdate' }))
  }
  await waitFor(() => expect(screen.queryByLabelText('okr.objective')).toBeNull())
  expect(screen.getByText('Launch')).toBeTruthy()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})

it('keeps the inner navigation during editing and saves initiatives with KR bindings and dashboard definitions', async () => {
  const configured: Workspace = { ...initial,
    initiatives: [{ id: 'x-posts', title: 'X posts', channel: 'x', keyResultIds: ['kr1'], description: 'Share real examples', acceptance: 'Keep public receipts' }],
    dashboard: { schemaVersion: 1, widgets: [{ id: 'visits', type: 'metricTrend', metricIds: ['visits'], title: 'Observed visits' }] },
  }
  state.api.mockImplementation(async (method, path, body) => path === '/agent/swarms' ? { data: [] } : { data: method === 'PUT' ? { ...configured, ...body, revision: 4 } : configured })
  mount(<ProjectOkr projectId="stable-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  fireEvent.change(screen.getByLabelText('okr.initiativeTitle'), { target: { value: 'Weekly X walkthroughs' } })
  panel('data')
  expect(screen.getByRole('tab', { name: 'okr.tab.okr' })).toBeTruthy()
  panel('overview')
  expect((screen.getByLabelText('okr.initiativeTitle') as HTMLInputElement).value).toBe('Weekly X walkthroughs')
  fireEvent.click(screen.getByRole('button', { name: 'okr.save' }))
  await waitFor(() => expect(state.api.mock.calls.some(call => call[0] === 'PUT')).toBe(true))
  const saved = state.api.mock.calls.find(call => call[0] === 'PUT')![2]
  expect(saved.initiatives).toEqual([{ ...configured.initiatives![0], title: 'Weekly X walkthroughs' }])
  expect(saved.dashboard).toEqual(configured.dashboard)
  expect(saved).not.toHaveProperty('observations')
})

it('keeps a configuration draft on pending-file conflicts and offers file confirmation instead of a reload loop', async () => {
  let pending = true
  let finishConfirmation!: () => void
  const confirmation = new Promise<void>(resolve => { finishConfirmation = resolve })
  state.api.mockImplementation(async (method, path, body) => {
    if (path === '/agent/swarms') return { data: [] }
    if (method === 'PUT' && pending) throw Object.assign(new Error('OKR_FILES_PENDING'), { status: 409 })
    if (method === 'POST' && path.endsWith('/sync')) {
      await confirmation
      pending = false
    }
    return { data: { ...initial, ...(method === 'PUT' ? body : {}), revision: pending ? 3 : 4 } }
  })
  mount(<ProjectOkr projectId="stable-project" />)
  fireEvent.click(await screen.findByRole('button', { name: 'okr.edit' }))
  const objective = screen.getByLabelText<HTMLTextAreaElement>('okr.objective')
  fireEvent.change(objective, { target: { value: 'Preserved GUI draft' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.save' }))
  expect((await screen.findByRole('alert')).textContent).toContain('okr.filesPendingConflict')
  expect(screen.queryByRole('button', { name: 'okr.loadLatest' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'okr.confirmFiles' }))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(objective.matches(':disabled')).toBe(true)
  await act(async () => { finishConfirmation() })
  const save = await waitFor(() => {
    const button = screen.queryByRole('button', { name: 'okr.save' })
    expect(button?.matches(':enabled')).toBe(true)
    return button
  })
  expect(screen.getByLabelText<HTMLTextAreaElement>('okr.objective').value).toBe('Preserved GUI draft')
  fireEvent.click(save)
  await waitFor(() => expect(state.api.mock.calls.filter(call => call[0] === 'PUT')).toHaveLength(2))
  expect(state.api.mock.calls.filter(call => call[0] === 'PUT')[1][2]).toMatchObject({ revision: 4, objective: 'Preserved GUI draft' })
  expect(state.api.mock.calls.filter(([method, path]) => method === 'GET' && path === '/projects/stable-project/okr')).toHaveLength(1)
})

it('opens the project root and exposes memory separately without configuration or review pages', async () => {
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [] } : { data: { ...initial, projectFiles: { root: '.roami/okr', schemaVersion: 1, revision: 3 } } })
  mount(<ProjectOkr projectId="stable-project" projectDir="/project" />)
  await screen.findByText('Launch')
  fireEvent.click(screen.getByRole('tab', { name: 'okr.tab.files' }))
  expect((await screen.findByTestId('project-files')).textContent).toBe('/project')
  fireEvent.click(screen.getByRole('tab', { name: 'okr.teamMemory' }))
  expect((await screen.findAllByTestId('project-files')).some(item => item.textContent === '/project/.roami/okr/memory')).toBe(true)
  expect(screen.queryByRole('tab', { name: 'okr.tab.status' })).toBeNull()
  expect(screen.queryByText('okr.projectConfiguration')).toBeNull()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})


it('keeps data as a read-only dashboard and leaves reflection in project files', async () => {
  mount(<ProjectOkr projectId="stable-project" projectDir="/project" />)
  await screen.findByText('Launch')
  panel('data')
  expect(await screen.findAllByTestId('trend')).toHaveLength(2)
  for (const label of ['okr.reviewSummary', 'okr.value', 'okr.note']) expect(screen.queryByLabelText(label)).toBeNull()
  expect(screen.queryByRole('button', { name: 'okr.collect' })).toBeNull()
  expect(state.api.mock.calls.every(call => call[0] === 'GET')).toBe(true)
})


it('restores the former dashboard choice without restoring removed review navigation', async () => {
  scope.set('okr.mainPanel:stable-project', 'data', 'view')
  mount(<ProjectOkr projectId="stable-project" />)
  await screen.findByRole('tab', { name: 'okr.tab.dashboard', selected: true })
  expect(screen.getByRole('tab', { name: 'okr.tab.dashboard' }).getAttribute('aria-selected')).toBe('true')
  expect(screen.queryByRole('tab', { name: 'okr.tab.review' })).toBeNull()
})


it.each([false, true])('uses the team Main entry without a duplicate top button (phone=%s)', async phone => {
  state.phone = phone
  mount(<ProjectOkr projectId="stable-project" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  expect(screen.queryByRole('button', { name: 'okr.chatOpen' })).toBeNull()
  panel('activities')
  expect(await screen.findByTestId('activities')).toHaveProperty('textContent', initial.swarm)
  expect(screen.queryByRole('button', { name: 'okr.chatOpen' })).toBeNull()
})

it('renders SwarmV2Workspace for a v2 swarm and opens clicked artifacts in Project Files', async () => {
  state.api.mockImplementation(async (_method, path) => {
    if (path === '/agent/swarms') return { data: [] }
    if (path === '/v2/swarms?projectId=stable-project') {
      return {
        data: [{
          id: initial.swarm,
          name: 'Migrated v2 team',
          projectId: initial.projectId,
          projectDir: '/project',
          paused: false,
          archived: false,
          createdMs: 1,
          updatedMs: 1,
        }],
      }
    }
    return { data: initial }
  })
  mount(<ProjectOkr projectId="stable-project" projectDir="/project" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  panel('activities')
  const v2 = await screen.findByTestId('swarm-v2-workspace')
  expect(v2.getAttribute('data-swarm-id')).toBe(initial.swarm)
  expect(screen.queryByTestId('activities')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Open artifact' }))
  const files = await screen.findByTestId('project-files')
  expect(files.getAttribute('data-open-path')).toBe('/project/materials/post.md')
  expect(screen.getByRole('tab', { name: 'okr.tab.files' }).getAttribute('aria-selected')).toBe('true')
})

it('auto-opens OkrBuildWorkspace when ?build=1 is set on an unconfigured project and strips build from the URL', async () => {
  history.replaceState(null, '', '#/projects/fresh-project/okr?build=1&node=remote')
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [] } : { data: null })
  mount(<ProjectOkr projectId="fresh-project" projectDir="/fresh" />)
  const builder = await screen.findByTestId('okr-build-workspace')
  expect(builder.getAttribute('data-project')).toBe('fresh-project')
  await waitFor(() => expect(location.hash).toBe('#/projects/fresh-project/okr?node=remote'))
})

it('forwards ?build=1&swarm=<id> to OkrBuildWorkspace and strips both params from the URL', async () => {
  history.replaceState(null, '', '#/projects/fresh-project/okr?build=1&swarm=sw-okr-99&node=remote')
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [] } : { data: null })
  mount(<ProjectOkr projectId="fresh-project" projectDir="/fresh" />)
  const builder = await screen.findByTestId('okr-build-workspace')
  expect(builder.getAttribute('data-project')).toBe('fresh-project')
  expect(builder.getAttribute('data-swarm')).toBe('sw-okr-99')
  await waitFor(() => expect(location.hash).toBe('#/projects/fresh-project/okr?node=remote'))
})

it('uses projectFiles.teamMemoryDir in the Memory tab and falls back to .roami/okr/memory for legacy projects', async () => {
  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [projectSwarm] } : {
    data: {
      ...initial,
      projectFiles: {
        root: '.roami/okr',
        schemaVersion: 1,
        revision: 3,
        teamMemoryDir: '.roami/teams/promo',
      },
    },
  })
  const first = mount(<ProjectOkr projectId="stable-project" projectDir="/project" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  fireEvent.click(screen.getByRole('tab', { name: 'okr.teamMemory' }))
  expect(await screen.findByTestId('project-files')).toHaveProperty('textContent', '/project/.roami/teams/promo')
  first.unmount()

  state.api.mockImplementation(async (_method, path) => path === '/agent/swarms' ? { data: [projectSwarm] } : {
    data: {
      ...initial,
      projectFiles: {
        root: '.roami/okr',
        schemaVersion: 1,
        revision: 3,
      },
    },
  })
  mount(<ProjectOkr projectId="legacy-project" projectDir="/legacy" />)
  await screen.findByRole('button', { name: 'okr.edit' })
  fireEvent.click(screen.getByRole('tab', { name: 'okr.teamMemory' }))
  expect(await screen.findByTestId('project-files')).toHaveProperty('textContent', '/legacy/.roami/okr/memory')
})
