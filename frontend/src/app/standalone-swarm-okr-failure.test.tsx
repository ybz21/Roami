// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import AppRoutes from './AppRoutes'
import { useAppRoute } from './useAppRoute'
import { useProjectDirectory } from './useProjectDirectory'

const state = vi.hoisted(() => ({ api: vi.fn() }))
vi.mock('../api', () => ({
  api: state.api,
  openEventStream: async () => new Response(new ReadableStream<Uint8Array>({ start(controller) { controller.close() } })),
}))
vi.mock('../layout', () => ({ useLayout: () => ({ phone: false, size: 'large', pointer: 'fine' }) }))
vi.mock('../i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: 'en-US' }) }))
vi.mock('../components/sessions/native-session-list', () => ({ useNativeSessionList: () => ({ value: [] }) }))
vi.mock('../components/projects/Projects', () => ({ default: () => <div data-testid="projects" /> }))
vi.mock('../components/mobile/MobileSessions', () => ({ default: () => <div data-testid="mobile-projects" /> }))
vi.mock('../components/projects/okr/OkrProjects', () => ({ default: () => <div data-testid="okr-projects" /> }))
vi.mock('../components/projects/okr/ProjectOkr', () => ({ default: () => <div data-testid="okr" /> }))
vi.mock('../components/swarm/SwarmStudio', () => ({ default: () => <div data-testid="studio" /> }))
vi.mock('../components/agent/native/NativeConversation', () => ({ default: () => <div data-testid="conversation" /> }))

const swarmId = 'sw-' + 'c'.repeat(32)
const snapshot = {
  id: swarmId, name: 'Independent team', goal: 'Run on its own', mainConversationId: 'main',
  revision: 1, sequence: 1, paused: false, archived: false, state: 'running',
  scope: { kind: 'general' }, target: {}, work: [], posts: [], mainMessages: [],
}
beforeEach(() => {
  history.replaceState(null, '', '#/swarm/' + swarmId)
  window.matchMedia = vi.fn().mockImplementation(() => ({ matches: false, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn() }))
  window.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver
  state.api.mockImplementation(async (_method: string, path: string) => {
    if (path === '/okr') throw new Error('HTTP 500')
    if (path === '/agent/swarms') return { data: [{ ...snapshot }] }
    if (path === '/agent/swarms/' + swarmId) return { data: { ...snapshot } }
    if (path === '/agent/model-gateway/models') return { data: { models: [{ id: 'free', name: 'Free', configured: true, enabled: true, pricing: 'confirmed-free' }, { id: 'vision', name: 'Vision', configured: true, enabled: true, pricing: 'confirmed-free' }] } }
    if (path.startsWith('/agent/conversations/main/execution')) return { data: { conversationId: 'main', executor: 'claude', model: 'free', generation: 1 } }
    if (path.startsWith('/agent/conversations/main/messages')) return { data: { conversation: { id: 'main', title: 'Main', active_branch_id: 'branch', updated_ms: 0 }, branchId: 'branch', messages: [], turns: [], snapshotCursor: 0 } }
    return { data: {} }
  })
})
afterEach(() => { cleanup(); state.api.mockReset() })

function RoutedPage() {
  const routing = useAppRoute()
  const directory = useProjectDirectory(false, '')
  return <AppRoutes routing={routing} isMobile={false} active={null} projects={[]} projectDirectory={{
    loaded: directory.projectsLoaded, error: directory.projectsError, retry: directory.refresh,
    projectSwarms: directory.projectSwarms, projectSwarmsError: directory.projectSwarmsError,
    managedSwarmSessions: directory.managedSwarmSessions,
  }} actions={{ openTerm: vi.fn(), closeTerm: vi.fn(), newTerminalAt: vi.fn(), newTask: vi.fn(), openProject: vi.fn(), logout: vi.fn() }} mobileProject={null} mobileSearchNonce={0} mobileActionsHost={null} agent={{ node: null, inbox: { conversations: [], refresh: vi.fn() } as any, open: false, notifications: vi.fn() }} />
}

it('keeps an independent team route usable when the OKR directory returns 500', async () => {
  render(<RoutedPage />)
  expect(await screen.findByText('Independent team')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'swarm.settings.title' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(location.hash).toBe('#/swarm/' + swarmId)
})

it('offers Main and Review model settings on the independent team route', async () => {
  render(<RoutedPage />)
  const team = await screen.findByText('Independent team')
  expect(team).toBeTruthy()
  screen.getByRole('button', { name: 'swarm.workspace.memberSettings' }).click()
  expect(await screen.findByRole('combobox', { name: 'swarm.conversation.main' })).toBeTruthy()
  expect(screen.getByRole('combobox', { name: 'swarm.settings.review' })).toBeTruthy()
  expect(state.api.mock.calls.some(call => call[1]?.includes('/projects/' + swarmId + '/okr'))).toBe(false)
})
