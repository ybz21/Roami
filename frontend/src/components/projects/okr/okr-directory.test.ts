import { expect, it } from 'vitest'
import type { SwarmSnapshot, SwarmWork } from '../../swarm/swarm-protocol'
import { projectSwarmDirectory } from './okr-directory'
import type { OkrOverview } from './okr-workspace'

const overview = { projectId: 'promo', swarm: 'confirmed' } as OkrOverview
const work = [{ id: 'current', state: 'failed' }, { id: 'old', state: 'blocked' }] as SwarmWork[]
const team = (changes: Partial<SwarmSnapshot> = {}) => ({
  id: 'confirmed', target: { kind: 'project', projectId: 'promo' }, scope: { kind: 'project', projectId: 'promo' },
  state: 'blocked', archived: false, name: 'Production',
  work, currentWorkIds: ['current'], ...changes,
} as SwarmSnapshot)

it('uses the confirmed team for navigation and only its current work for pending counts', () => {
  const groups = [team({ id: 'verification', scope: { kind: 'unbound' } }), team()]
  expect(projectSwarmDirectory([overview], groups))
    .toEqual([{ projectId: 'promo', id: 'confirmed', name: 'Production', state: 'blocked', pending: 1 }])
  expect(projectSwarmDirectory([{ ...overview, swarm: undefined }], groups)).toEqual([])
  expect(projectSwarmDirectory([overview], [groups[0]])).toEqual([])
})

it('requires explicit scopes and targets to agree with the confirmed binding', () => {
  expect(projectSwarmDirectory([overview], [team({ target: { kind: 'project', projectId: 'other' } })])).toEqual([])
  expect(projectSwarmDirectory([overview], [team({ target: { kind: 'new_session', projectId: 'promo' } })])).toEqual([])
  expect(projectSwarmDirectory([overview], [team({ scope: { kind: 'unbound' } })])).toEqual([])
  expect(projectSwarmDirectory([overview], [team({ scope: { kind: 'project', projectId: 'other' } })])).toEqual([])
  expect(projectSwarmDirectory([overview], [team({ archived: true })])).toEqual([])
  expect(projectSwarmDirectory([overview], [team({ scope: undefined })])).toHaveLength(1)
})

it('excludes historical work when the host cannot verify current members', () => {
  expect(projectSwarmDirectory([overview], [team({ currentWorkIds: null })])[0].pending).toBe(0)
  expect(projectSwarmDirectory([overview], [team({ currentWorkIds: undefined })])[0].pending).toBe(2)
})

it('projects the linked team emblem to the project navigation', () => {
  expect(projectSwarmDirectory([overview], [team({ logo: 'broadcast' })])[0]).toMatchObject({ logo: 'broadcast' })
})
