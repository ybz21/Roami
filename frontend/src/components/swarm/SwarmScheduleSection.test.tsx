// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { WorkspaceStateStore } from '../../workspace-state'
import SwarmScheduleSection from './SwarmScheduleSection'
import type { SwarmSchedule } from './swarm-pulse'

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../i18n', () => ({
  useI18n: () => ({
    t: (key: string, vars?: { time: string; slot: string }) =>
      key === 'swarm.schedule.namedTime' && vars ? vars.time + ' (' + vars.slot + ')' : key,
    locale: 'en-US',
  }),
}))

const schedule: SwarmSchedule = {
  enabled: true,
  timezone: 'Asia/Shanghai',
  pulseIntervalMs: 900_000,
  slots: [
    { slot: 'morning', dailyAt: '09:00', weekdays: [1, 2, 3, 4, 5], guidance: 'Check publishing queue.' },
    { slot: 'afternoon', dailyAt: '15:00', weekdays: [1, 2, 3, 4, 5] },
  ],
  slotsCount: 2,
  quietHours: { start: '23:00', end: '08:00' },
  nextSlot: 'morning',
  nextDueMs: Date.parse('2026-12-08T09:00:00+08:00'),
  lastFiredMs: Date.parse('2026-12-07T15:00:00+08:00'),
  lastFiredSlot: 'afternoon',
  lastOutcome: 'coalesced',
  configEpoch: 3,
}

const scheduleButton = (name: string) => screen.getByRole('button', { name })
const scheduleField = <T extends HTMLElement>(name: string) => screen.getByLabelText<T>('swarm.schedule.' + name)

beforeEach(() => {
  vi.mocked(api).mockReset().mockResolvedValue({ data: { status: 'ok' } })
})
afterEach(() => {
  cleanup()
})

it('shows cadence status, times, quiet hours and the latest outcome', () => {
  render(<SwarmScheduleSection path="/agent/swarms/sw-team" schedule={schedule} disabled={false} refresh={vi.fn()} />)
  expect(screen.getByText('swarm.schedule.enabled')).toBeTruthy()
  expect(screen.getByText('Asia/Shanghai')).toBeTruthy()
  expect(screen.getByText('09:00 · 15:00')).toBeTruthy()
  expect(screen.getByText('23:00–08:00')).toBeTruthy()
  expect(screen.getByText(/Dec 8, 2026.*9:00 AM.*morning/)).toBeTruthy()
  expect(screen.getByText(/afternoon.*swarm.schedule.outcome.coalesced/)).toBeTruthy()
})

it('distinguishes slots configured for the same wall time', () => {
  const tied = { ...schedule, slots: schedule.slots.map(slot => ({ ...slot, dailyAt: '09:00' })) }
  render(<SwarmScheduleSection path="/agent/swarms/sw-team" schedule={tied} disabled={false} refresh={vi.fn()} />)
  expect(screen.getByText('09:00 (morning) · 09:00 (afternoon)')).toBeTruthy()
})

it('preserves an unsaved slot across navigation and saves the full configuration once', async () => {
  const scope = new WorkspaceStateStore().node('home').child('swarm', 'sw-team')
  const refresh = vi.fn().mockResolvedValue(undefined)
  vi.mocked(api).mockResolvedValue({ data: { ...schedule, configEpoch: 4 } })
  const view = () => (
    <SwarmScheduleSection path="/agent/swarms/sw-team" schedule={schedule} disabled={false} refresh={refresh} draftScope={scope} />
  )
  const { rerender } = render(view())
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLSelectElement>('pulseInterval'), { target: { value: '1800000' } })
  fireEvent.click(scheduleButton('swarm.schedule.addSlot'))
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.slotId')[2], { target: { value: 'evening' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.slotTime')[2], { target: { value: '21:00' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.repeat')[2], { target: { value: 'workdays' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.focus')[2], { target: { value: 'Check handoffs.' } })
  rerender(<></>)
  rerender(view())
  expect(screen.getByDisplayValue('evening')).toBeTruthy()
  expect(scope.store.hasDrafts()).toBe(true)
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.schedule.removeSlot' })[1])
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.saved')
  expect(api).toHaveBeenCalledTimes(1)
  expect(api).toHaveBeenCalledWith('PUT', '/agent/swarms/sw-team/schedule', {
    enabled: true,
    timezone: 'Asia/Shanghai',
    pulseIntervalMs: 1_800_000,
    expectedConfigEpoch: 3,
    quietHours: { start: '23:00', end: '08:00' },
    slots: [
      schedule.slots[0],
      { slot: 'evening', dailyAt: '21:00', weekdays: [1, 2, 3, 4, 5], guidance: 'Check handoffs.' },
    ],
  })
  expect(refresh).toHaveBeenCalledTimes(1)
  expect(scope.store.hasDrafts()).toBe(false)
})

it('retains the schedule draft after a conflict and uses the latest revision when requested', async () => {
  vi.mocked(api)
    .mockRejectedValueOnce(Object.assign(new Error('conflict'), { status: 409 }))
    .mockResolvedValueOnce({ data: { ...schedule, configEpoch: 5 } })
  const refresh = vi.fn().mockResolvedValue(undefined)
  const { rerender } = render(
    <SwarmScheduleSection path="/agent/swarms/sw-team" schedule={schedule} disabled={false} refresh={refresh} />,
  )
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLInputElement>('timezone'), { target: { value: 'UTC' } })
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.changed')
  expect(scheduleField<HTMLInputElement>('timezone').value).toBe('UTC')
  rerender(
    <SwarmScheduleSection
      path="/agent/swarms/sw-team"
      schedule={{ ...schedule, configEpoch: 4 }}
      disabled={false}
      refresh={refresh}
    />,
  )
  expect(screen.queryByRole('button', { name: 'common.save' })).toBeNull()
  fireEvent.click(scheduleButton('swarm.schedule.keepEdits'))
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.saved')
  expect(api).toHaveBeenLastCalledWith(
    'PUT',
    '/agent/swarms/sw-team/schedule',
    expect.objectContaining({ timezone: 'UTC', expectedConfigEpoch: 4 }),
  )
})

it('reports a quiet window covering every scheduled time without sending a request', () => {
  render(<SwarmScheduleSection path="/agent/swarms/sw-team" schedule={schedule} disabled={false} refresh={vi.fn()} />)
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLInputElement>('quietStart'), { target: { value: '08:00' } })
  fireEvent.change(scheduleField<HTMLInputElement>('quietEnd'), { target: { value: '16:00' } })
  fireEvent.click(scheduleButton('common.save'))
  expect(screen.getByRole('alert').textContent).toBe('swarm.schedule.quietCoversSlots')
  expect(api).not.toHaveBeenCalled()
})
