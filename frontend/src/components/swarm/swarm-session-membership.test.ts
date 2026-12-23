import { expect, it } from 'vitest'
import { isSwarmV2SessionId, managedSessionLabelMap, swarmSessionMembership } from './swarm-session-membership'
import type { SwarmSnapshot, SwarmWork } from './swarm-protocol'

it('uses actual attempt sessions and stable group IDs, excluding archived groups and pending work with no session', () => {
  const work = (state: SwarmWork['state'], sessionId?: string) => ({ state, attempt: sessionId ? { sessionId } : null }) as SwarmWork
  const groups = [
    { id: 'sw-first', name: 'Same name', archived: false, work: [work('running', 'actual-session'), work('queued'), work('blocked')] },
    { id: 'sw-second', name: 'Same name', archived: false, work: [work('waiting_user', 'second-session')] },
    { id: 'sw-old', name: 'Old', archived: true, work: [work('running', 'old-session')] },
  ] as SwarmSnapshot[]
  expect(swarmSessionMembership(groups)).toEqual({
    sessions: { 'actual-session': { swarm: 'sw-first', label: 'Same name' }, 'second-session': { swarm: 'sw-second', label: 'Same name' } },
    pending: { 'sw-first': 2, 'sw-second': 0 },
  })
})

it('uses recorded Main and previous session IDs and counts pending work for the current roster', () => {
  const groups = [
    {
      id: 'sw-team', name: 'Project team', archived: false,
      sessionIds: ['main-session', 'roami:member-session', 'previous-generation'],
      currentWorkIds: ['next'],
      work: [
        { id: 'next', state: 'queued' },
        { id: 'retired', state: 'blocked' },
        { id: 'stale', state: 'running', attempt: { sessionId: 'unconfirmed-session' } },
      ],
    },
    {
      id: 'sw-missing', name: 'Unavailable roster', archived: false,
      currentWorkIds: null, sessionIds: [],
      work: [{ id: 'old', state: 'queued', attempt: { sessionId: 'unconfirmed-legacy' } }],
    },
  ] as SwarmSnapshot[]
  const team = { swarm: 'sw-team', label: 'Project team' }
  expect(swarmSessionMembership(groups)).toEqual({
    sessions: { 'main-session': team, 'roami:member-session': team, 'previous-generation': team },
    pending: { 'sw-team': 1, 'sw-missing': 0 },
  })
})

it('attributes no-work member historical generations and Main generations strictly from explicit ownership', () => {
  const groups = [
    {
      id: 'sw-team',
      name: 'Alpha Team',
      archived: false,
      sessionIds: ['main-gen-1', 'main-gen-2', 'member-gen-1', 'member-gen-2', 'unattributed-session'],
      sessionOwners: {
        'main-gen-1': { role: 'main' },
        'main-gen-2': { role: 'main' },
        'member-gen-1': { role: 'member', memberId: 'm-1', memberName: 'Researcher' },
        'member-gen-2': { role: 'member', memberId: 'm-1', memberName: 'Researcher' },
      },
      members: [
        { id: 'm-1', name: 'Researcher', provider: { generation: 2, model: 'free', sessionId: 'member-gen-2' } },
      ],
      work: [],
    },
    {
      id: 'sw-legacy',
      name: 'Legacy Team',
      archived: false,
      sessionIds: ['legacy-member-old-gen', 'legacy-member-cur-gen'],
      members: [
        { id: 'm-2', name: 'Reviewer', provider: { generation: 2, model: 'free', sessionId: 'legacy-member-cur-gen' } },
      ],
      work: [],
    },
  ] as unknown as SwarmSnapshot[]

  expect(managedSessionLabelMap(groups)).toEqual({
    'main-gen-1': 'Alpha Team · Main',
    'main-gen-2': 'Alpha Team · Main',
    'member-gen-1': 'Alpha Team · Researcher',
    'member-gen-2': 'Alpha Team · Researcher',
    'legacy-member-cur-gen': 'Legacy Team · Reviewer',
  })
})

it('recognizes both legacy and slug Swarm v2 member session IDs without matching ordinary sessions', () => {
  expect(isSwarmV2SessionId('swarm-sw-63020cb63-mem-3893yjcu-80f730a4')).toBe(true)
  expect(isSwarmV2SessionId('sw-swarm-main-6a17')).toBe(true)
  expect(isSwarmV2SessionId('sw-swarm-backend-a539')).toBe(true)
  expect(isSwarmV2SessionId('sw-my-team-qa-lead-0f9a')).toBe(true)
  expect(isSwarmV2SessionId('swarm-review-续')).toBe(false)
  expect(isSwarmV2SessionId('sw-notes')).toBe(false)
  expect(isSwarmV2SessionId('2026-1223-1200-x442')).toBe(false)
  expect(isSwarmV2SessionId('')).toBe(false)
})
