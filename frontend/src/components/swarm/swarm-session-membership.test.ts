import { expect, it } from 'vitest'
import { swarmSessionMembership } from './swarm-session-membership'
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
