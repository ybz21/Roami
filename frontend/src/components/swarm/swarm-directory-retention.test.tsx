// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'
import { PageActivityProvider } from '../../page-activity'
import Swarm from './Swarm'
import type { SwarmSnapshot } from './swarm-protocol'

const test = vi.hoisted(() => ({ load: vi.fn() }))
vi.mock('./swarm-directory', async importOriginal => ({
  ...(await importOriginal<typeof import('./swarm-directory')>()),
  loadSwarmDirectory: test.load,
}))
vi.mock('./ManagedSwarm', () => ({ default: () => <div data-testid="managed" /> }))
vi.mock('./NewSwarmModal', () => ({ NewSwarmModal: () => null }))
vi.mock('../../layout', () => ({ useLayout: () => ({ phone: false }) }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('antd', () => ({
  Button: ({ children, ...props }: { children: ReactNode }) => <button type="button" {...props}>{children}</button>,
  Select: () => <select aria-label="filter" />,
  Spin: () => <span>loading</span>,
}))

const id = 'sw-' + 'a'.repeat(32)
const team: SwarmSnapshot = {
  id, name: 'Retained team', goal: 'Goal', mainConversationId: 'main', revision: 1, sequence: 1,
  paused: false, archived: false, state: 'running', target: {}, work: [], posts: [], mainMessages: [],
}
afterEach(cleanup)

it('retains the directory instead of flashing a spinner when the tab returns', async () => {
  test.load.mockResolvedValue([team])
  const view = (active: boolean) => <PageActivityProvider active={active}><Swarm openTerm={vi.fn()} onNav={vi.fn()} /></PageActivityProvider>
  const rendered = render(view(true))
  expect(await screen.findByText('Retained team')).toBeTruthy()
  rendered.rerender(view(false))
  expect(screen.getByText('Retained team')).toBeTruthy()
  expect(screen.queryByText('loading')).toBeNull()
  rendered.rerender(view(true))
  await waitFor(() => expect(test.load).toHaveBeenCalledTimes(2))
  expect(screen.getByText('Retained team')).toBeTruthy()
})