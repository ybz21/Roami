// @vitest-environment jsdom
import { renderHook, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { loadSwarmDirectory } from '../../swarm/swarm-directory'
import type { SwarmSnapshot, SwarmWork } from '../../swarm/swarm-protocol'
import type { ProjectSwarm } from '../okr/okr-directory'
import type { Proj } from './project-model'
import { swarmWorkCounts, useSwarmProjection } from './swarm-projection'

vi.mock('../../swarm/swarm-directory', () => ({ loadSwarmDirectory: vi.fn() }))

it('uses explicit project ownership and projects only the confirmed swarm for an OKR', async () => {
  const projects = [
    { key: 'promotion', name: 'Promotion', dir: '/promotion' },
    { key: 'source', name: 'Source', dir: '/source' },
  ] as Proj[]
  const snapshot = (id: string, target: SwarmSnapshot['target']) =>
    ({ id, name: id, target, archived: false, work: [] }) as unknown as SwarmSnapshot
  vi.mocked(loadSwarmDirectory).mockResolvedValue([
    snapshot('same-directory', { directory: '/source/' }),
    snapshot('other-project-team', { projectId: 'promotion' }),
    snapshot('confirmed', { projectId: 'promotion', directory: '/source' }),
    snapshot('source-team', { projectId: 'source' }),
  ])
  const team: ProjectSwarm = { id: 'confirmed', projectId: 'promotion', name: 'Confirmed', sessionIds: [] }
  const { result } = renderHook(() => useSwarmProjection(projects, new Map([[team.projectId, team]])))
  await waitFor(() => expect(result.current.map(swarm => [swarm.name, swarm.projKey]))
    .toEqual([['confirmed', 'promotion'], ['source-team', 'source']]))
})

it('counts only confirmed current work and never counts history when the roster is unavailable', () => {
  const work = [{ id: 'current', state: 'running' }, { id: 'old', state: 'failed' }] as SwarmWork[]
  expect(swarmWorkCounts({ work, currentWorkIds: ['current'] })).toEqual({ total: 1, inProj: 1, pending: 0 })
  expect(swarmWorkCounts({ work, currentWorkIds: null })).toEqual({ total: 0, inProj: 0, pending: 0 })
  expect(swarmWorkCounts({ work })).toEqual({ total: 2, inProj: 2, pending: 1 })
})
