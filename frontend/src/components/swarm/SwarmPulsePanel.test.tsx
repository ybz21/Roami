// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { api } from '../../api'
import { WorkspaceStateStore } from '../../workspace-state'
import SwarmPulsePanel from './SwarmPulsePanel'
import type { SwarmPulse, SwarmPulseState } from './swarm-pulse'

vi.mock('../../api', () => ({ api: vi.fn() }))
vi.mock('../../i18n', () => ({ useI18n: () => ({ t: (key: string, vars?: { time: string; slot: string }) => key === 'swarm.schedule.namedTime' && vars ? vars.time + ' (' + vars.slot + ')' : key, locale: 'en-US' }) }))

const pulse: SwarmPulse = {
  swarmId: 'sw-team', revision: 4, archived: false, state: 'stalled', counts: { degraded: 1 },
  goal: { id: 'goal', state: 'degraded', intervalMs: 900, lastPulseMs: 100, nextDueMs: 900 },
  history: [{ eventId: 1, state: 'degraded', atMs: 100, outcome: 'observed' }],
  members: [{
    id: 'member', name: 'Release verifier', state: 'degraded', executionState: 'failed', lastProgressMs: 100,
    retiredAtMs: null, retirementSuggestion: { eventId: 1, reason: 'consecutive_failures', noticeCode: 'MEMBER_RETIREMENT_SUGGESTED' },
    history: [{ atMs: 100, state: 'degraded' }],
  }],
  approvals: [{
    intentId: 'intent', baseVersionId: 'base', taskRevision: 8, manifestSha256: 'a'.repeat(64),
    memberId: 'member', taskId: 'task', summary: 'Commit release', state: 'waiting_approval',
    manifest: { content: 'frozen' }, requestedAtMs: 100,
    sla: { dueAtMs: 200, overdue: true, escalatedAtMs: null, noticeCode: null },
  }],
  recovery: { breakerOpen: true, breakerAttempts: 12, openedAtMs: 100, reason: 'WORKSPACE_BUSY', unresolvedCount: 0, blocked: false, lastAttempt: null },
}
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name: 'swarm.pulse.' + name })
beforeEach(() => {
  vi.stubGlobal('crypto', { subtle: { digest: vi.fn().mockResolvedValue(new Uint8Array(32).buffer) } })
  vi.mocked(api).mockReset().mockResolvedValue({ data: { status: 'ok' } })
})
afterEach(() => { cleanup(); vi.unstubAllGlobals() })

it.each<SwarmPulseState>(['paused', 'stalled', 'waiting_approval', 'degraded', 'healthy'])('renders the host aggregate %s over the member and goal projections', state => {
  const { container } = render(<SwarmPulsePanel pulse={{ ...pulse, state }} failed={false} refresh={vi.fn()} />)
  expect(container.querySelector('.swarm-pulse-overview .swarm-pulse-badge')?.textContent).toBe('swarm.pulse.state.' + state)
  expect(screen.getByText('Release verifier', { selector: 'li strong' })).toBeTruthy()
  expect(screen.getAllByRole('img')).toHaveLength(2)
})

it('approves with the frozen version and reuses the key after an unconfirmed request', async () => {
  vi.mocked(api).mockRejectedValueOnce(new Error('offline'))
  const refresh = vi.fn().mockResolvedValue(undefined)
  render(<SwarmPulsePanel pulse={pulse} failed={false} refresh={refresh} />)
  fireEvent.click(button('approve'))
  await screen.findByText('swarm.pulse.actionFailed')
  await waitFor(() => expect(button('approve').disabled).toBe(false))
  fireEvent.click(button('approve'))
  await screen.findByText('swarm.pulse.decisionSaved')
  expect(api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-team/approvals/intent/decision', expect.objectContaining({
    baseVersionId: 'base', taskRevision: 8, manifestSha256: 'a'.repeat(64), decision: 'approved',
    idempotencyKey: expect.stringMatching(/^pulse-approval-[a-f0-9]{64}$/),
  }))
  expect(vi.mocked(api).mock.calls[0]).toEqual(vi.mocked(api).mock.calls[1])
  expect(refresh).toHaveBeenCalledTimes(2)
})

it('requires a rejection reason and leaves uncertain approvals for reconciliation', async () => {
  const manual = { ...pulse.approvals[0], intentId: 'manual', state: 'needs_human' as const }
  render(<SwarmPulsePanel pulse={{ ...pulse, approvals: [...pulse.approvals, manual] }} failed={false} refresh={vi.fn()} />)
  expect(screen.getByText('agent.notification.approvalNeedsHuman')).toBeTruthy()
  fireEvent.click(button('reject'))
  expect(button('confirmReject').disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('swarm.pulse.rejectionReason'), { target: { value: '  Check release scope  ' } })
  fireEvent.click(button('confirmReject'))
  await waitFor(() => expect(api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-team/approvals/intent/decision', expect.objectContaining({
    decision: 'rejected', reason: 'Check release scope', baseVersionId: 'base', taskRevision: 8,
  })))
  await screen.findByText('swarm.pulse.decisionSaved')
})

it('blocks recovery with unresolved evidence and runs diagnostics after reconciliation', async () => {
  const refresh = vi.fn().mockResolvedValue(undefined)
  const blocked = { ...pulse, recovery: { ...pulse.recovery, unresolvedCount: 2, blocked: true } }
  const { rerender } = render(<SwarmPulsePanel pulse={blocked} failed={false} refresh={refresh} />)
  expect(button('recover').disabled).toBe(true)
  expect(screen.getByText('swarm.pulse.evidenceBlocked')).toBeTruthy()
  fireEvent.click(button('recover'))
  expect(api).not.toHaveBeenCalled()
  rerender(<SwarmPulsePanel pulse={pulse} failed={false} refresh={refresh} />)
  fireEvent.click(button('recover'))
  await screen.findByText('swarm.pulse.recoveryOk')
  expect(api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-team/recovery/run')
})

it('confirms retirement, then restores the member against the revised roster', async () => {
  const refresh = vi.fn().mockResolvedValue(undefined)
  const { rerender } = render(<SwarmPulsePanel pulse={pulse} failed={false} refresh={refresh} />)
  fireEvent.click(button('retire'))
  expect(api).not.toHaveBeenCalled()
  fireEvent.click(button('confirmRetire'))
  await screen.findByText('swarm.pulse.retired')
  expect(api).toHaveBeenCalledWith('POST', '/agent/swarms/sw-team/members/lifecycle', {
    action: 'retire', memberIds: ['member'], expectedRevision: 4, commandKey: 'pulse-retire-member-4',
  })
  const retired = { ...pulse.members[0], state: 'retired' as const, retiredAtMs: 200, retirementSuggestion: null }
  rerender(<SwarmPulsePanel pulse={{ ...pulse, revision: 5, members: [retired] }} failed={false} refresh={refresh} />)
  fireEvent.click(screen.getByRole('button', { name: 'swarm.member.restore' }))
  await screen.findByText('swarm.pulse.restored')
  expect(api).toHaveBeenLastCalledWith('POST', '/agent/swarms/sw-team/members/lifecycle', {
    action: 'restore', memberIds: ['member'], expectedRevision: 5, commandKey: 'pulse-restore-member-5',
  })
})

it.each([
  ['SWARM_MEMBER_DELEGATION_ACTIVE', 'swarm.error.delegationActive'],
  ['SWARM_MEMBER_STOP_REQUIRED', 'swarm.error.memberStopRequired'],
  ['SWARM_MEMBER_STOP_UNCONFIRMED', 'swarm.error.memberStopUnconfirmed'],
  ['SWARM_PLAN_CHANGED', 'swarm.error.revisionConflict'],
  ['SWARM_REVISION_CONFLICT', 'swarm.error.revisionConflict'],
  ['SWARM_MEMBER_RETIRED', 'swarm.error.memberRetired'],
  ['SWARM_MEMBER_INTAKE_PAUSED', 'swarm.error.memberIntakePaused'],
  ['UNKNOWN_CONFLICT', 'swarm.pulse.actionConflict'],
])('shows the rejection %s when retiring from the pulse panel', async (code, key) => {
  vi.mocked(api).mockRejectedValueOnce({ status: 409, apiError: { code } })
  const refresh = vi.fn().mockResolvedValue(undefined)
  render(<SwarmPulsePanel pulse={pulse} failed={false} refresh={refresh} />)
  fireEvent.click(button('retire'))
  fireEvent.click(button('confirmRetire'))
  await screen.findByText(key)
  expect(refresh).toHaveBeenCalledTimes(1)
  expect(screen.queryByText('swarm.pulse.retired')).toBeNull()
})

it('keeps the last successful snapshot visible and disables its actions during an outage', () => {
  render(<SwarmPulsePanel pulse={pulse} failed refresh={vi.fn()} />)
  expect(screen.getByText('swarm.pulse.staleHint')).toBeTruthy()
  expect(button('recover').disabled).toBe(true)
  expect(button('approve').disabled).toBe(true)
  expect(screen.getByText('Commit release')).toBeTruthy()
})

it('keeps an unsent rejection when the workspace tab closes and clears it after a decision', async () => {
  const scope = new WorkspaceStateStore().scope('team', pulse.swarmId)
  const view = () => <SwarmPulsePanel pulse={pulse} failed={false} refresh={vi.fn()} draftScope={scope} />
  const { rerender } = render(view())
  fireEvent.click(button('reject'))
  fireEvent.change(screen.getByLabelText('swarm.pulse.rejectionReason'), { target: { value: 'Keep this reason' } })
  rerender(<></>)
  rerender(view())
  fireEvent.click(button('reject'))
  expect((screen.getByLabelText('swarm.pulse.rejectionReason') as HTMLTextAreaElement).value).toBe('Keep this reason')
  fireEvent.click(button('confirmReject'))
  await screen.findByText('swarm.pulse.decisionSaved')
  fireEvent.click(button('reject'))
  expect((screen.getByLabelText('swarm.pulse.rejectionReason') as HTMLTextAreaElement).value).toBe('')
})

const schedule: NonNullable<SwarmPulse['schedule']> = {
  enabled: true, timezone: 'Asia/Shanghai', pulseIntervalMs: 900_000,
  slots: [
    { slot: 'morning', dailyAt: '09:00', weekdays: [1, 3, 5], label: 'Review', guidance: 'Read the receipts.' },
    { slot: 'afternoon', dailyAt: '15:00', weekdays: [1, 2, 3, 4, 5] },
  ],
  slotsCount: 2, quietHours: { start: '23:00', end: '08:00' },
  nextSlot: 'morning', nextDueMs: Date.parse('2026-12-08T09:00:00+08:00'),
  lastFiredMs: Date.parse('2026-12-07T15:00:00+08:00'),
  lastFiredSlot: 'afternoon', lastOutcome: 'coalesced', configEpoch: 3,
}

const scheduleButton = (name: string) => screen.getByRole('button', { name })
const scheduleField = <T extends HTMLElement>(name: string) => screen.getByLabelText<T>('swarm.schedule.' + name)

it('shows cadence status, times, quiet hours and the latest outcome in the health panel', () => {
  render(<SwarmPulsePanel pulse={{ ...pulse, schedule }} failed={false} refresh={vi.fn()} />)
  expect(screen.getByText('swarm.schedule.enabled')).toBeTruthy()
  expect(screen.getByText('Asia/Shanghai')).toBeTruthy()
  expect(screen.getByText('09:00 · 15:00')).toBeTruthy()
  expect(screen.getByText('23:00–08:00')).toBeTruthy()
  expect(screen.getByText(/Dec 8, 2026.*9:00 AM.*morning/)).toBeTruthy()
  expect(screen.getByText(/afternoon.*swarm.schedule.outcome.coalesced/)).toBeTruthy()
})

it('distinguishes slots configured for the same wall time', () => {
  const tied = { ...schedule, slots: schedule.slots.map(slot => ({ ...slot, dailyAt: '09:00' })) }
  render(<SwarmPulsePanel pulse={{ ...pulse, schedule: tied }} failed={false} refresh={vi.fn()} />)
  expect(screen.getByText('09:00 (morning) · 09:00 (afternoon)')).toBeTruthy()
})

it('preserves an unsaved slot across navigation and saves the full configuration once', async () => {
  const scope = new WorkspaceStateStore().node('home').child('swarm', pulse.swarmId)
  const refresh = vi.fn().mockResolvedValue(undefined)
  vi.mocked(api).mockResolvedValue({ data: { ...schedule, configEpoch: 4 } })
  const panel = () => <SwarmPulsePanel pulse={{ ...pulse, schedule }} failed={false} refresh={refresh} draftScope={scope} />
  const { rerender } = render(panel())
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLSelectElement>('pulseInterval'), { target: { value: '1800000' } })
  fireEvent.click(scheduleButton('swarm.schedule.addSlot'))
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.slotId')[2], { target: { value: 'evening' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.slotTime')[2], { target: { value: '21:00' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.repeat')[2], { target: { value: 'workdays' } })
  fireEvent.change(screen.getAllByLabelText('swarm.schedule.focus')[2], { target: { value: 'Check handoffs.' } })
  rerender(<></>)
  rerender(panel())
  expect(screen.getByDisplayValue('evening')).toBeTruthy()
  expect(scope.store.hasDrafts()).toBe(true)
  fireEvent.click(screen.getAllByRole('button', { name: 'swarm.schedule.removeSlot' })[1])
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.saved')
  expect(api).toHaveBeenCalledTimes(1)
  expect(api).toHaveBeenCalledWith('PUT', '/agent/swarms/sw-team/schedule', {
    enabled: true, timezone: 'Asia/Shanghai', pulseIntervalMs: 1_800_000, expectedConfigEpoch: 3,
    quietHours: { start: '23:00', end: '08:00' }, slots: [
      schedule.slots[0],
      { slot: 'evening', dailyAt: '21:00', weekdays: [1, 2, 3, 4, 5], guidance: 'Check handoffs.' },
    ],
  })
  expect(refresh).toHaveBeenCalledTimes(1)
  expect(scope.store.hasDrafts()).toBe(false)
})

it('retains the schedule draft after a conflict and uses the latest revision when requested', async () => {
  vi.mocked(api).mockRejectedValueOnce(Object.assign(new Error('conflict'), { status: 409 }))
    .mockResolvedValueOnce({ data: { ...schedule, configEpoch: 5 } })
  const refresh = vi.fn().mockResolvedValue(undefined)
  const { rerender } = render(<SwarmPulsePanel pulse={{ ...pulse, schedule }} failed={false} refresh={refresh} />)
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLInputElement>('timezone'), { target: { value: 'UTC' } })
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.changed')
  expect(scheduleField<HTMLInputElement>('timezone').value).toBe('UTC')
  rerender(<SwarmPulsePanel pulse={{ ...pulse, schedule: { ...schedule, configEpoch: 4 } }} failed={false} refresh={refresh} />)
  expect(screen.queryByRole('button', { name: 'common.save' })).toBeNull()
  fireEvent.click(scheduleButton('swarm.schedule.keepEdits'))
  fireEvent.click(scheduleButton('common.save'))
  await screen.findByText('swarm.schedule.saved')
  expect(api).toHaveBeenLastCalledWith('PUT', '/agent/swarms/sw-team/schedule', expect.objectContaining({ timezone: 'UTC', expectedConfigEpoch: 4 }))
})

it('reports a quiet window covering every scheduled time without sending a request', () => {
  render(<SwarmPulsePanel pulse={{ ...pulse, schedule }} failed={false} refresh={vi.fn()} />)
  fireEvent.click(scheduleButton('common.edit'))
  fireEvent.change(scheduleField<HTMLInputElement>('quietStart'), { target: { value: '08:00' } })
  fireEvent.change(scheduleField<HTMLInputElement>('quietEnd'), { target: { value: '16:00' } })
  fireEvent.click(scheduleButton('common.save'))
  expect(screen.getByRole('alert').textContent).toBe('swarm.schedule.quietCoversSlots')
  expect(api).not.toHaveBeenCalled()
})
