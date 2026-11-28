// @vitest-environment jsdom
import { expect, it } from 'vitest'
import type { SwarmWork } from '../../swarm/swarm-protocol'
import { swarmProjectMatches, swarmWorkCounts } from './swarm-projection'

it('keeps a team with its explicit project even when an execution directory names another project', () => {
  const target = { projectId: 'promotion', directory: '/source' }
  expect(swarmProjectMatches(target, { key: 'source', dir: '/source' })).toBe(false)
  expect(swarmProjectMatches(target, { key: 'promotion', dir: '/promotion' })).toBe(true)
  expect(swarmProjectMatches(target, { dir: '/source' })).toBe(false)
})

it('matches a directory only for teams without an explicit project identity', () => {
  expect(swarmProjectMatches({ directory: '/promotion/' }, { key: 'promotion', dir: '/promotion' })).toBe(true)
  expect(swarmProjectMatches({}, { key: 'promotion', dir: '/promotion' })).toBe(false)
})

it('counts only confirmed current work and never counts history when the roster is unavailable', () => {
  const work = [{ id: 'current', state: 'running' }, { id: 'old', state: 'failed' }] as SwarmWork[]
  expect(swarmWorkCounts({ work, currentWorkIds: ['current'] })).toEqual({ total: 1, inProj: 1, pending: 0 })
  expect(swarmWorkCounts({ work, currentWorkIds: null })).toEqual({ total: 0, inProj: 0, pending: 0 })
  expect(swarmWorkCounts({ work })).toEqual({ total: 2, inProj: 2, pending: 1 })
})
