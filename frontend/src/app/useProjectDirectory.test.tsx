// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { sessionProject, setSessionProjects } from '../components/sessions/session-project'
import { saveTreeSrc } from '../components/shell/task-tree-snapshot'
import { useProjectDirectory } from './useProjectDirectory'

const mock = vi.hoisted(() => ({ api: vi.fn() }))
vi.mock('../api', () => ({ api: mock.api }))
vi.mock('../components/cluster/node-url', () => ({ useCurrentNodeId: () => null, currentNodeId: () => null }))
vi.mock('../components/sessions/native-session-list', () => ({ useNativeSessionList: () => ({ value: [], loaded: true }) }))
vi.mock('../components/projects/okr/okr-directory', () => ({ loadOkrDirectory: async () => [], projectSwarmDirectory: () => [], SWARM_PROFILE_CHANGED: 'roami:swarm-profile-changed' }))
vi.mock('../components/swarm/swarm-directory', () => ({ loadSwarmDirectory: async () => [], standaloneSwarms: () => [] }))

beforeEach(() => {
  localStorage.clear()
  setSessionProjects({})
  mock.api.mockReset()
})
afterEach(cleanup)

it('hydrates projects from fast /projects/catalog before slow /projects settles', async () => {
  let finishProjects!: (v: any) => void
  mock.api.mockImplementation((_method: string, path: string) => {
    if (path === '/projects/catalog') return Promise.resolve({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }] } })
    if (path === '/projects') return new Promise(resolve => { finishProjects = resolve })
    if (path === '/sessions/annotations') return new Promise(() => {})
    return Promise.resolve({ data: [] })
  })

  const { result } = renderHook(() => useProjectDirectory(false, '', [{ name: 's1', projectKey: 'p1', cwd: '/repo' }]))
  await waitFor(() => expect(result.current.projectsLoaded).toBe(true))
  expect(result.current.treeSrc.projects.map((p: any) => p.key)).toEqual(['p1'])
  expect(sessionProject('s1')?.key).toBe('p1')

  await act(async () => { finishProjects({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true, waiting: 2 }] } }) })
})

it('preserves localStorage snapshot placement on mount before annotations arrive', () => {
  saveTreeSrc({
    projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }],
    worktrees: {},
    placement: { cachedSess: { key: 'p1', name: 'Roami', dir: '/repo', worktree: '/repo/.worktrees/a', branch: 'feat/a' } },
  })
  mock.api.mockImplementation(() => new Promise(() => {}))

  renderHook(() => useProjectDirectory(false, '', []))
  expect(sessionProject('cachedSess')).toMatchObject({ key: 'p1', worktree: '/repo/.worktrees/a', branch: 'feat/a' })
})

it('refreshes annotations when sessions change', async () => {
  let annCalls = 0
  mock.api.mockImplementation((_method: string, path: string) => {
    if (path === '/projects/catalog') return Promise.resolve({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }] } })
    if (path === '/projects') return Promise.resolve({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }] } })
    if (path === '/sessions/annotations') {
      annCalls++
      return Promise.resolve({ data: annCalls > 1 ? { fresh: { home: '/repo/.worktrees/new', primary: { repo: '/repo', worktree: '/repo/.worktrees/new', branch: 'new' } } } : {} })
    }
    return Promise.resolve({ data: [] })
  })

  renderHook(() => useProjectDirectory(false, '', []))
  await waitFor(() => expect(annCalls).toBeGreaterThanOrEqual(1))
  await act(async () => { window.dispatchEvent(new Event('roami:sessions-changed')) })
  await waitFor(() => expect(sessionProject('fresh')?.worktree).toBe('/repo/.worktrees/new'))
})

it('coalesces concurrent session-change events into one trailing annotations request', async () => {
  const resolvers: Array<(v: any) => void> = []
  let annCalls = 0
  mock.api.mockImplementation((_method: string, path: string) => {
    if (path === '/projects/catalog') return Promise.resolve({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }] } })
    if (path === '/projects') return Promise.resolve({ data: { projects: [{ key: 'p1', name: 'Roami', dir: '/repo', git: true }] } })
    if (path === '/sessions/annotations') {
      annCalls++
      return new Promise(resolve => { resolvers.push(resolve) })
    }
    return Promise.resolve({ data: [] })
  })

  renderHook(() => useProjectDirectory(false, '', []))
  await waitFor(() => expect(annCalls).toBe(1))
  // Burst of 5 events while first annotations request is in flight must not spawn concurrent calls.
  for (let i = 0; i < 5; i++) window.dispatchEvent(new Event('roami:sessions-changed'))
  expect(annCalls).toBe(1)
  await act(async () => { resolvers[0]({ data: {} }) })
  await waitFor(() => expect(annCalls).toBe(2))
  await act(async () => { resolvers[1]({ data: {} }) })
  expect(annCalls).toBe(2)
})

it('does not mark projectsLoaded from an empty catalog before /projects completes', async () => {
  let finishProjects!: (v: any) => void
  mock.api.mockImplementation((_method: string, path: string) => {
    if (path === '/projects/catalog') return Promise.resolve({ data: { projects: [] } })
    if (path === '/projects') return new Promise(resolve => { finishProjects = resolve })
    if (path === '/sessions/annotations') return Promise.resolve({ data: {} })
    return Promise.resolve({ data: [] })
  })

  const { result } = renderHook(() => useProjectDirectory(false, '', []))
  await act(async () => { await Promise.resolve() })
  expect(result.current.projectsLoaded).toBe(false)
  await act(async () => { finishProjects({ data: { projects: [{ key: 'p1', name: 'Discovered', dir: '/repo', git: true }] } }) })
  await waitFor(() => expect(result.current.projectsLoaded).toBe(true))
  expect(result.current.treeSrc.projects.map((p: any) => p.key)).toEqual(['p1'])
})
