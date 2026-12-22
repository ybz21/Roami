// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import AgentReminders from './AgentReminders'
import { api } from '../../../api'

vi.mock('../../../api', () => ({ api: vi.fn() }))
vi.mock('../../../i18n', () => ({
  useI18n: () => ({
    t: (key: string, args?: Record<string, string | number>) =>
      args && 'count' in args ? `${key}:${args.count}` : key,
    locale: 'en-US',
  }),
}))

afterEach(() => { cleanup(); vi.resetAllMocks() })

const baseSpec = { dailyAt: null, timezone: 'UTC' }

it('shows active reminders and collapses finished or cancelled reminders by default', async () => {
  vi.mocked(api).mockResolvedValue({
    data: [
      { id: 'r1', conversationId: 'main', enabled: true, nextDueMs: 1800000000000, spec: { ...baseSpec, text: 'Standup reminder' } },
      { id: 'r2', conversationId: 'main', enabled: false, nextDueMs: null, spec: { ...baseSpec, text: 'Cancelled reminder' } },
      { id: 'r3', conversationId: 'main', enabled: true, nextDueMs: null, spec: { ...baseSpec, text: 'Finished reminder' } },
    ],
  })
  render(<AgentReminders conversationId="main" select={vi.fn()} />)
  expect(await screen.findByText('Standup reminder')).toBeTruthy()
  expect(screen.queryByText('Cancelled reminder')).toBeNull()
  expect(screen.queryByText('Finished reminder')).toBeNull()

  const toggle = screen.getByRole('button', { name: 'agent.notification.inactiveReminders:2' })
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(toggle)
  expect(toggle.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByText('Cancelled reminder')).toBeTruthy()
  expect(screen.getByText('Finished reminder')).toBeTruthy()
  expect(screen.getAllByRole('button', { name: 'agent.notification.cancelReminder' })).toHaveLength(1)

  fireEvent.click(toggle)
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByText('Cancelled reminder')).toBeNull()
})

it('hides the collapsed toggle when there are no inactive reminders', async () => {
  vi.mocked(api).mockResolvedValue({
    data: [
      { id: 'r1', conversationId: 'main', enabled: true, nextDueMs: 1800000000000, spec: { ...baseSpec, text: 'Only active reminder' } },
    ],
  })
  render(<AgentReminders conversationId="main" select={vi.fn()} />)
  expect(await screen.findByText('Only active reminder')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /agent\.notification\.inactiveReminders/ })).toBeNull()
})

it('shows the empty state when there are no reminders', async () => {
  vi.mocked(api).mockResolvedValue({ data: [] })
  render(<AgentReminders conversationId="main" select={vi.fn()} />)
  expect(await screen.findByText('agent.notification.noReminders')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /agent\.notification\.inactiveReminders/ })).toBeNull()
})

it('renders nothing when hideWhenEmpty is enabled and there are no reminders', async () => {
  vi.mocked(api).mockResolvedValue({ data: [] })
  const { container } = render(<AgentReminders conversationId="main" select={vi.fn()} hideWhenEmpty heading="Reminders" />)
  await vi.waitFor(() => expect(api).toHaveBeenCalled())
  expect(container.innerHTML).toBe('')
})

it('renders a section heading when heading is provided and reminders exist', async () => {
  vi.mocked(api).mockResolvedValue({
    data: [
      { id: 'r1', conversationId: 'main', enabled: true, nextDueMs: 1800000000000, spec: { ...baseSpec, text: 'Morning brief' } },
    ],
  })
  render(<AgentReminders conversationId="main" select={vi.fn()} hideWhenEmpty heading="Reminders" />)
  expect(await screen.findByRole('heading', { name: 'Reminders' })).toBeTruthy()
  expect(screen.getByText('Morning brief')).toBeTruthy()
})
