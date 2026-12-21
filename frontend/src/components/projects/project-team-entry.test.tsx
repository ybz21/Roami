// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import { I18nProvider } from '../../i18n'
import { WorkspaceStateProvider, ViewStateProvider } from '../../view-state'
import { WorkspaceStateStore } from '../../workspace-state'
import Projects from './Projects'

const apiMock = vi.hoisted(() => vi.fn())
vi.mock('../../api', () => ({ api: apiMock }))
vi.mock('../../layout', () => ({ useLayout: () => ({ size: 'large', phone: false, coarse: false }) }))
vi.mock('../../preferences', () => ({ usePreferences: () => [{}, vi.fn()], getPreferences: () => ({}), preferencesLoaded: () => true }))
vi.mock('../../agent-registry', () => ({ useRegisteredAgents: () => [] }))
vi.mock('../../agent-kind', () => ({ agentName: (k: string) => k, useAgentKinds: () => ({}) }))
vi.mock('../../session-overview', () => ({ useSessionOverview: () => ({ loaded: true, value: [] }) }))
vi.mock('../sessions/native-session-list', () => ({ useNativeSessionList: () => ({ value: [], failed: false }), refreshSessionLists: vi.fn() }))
vi.mock('../sessions/TaskComposer', () => ({ TaskComposer: () => <div data-testid="task-composer" /> }))
vi.mock('../files/FileBrowser', () => ({ default: () => <div data-testid="file-browser" /> }))

beforeEach(() => {
  apiMock.mockReset()
  history.replaceState(null, '', '#/projects/notes')
  window.matchMedia = vi.fn().mockImplementation(() => ({
    matches: false,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
})

afterEach(() => { cleanup() })

function mountProjects(props: Partial<React.ComponentProps<typeof Projects>> = {}) {
  const store = new WorkspaceStateStore()
  const scope = store.scope('page', 'projects')
  const wrapper = ({ children }: { children: ReactNode }) => (
    <I18nProvider>
      <WorkspaceStateProvider store={store}>
        <ViewStateProvider scope={scope}>{children}</ViewStateProvider>
      </WorkspaceStateProvider>
    </I18nProvider>
  )
  return render(
    <Projects
      openTerm={vi.fn()}
      closeTerm={vi.fn()}
      initialKey="notes"
      {...props}
    />,
    { wrapper },
  )
}

it('exposes the Teams tab and Start dropdown team/OKR actions on non-git projects and renders project Swarm v2 teams', async () => {
  const nonGitProject = {
    key: 'notes',
    name: 'Design Notes',
    dir: '/tmp/notes',
    git: false,
    sessions: 0,
    unfinished: 0,
    races: 0,
  }
  const v2Teams = [
    {
      id: 'sw-okr-1',
      name: 'Growth Team',
      projectId: 'notes',
      projectDir: '/tmp/notes',
      paused: false,
      archived: false,
      createdMs: 1_700_000_000_000,
      updatedMs: 1_700_000_100_000,
      memberCount: 4,
      workingCount: 2,
    },
    {
      id: 'sw-plain-2',
      name: 'Research Squad',
      projectId: 'notes',
      projectDir: '/tmp/notes',
      paused: true,
      archived: false,
      createdMs: 1_700_000_000_000,
      updatedMs: 1_700_000_050_000,
      memberCount: 2,
      workingCount: 0,
    },
  ]

  apiMock.mockImplementation(async (_method: string, path: string) => {
    if (path === '/projects') return { data: { projects: [nonGitProject], loose: [] } }
    if (path.startsWith('/v2/swarms')) return { data: v2Teams }
    if (path === '/sessions?tree=1') return []
    if (path === '/sessions/annotations') return { data: {} }
    return { data: [] }
  })

  mountProjects({
    projectSwarms: [{ projectId: 'notes', id: 'sw-okr-1', name: 'Growth Team', state: 'running', pending: 0 }],
    projectOkrIds: new Set(['notes']),
    projectV2Swarms: v2Teams,
  })

  await screen.findByText('Design Notes')

  // Teams tab is available even on a non-git project and shows count 2
  const teamsTab = screen.getByRole('button', { name: /团队|Teams/ })
  expect(teamsTab.textContent).toContain('2')
  fireEvent.click(teamsTab)

  expect(await screen.findByText('Growth Team')).toBeTruthy()
  expect(screen.getByText('Research Squad')).toBeTruthy()
  expect(screen.getByText(/^(OKR 团队|OKR team)$/)).toBeTruthy()
  expect(screen.getByText(/^(普通团队|Team)$/)).toBeTruthy()

  // Clicking standalone team navigates to #/swarm/<id>
  fireEvent.click(screen.getByText('Research Squad'))
  expect(location.hash).toBe('#/swarm/sw-plain-2')

  // Clicking OKR-bound team navigates to #/projects/notes/okr/swarm
  fireEvent.click(screen.getByText('Growth Team'))
  expect(location.hash).toBe('#/projects/notes/okr/swarm')
})

it('shows empty-state team and OKR creation CTAs and routes unconfigured OKR tab to ?build=1', async () => {
  const nonGitProject = {
    key: 'notes',
    name: 'Blank Project',
    dir: '/tmp/blank',
    git: false,
    sessions: 0,
    unfinished: 0,
    races: 0,
  }
  apiMock.mockImplementation(async (_method: string, path: string) => {
    if (path === '/projects') return { data: { projects: [nonGitProject], loose: [] } }
    if (path.startsWith('/v2/swarms')) return { data: [] }
    if (path === '/sessions?tree=1') return []
    if (path === '/sessions/annotations') return { data: {} }
    return { data: [] }
  })

  mountProjects({ projectOkrIds: new Set(), projectV2Swarms: [] })

  await screen.findByText('Blank Project')

  // Clicking OKR tab when unconfigured navigates to ?build=1
  fireEvent.click(screen.getByRole('button', { name: 'OKR' }))
  expect(location.hash).toBe('#/projects/notes/okr?build=1')

  // Teams tab shows empty state with New team & New OKR buttons
  fireEvent.click(screen.getByRole('button', { name: /团队|Teams/ }))
  const newTeamButtons = await screen.findAllByRole('button', { name: /新建团队|New team/ })
  fireEvent.click(newTeamButtons[0])
  await waitFor(() => expect(location.hash).toBe('#/projects/notes/team/new'))
})
