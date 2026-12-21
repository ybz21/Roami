// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../i18n'
import ProjectCreateForm from './ProjectCreateForm'

const mockApi = vi.hoisted(() => ({
  createSwarmV2: vi.fn(),
  sendSwarmV2Message: vi.fn(),
}))

vi.mock('../components/sessions/TaskComposer', () => ({
  TaskComposer: ({ dir, projectId }: { dir: string; projectId?: string }) => (
    <div data-testid="task-composer" data-dir={dir} data-project-id={projectId || ''} />
  ),
}))

vi.mock('../components/swarm/swarm-v2-models', () => ({
  executorFullLabel: (k: string) => k,
  useSwarmV2GatewayCatalog: () => ({
    loading: false,
    modelsForExecutor: () => [{ value: 'claude-sonnet', label: 'claude-sonnet' }],
  }),
}))

vi.mock('../components/swarm/swarm-v2-api', async original => ({
  ...await original<typeof import('../components/swarm/swarm-v2-api')>(),
  createSwarmV2: (...args: unknown[]) => mockApi.createSwarmV2(...args),
  sendSwarmV2Message: (...args: unknown[]) => mockApi.sendSwarmV2Message(...args),
}))

const projects = [
  { key: 'roami', name: 'Roami', dir: '/repo/roami', git: true },
  { key: 'okr-proj', name: 'OKR Project', dir: '/repo/okr', git: true },
]

beforeEach(() => {
  mockApi.createSwarmV2.mockReset().mockResolvedValue({
    swarm: { id: 'sw-created-1', name: 'Created Team', projectId: 'roami', projectDir: '/repo/roami' },
    members: [{ id: 'mem-main', name: 'Main', role: 'main' }],
  })
  mockApi.sendSwarmV2Message.mockReset().mockResolvedValue({})
})

afterEach(cleanup)

describe('ProjectCreateForm', () => {
  it('defaults to the New Session tab and renders TaskComposer for the selected project', () => {
    render(
      <I18nProvider>
        <ProjectCreateForm
          projects={projects}
          dir="/repo/roami"
          onChangeDir={vi.fn()}
          projectOkrIds={new Set(['okr-proj'])}
          isMobile={false}
          openTerm={vi.fn()}
          onRefreshDirectory={vi.fn()}
          onNavigate={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    )

    expect(screen.getByRole('tab', { name: /新建会话|New session/ }).getAttribute('aria-selected')).toBe('true')
    expect(screen.getByRole('tab', { name: /新建团队|New team/ }).getAttribute('aria-selected')).toBe('false')
    expect(screen.getByRole('tab', { name: /新建 OKR|New OKR/ }).getAttribute('aria-selected')).toBe('false')
    const composer = screen.getByTestId('task-composer')
    expect(composer.getAttribute('data-dir')).toBe('/repo/roami')
    expect(composer.getAttribute('data-project-id')).toBe('roami')
  })

  it('creates a Swarm v2 team from the New Team tab and navigates to the new swarm', async () => {
    const onNavigate = vi.fn()
    const onClose = vi.fn()
    const onRefreshDirectory = vi.fn()

    render(
      <I18nProvider>
        <ProjectCreateForm
          projects={projects}
          dir="/repo/roami"
          onChangeDir={vi.fn()}
          projectOkrIds={new Set(['okr-proj'])}
          isMobile={false}
          openTerm={vi.fn()}
          onRefreshDirectory={onRefreshDirectory}
          onNavigate={onNavigate}
          onClose={onClose}
        />
      </I18nProvider>,
    )

    fireEvent.click(screen.getByRole('tab', { name: /新建团队|New team/ }))
    const textarea = screen.getByRole('textbox', { name: /用一句话|Describe the team/ })
    fireEvent.change(textarea, { target: { value: 'Build a release team' } })
    fireEvent.click(screen.getByRole('button', { name: /开始搭建|Start building/ }))

    await waitFor(() => expect(mockApi.createSwarmV2).toHaveBeenCalledWith(expect.objectContaining({
      projectId: 'roami',
      projectDir: '/repo/roami',
    })))
    await waitFor(() => expect(mockApi.sendSwarmV2Message).toHaveBeenCalledWith('sw-created-1', expect.objectContaining({
      recipientMemberId: 'mem-main',
      body: expect.stringContaining('Build a release team'),
    })))
    expect(onRefreshDirectory).toHaveBeenCalled()
    expect(onClose).toHaveBeenCalled()
    expect(onNavigate).toHaveBeenCalledWith('swarm/sw-created-1')
  })

  it('creates an OKR Swarm from the New OKR tab for an unconfigured project and opens the OKR builder', async () => {
    const onNavigate = vi.fn()
    const onClose = vi.fn()

    render(
      <I18nProvider>
        <ProjectCreateForm
          projects={projects}
          dir="/repo/roami"
          onChangeDir={vi.fn()}
          projectOkrIds={new Set(['okr-proj'])}
          isMobile={false}
          openTerm={vi.fn()}
          onRefreshDirectory={vi.fn()}
          onNavigate={onNavigate}
          onClose={onClose}
        />
      </I18nProvider>,
    )

    fireEvent.click(screen.getByRole('tab', { name: /新建 OKR|New OKR/ }))
    const textarea = screen.getByRole('textbox', { name: /目标|objective|OKR/i })
    fireEvent.change(textarea, { target: { value: 'Grow GitHub stars to 2000' } })
    fireEvent.click(screen.getByRole('button', { name: /开始搭建|Start building/ }))

    await waitFor(() => expect(mockApi.createSwarmV2).toHaveBeenCalledWith(expect.objectContaining({
      projectId: 'roami',
      projectDir: '/repo/roami',
    })))
    await waitFor(() => expect(mockApi.sendSwarmV2Message).toHaveBeenCalledWith('sw-created-1', expect.objectContaining({
      recipientMemberId: 'mem-main',
      body: expect.stringContaining('OKR Swarm'),
    })))
    expect(onClose).toHaveBeenCalled()
    expect(onNavigate).toHaveBeenCalledWith('projects/roami/okr?build=1&swarm=sw-created-1')
  })

  it('offers to open the existing OKR when the selected project already has one', () => {
    const onNavigate = vi.fn()
    const onClose = vi.fn()

    render(
      <I18nProvider>
        <ProjectCreateForm
          projects={projects}
          dir="/repo/okr"
          onChangeDir={vi.fn()}
          projectOkrIds={new Set(['okr-proj'])}
          isMobile={false}
          openTerm={vi.fn()}
          onRefreshDirectory={vi.fn()}
          onNavigate={onNavigate}
          onClose={onClose}
        />
      </I18nProvider>,
    )

    fireEvent.click(screen.getByRole('tab', { name: /新建 OKR|New OKR/ }))
    fireEvent.click(screen.getByRole('button', { name: /打开 OKR|Open OKR/ }))
    expect(onClose).toHaveBeenCalled()
    expect(onNavigate).toHaveBeenCalledWith('projects/okr-proj/okr')
  })
})
