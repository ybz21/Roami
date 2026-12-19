// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'
import OkrBuildWorkspace from './OkrBuildWorkspace'
import { emptyConfiguration, type Workspace } from './okr-workspace'
const layout = vi.hoisted(() => ({ phone: false }))
vi.mock('../../../layout', () => ({ useLayout: () => layout }))
vi.mock('../../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('./OkrMainChat', () => ({ default: ({ projectId, onUpdated }: { projectId: string; onUpdated: () => void }) => <div data-testid="main" data-project={projectId}><textarea aria-label="draft" defaultValue="saved input" /><button onClick={onUpdated}>Updated</button></div> }))
vi.mock('./OkrGoalMap', () => ({ default: ({ workspace }: { workspace: Workspace }) => <div data-testid="okr-goal-map">{workspace.objective}</div> }))
vi.mock('./OkrDashboard', () => ({ default: () => <div data-testid="okr-dashboard">Dashboard</div> }))
vi.mock('./OkrProjectFiles', () => ({ default: () => <div>Files</div> }))
vi.mock('../../swarm/SwarmBuilderWorkspace', () => ({
  default: ({
    swarmId,
    extraSteps = [],
    extraTabs = [],
  }: {
    swarmId?: string
    extraSteps?: { id: string; label: string }[]
    extraTabs?: { id: string; label: string; content: ReactNode }[]
  }) => (
    <div data-testid="swarm-builder-workspace" data-swarm-id={swarmId || ''}>
      <div data-testid="extra-steps">{extraSteps.map(s => s.label).join('|')}</div>
      <div data-testid="extra-tabs">{extraTabs.map(tab => tab.label).join('|')}</div>
      {extraTabs.map(tab => <div key={tab.id}>{tab.content}</div>)}
    </div>
  ),
}))
afterEach(() => { cleanup(); layout.phone = false })
const props = { projectId: 'original-project', projectDir: '/project', draft: emptyConfiguration(), workspace: null, activeSwarmMode: 'legacy' as const, onSession: vi.fn(), onUpdated: vi.fn(), onClose: vi.fn() }
it('does not add a second back bar inside the builder', () => {
  render(<OkrBuildWorkspace {...props} />)
  expect(screen.queryByRole('button', { name: 'okr.builder.back' })).toBeNull()
  expect(screen.getByLabelText('okr.builder.title')).toBeTruthy()
})
it('opens the original project Main without dispatching tasks, preserves chat when preview closes and updates the saved plan', () => {
  window.matchMedia = vi.fn().mockReturnValue({ matches: false, addListener() {}, removeListener() {} })
  const updated = vi.fn()
  const page = render(<OkrBuildWorkspace {...props} onUpdated={updated} />)
  const main = screen.getByTestId('main')
  expect(main.getAttribute('data-project')).toBe('original-project')
  fireEvent.change(screen.getByLabelText('draft'), { target: { value: 'unfinished' } })
  fireEvent.click(screen.getByRole('button', { name: 'okr.builder.hidePreview' }))
  expect(screen.queryByRole('complementary')).toBeNull()
  expect(screen.getByLabelText('draft')).toHaveProperty('value', 'unfinished')
  fireEvent.click(screen.getByRole('button', { name: 'okr.builder.showPreview' }))
  fireEvent.click(screen.getByRole('button', { name: 'Updated' }))
  expect(updated).toHaveBeenCalledOnce()
  page.rerender(<OkrBuildWorkspace {...props} onUpdated={updated} workspace={{ ...emptyConfiguration(), projectId: 'original-project', revision: 2, objective: 'Saved goal', observations: [], reviews: [], updatedAt: '' }} />)
  expect(screen.getByText('Saved goal')).toBeTruthy()
  expect(screen.getByTestId('main')).toBe(main)
})
it('keeps the same Main and input mounted while phone preview is open', () => {
  layout.phone = true
  render(<OkrBuildWorkspace {...props} />)
  const main = screen.getByTestId('main')
  fireEvent.click(screen.getByRole('button', { name: 'okr.builder.preview' }))
  expect(main.closest('[hidden]')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'okr.builder.chat' }))
  expect(screen.getByTestId('main')).toBe(main)
  expect(screen.getByLabelText('draft')).toHaveProperty('value', 'saved input')
})
it('mounts SwarmBuilderWorkspace with OKR steps and tabs for v2 Swarm (not legacy OkrMainChat)', () => {
  const workspace: Workspace = {
    ...emptyConfiguration(),
    projectId: 'original-project',
    swarm: 'sw-v2-99',
    revision: 5,
    objective: 'Ship v2 OKR',
    observations: [],
    reviews: [],
    updatedAt: '',
  }
  render(<OkrBuildWorkspace {...props} workspace={workspace} activeSwarmMode="v2" />)
  const builder = screen.getByTestId('swarm-builder-workspace')
  expect(builder.getAttribute('data-swarm-id')).toBe('sw-v2-99')
  expect(screen.queryByTestId('main')).toBeNull()
  expect(screen.getByTestId('extra-steps').textContent).toBe('okr.builder.step.okr|okr.builder.step.dashboard')
  expect(screen.getByTestId('extra-tabs').textContent).toBe('okr.tab.okr|okr.tab.dashboard')
  expect(screen.getByTestId('okr-goal-map').textContent).toBe('Ship v2 OKR')
})
it('mounts SwarmBuilderWorkspace in 0->1 mode when activeSwarmMode is none', () => {
  render(<OkrBuildWorkspace {...props} workspace={null} activeSwarmMode="none" />)
  const builder = screen.getByTestId('swarm-builder-workspace')
  expect(builder.getAttribute('data-swarm-id')).toBe('')
  expect(screen.queryByTestId('main')).toBeNull()
})
