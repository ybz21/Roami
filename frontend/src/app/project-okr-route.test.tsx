// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import AppRoutes from './AppRoutes'
import { useAppRoute } from './useAppRoute'
import { useProjectDirectory } from './useProjectDirectory'

const { layout, api, sessionList } = vi.hoisted(() => ({ layout: { size: 'large' }, api: vi.fn(), sessionList: { value: [] } }))
vi.mock('../api', () => ({ api }))
vi.mock('../layout', () => ({ useLayout: () => layout }))
vi.mock('../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../components/sessions/native-session-list', () => ({ useNativeSessionList: () => sessionList }))
vi.mock('../components/projects/Projects', () => ({ default: ({ projectSwarms, managedSwarmSessions }: { projectSwarms?: unknown[]; managedSwarmSessions?: ReadonlySet<string> }) =>
  <div data-testid="project-home" data-swarms={projectSwarms?.length} data-managed={Array.from(managedSwarmSessions ?? []).join(',')} /> }))
vi.mock('../components/mobile/MobileSessions', () => ({ default: () => <div data-testid="mobile-projects" /> }))
vi.mock('../components/projects/okr/OkrProjects', () => ({ default: () => <div data-testid="okr-projects" /> }))
vi.mock('../components/projects/okr/ProjectOkr', () => ({ default: ({ projectId, openSwarm }: { projectId: string; openSwarm?: boolean }) => { const [initial] = useState(projectId); return <div data-testid="okr" data-project={projectId} data-initial-project={initial} data-open-swarm={openSwarm} /> } }))
vi.mock('../components/swarm/Swarm', () => ({ default: ({ initialSwarm }: { initialSwarm: string }) => <div data-testid="standalone-swarm" data-swarm={initialSwarm} /> }))
vi.mock('../components/swarm/SwarmBuilderWorkspace', () => ({ default: ({ projectId, projectName, projectDir, onBack, onEnterTeam }: { projectId?: string; projectName?: string; projectDir?: string; onBack?: () => void; onEnterTeam?: (id: string) => void }) => (
  <div data-testid="team-builder" data-project={projectId} data-name={projectName} data-dir={projectDir}>
    <button type="button" onClick={onBack}>Back</button>
    <button type="button" onClick={() => onEnterTeam?.('sw-created')}>Enter</button>
  </div>
) }))
afterEach(() => { cleanup(); api.mockReset() })

function RoutedPage({ projectDirectory }: { projectDirectory?: React.ComponentProps<typeof AppRoutes>['projectDirectory'] }) {
  const routing = useAppRoute()
  return <AppRoutes routing={routing} isMobile={layout.size === 'compact'} active={null} projects={[]} projectDirectory={projectDirectory} actions={{ openTerm: vi.fn(), closeTerm: vi.fn(), newTerminalAt: vi.fn(), newTask: vi.fn(), openProject: vi.fn(), logout: vi.fn() }} mobileProject={null} mobileSearchNonce={0} mobileActionsHost={null} agent={{ node: null, inbox: { conversations: [], refresh: vi.fn() } as any, open: false, notifications: vi.fn() }} />
}

function ProjectDirectoryPage() {
  const directory = useProjectDirectory(false, '')
  return <RoutedPage projectDirectory={{ loaded: directory.projectsLoaded, error: directory.projectsError,
    retry: directory.refresh, projectSwarms: directory.projectSwarms, projectSwarmsError: directory.projectSwarmsError, managedSwarmSessions: directory.managedSwarmSessions }} />
}
it.each(['large', 'compact'])('routes the OKR URL to the same stable project on %s', async size => {
  layout.size = size
  history.replaceState(null, '', '#/projects/stable%20project/okr?node=remote')
  render(<RoutedPage />)
  expect((await screen.findByTestId('okr')).getAttribute('data-project')).toBe('stable project')
  expect(screen.queryByTestId('project-home')).toBeNull()
  expect(screen.queryByTestId('mobile-projects')).toBeNull()
})

it('remounts project-owned drafts when navigating directly between OKR projects', async () => {
  layout.size = 'large'
  history.replaceState(null, '', '#/projects/first/okr')
  render(<RoutedPage />)
  expect((await screen.findByTestId('okr')).getAttribute('data-initial-project')).toBe('first')
  history.replaceState(null, '', '#/projects/second/okr')
  fireEvent(window, new HashChangeEvent('hashchange'))
  await waitFor(() => expect(screen.getByTestId('okr').getAttribute('data-initial-project')).toBe('second'))
})

it.each(['large', 'compact'])('opens the sidebar OKR destination and its project links on %s', async size => {
  layout.size = size
  history.replaceState(null, '', '#/okr?node=remote')
  render(<RoutedPage />)
  expect(await screen.findByTestId('okr-projects')).toBeTruthy()
  history.replaceState(null, '', '#/okr/stable%20project?node=remote')
  fireEvent(window, new HashChangeEvent('hashchange'))
  await waitFor(() => expect(screen.getByTestId('okr').getAttribute('data-project')).toBe('stable project'))
  expect(screen.queryByTestId('okr-projects')).toBeNull()
})

it('keeps a project-bound swarm bound when /okr fails on first load', async () => {
  const swarmId = 'sw-' + 'a'.repeat(32), projectId = 'promotion'
  api.mockImplementation(async (_method, path) => {
    if (path === '/okr') throw new Error('HTTP 500')
    if (path === '/agent/swarms') return { data: [{ id: swarmId, target: { kind: 'project', projectId }, scope: { kind: 'project', projectId }, work: [], sessionIds: [], name: 'Promotion', state: 'blocked' }] }
    return { data: {} }
  })
  history.replaceState(null, '', '#/swarm/' + swarmId + '?node=remote')
  render(<ProjectDirectoryPage />)
  const project = await screen.findByTestId('okr')
  expect(project.getAttribute('data-open-swarm')).toBe('true')
  expect(project.getAttribute('data-project')).toBe(projectId)
  expect(location.hash).toBe('#/projects/promotion/okr/swarm?node=remote')
  expect(screen.queryByRole('alert')).toBeNull()
})

it('opens an independent swarm even when /okr returns 500', async () => {
  const swarmId = 'sw-' + 'c'.repeat(32)
  api.mockImplementation(async (_method, path) => {
    if (path === '/okr') throw new Error('HTTP 500')
    return { data: path === '/agent/swarms' ? [{ id: swarmId, target: {} }] : {} }
  })
  history.replaceState(null, '', '#/swarm/' + swarmId + '?node=remote')
  render(<ProjectDirectoryPage />)
  expect((await screen.findByTestId('standalone-swarm')).getAttribute('data-swarm')).toBe(swarmId)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(location.hash).toBe('#/swarm/' + swarmId + '?node=remote')
})

it('keeps the standalone route usable when the swarm directory fails', async () => {
  const swarmId = 'sw-' + 'a'.repeat(32)
  api.mockImplementation(async (_method, path) => {
    if (path === '/agent/swarms') throw new Error('HTTP 503')
    return { data: {} }
  })
  history.replaceState(null, '', '#/swarm/' + swarmId + '?node=remote')
  render(<ProjectDirectoryPage />)
  expect((await screen.findByTestId('standalone-swarm')).getAttribute('data-swarm')).toBe(swarmId)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(location.hash).toBe('#/swarm/' + swarmId + '?node=remote')
})

it('opens a standalone swarm when both successful directories show no project binding', async () => {
  const swarmId = 'sw-' + 'b'.repeat(32)
  api.mockImplementation(async (_method, path) => ({
    data: path === '/okr' ? [] : path === '/agent/swarms' ? [{ id: swarmId, target: {} }] : {},
  }))
  history.replaceState(null, '', '#/swarm/' + swarmId)
  render(<ProjectDirectoryPage />)
  expect((await screen.findByTestId('standalone-swarm')).getAttribute('data-swarm')).toBe(swarmId)
  expect(screen.queryByRole('alert')).toBeNull()
})

it('keeps swarm sessions identified when the OKR directory cannot confirm a project entry', async () => {
  layout.size = 'large'
  history.replaceState(null, '', '#/projects')
  api.mockImplementation(async (_method, path) => {
    if (path === '/okr') throw new Error('HTTP 503')
    return { data: path === '/agent/swarms'
      ? [{ id: 'team', target: { projectId: 'promotion' }, archived: false, sessionIds: ['main', 'current', 'past'], work: [] }]
      : {} }
  })
  render(<ProjectDirectoryPage />)
  const project = await screen.findByTestId('project-home')
  await waitFor(() => expect(project.getAttribute('data-managed')).toBe('main,current,past'))
  expect(project.getAttribute('data-swarms')).toBe('1')
})

it('routes #/projects/<key>/team/new to SwarmBuilderWorkspace pre-bound to the project', async () => {
  layout.size = 'large'
  history.replaceState(null, '', '#/projects/my-proj/team/new?node=remote')
  function RoutedWithProject() {
    const routing = useAppRoute()
    return <AppRoutes routing={routing} isMobile={false} active={null} projects={[{ key: 'my-proj', name: 'My Project', dir: '/repo/my-proj', needs: 0, tasks: [] }]} actions={{ openTerm: vi.fn(), closeTerm: vi.fn(), newTerminalAt: vi.fn(), newTask: vi.fn(), openProject: vi.fn(), logout: vi.fn() }} mobileProject={null} mobileSearchNonce={0} mobileActionsHost={null} agent={{ node: null, inbox: { conversations: [], refresh: vi.fn() } as any, open: false, notifications: vi.fn() }} />
  }
  render(<RoutedWithProject />)
  const builder = await screen.findByTestId('team-builder')
  expect(builder.getAttribute('data-project')).toBe('my-proj')
  expect(builder.getAttribute('data-name')).toBe('My Project')
  expect(builder.getAttribute('data-dir')).toBe('/repo/my-proj')
  fireEvent.click(screen.getByRole('button', { name: 'Enter' }))
  expect(location.hash).toBe('#/swarm/sw-created?node=remote')
})
