import { beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.fn()
vi.mock('../../api', () => ({
  api: (...args: unknown[]) => apiMock(...args),
}))
vi.mock('../../components/cluster/node-url', () => ({
  nodeApi: (path: string) => `/api${path}`,
}))

import {
  applyTownLayout,
  bindBuildingEntity,
  bindDistrictProject,
  buyBuilding,
  demolishPlacement,
  fetchReadonlyProjects,
  fetchReadonlySwarms,
  loadTownBootstrap,
  parseBuildingBinding,
  placeFromInventory,
  settleTown,
  stashPlacement,
  townAssetUrl,
  undoTown,
  unlockDistrict,
  updatePlacement,
  updateRoads,
} from './api'

describe('town API client', () => {
  beforeEach(() => {
    apiMock.mockReset()
  })

  it('builds safe asset URLs', () => {
    expect(townAssetUrl('residencial/casa_simples')).toBe('/api/town/assets/models/residencial/casa_simples.glb')
  })

  it('falls back to local read-only preview mode when backend returns 404', async () => {
    apiMock.mockRejectedValue(Object.assign(new Error('HTTP 404'), { status: 404 }))
    const boot = await loadTownBootstrap()
    expect(boot.previewMode).toBe(true)
    expect(boot.catalog.items).toHaveLength(208)
    expect(boot.terrain.cells).toHaveLength(256)
    expect(boot.state.unlockedDistricts).toContain('chunk_3_3')
  })

  it('sends expected payloads to /api/town/* endpoints and unwraps Go wire responses', async () => {
    apiMock.mockResolvedValue({ data: { state: { version: 2 } } })

    const settle = await settleTown()
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/settle', {}, undefined)
    expect(settle.deltaCredits).toBe(0)

    const bought = await buyBuilding({ operationId: 'op-1', version: 1, modelId: 'residencial/casa_simples', x: 52, z: 52, rot: 1 })
    expect(bought.version).toBe(2)
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/buy', {
      operationId: 'op-1',
      version: 1,
      modelId: 'residencial/casa_simples',
      x: 52,
      z: 52,
      rot: 1,
    })

    await updatePlacement('b-1', { version: 2, x: 54, z: 55, rot: 2 })
    expect(apiMock).toHaveBeenLastCalledWith('PATCH', '/town/placements/b-1', { version: 2, x: 54, z: 55, rot: 2 })

    await stashPlacement('b-1', 3)
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/placements/b-1/stash', { version: 3 })

    await placeFromInventory('s-1', { version: 4, x: 55, z: 55, rot: 0 })
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/inventory/s-1/place', { version: 4, x: 55, z: 55, rot: 0 })

    await demolishPlacement('b-2', 5)
    expect(apiMock).toHaveBeenLastCalledWith('DELETE', '/town/placements/b-2?version=5', { version: 5 })

    await updateRoads({ version: 6, add: [{ x: 50, z: 50, kind: 'asphalt' }], remove: [{ x: 51, z: 51 }] })
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/roads', {
      version: 6,
      cells: [
        { x: 50, z: 50, kind: 'road' },
        { x: 51, z: 51, kind: 'clear' },
      ],
    })

    await undoTown(7)
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/undo', { version: 7 })

    await unlockDistrict({ version: 8, districtId: 'chunk_4_3' })
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/districts/unlock', { version: 8, districtId: 'chunk_4_3' })

    await applyTownLayout({
      operationId: 'op-layout-2',
      version: 9,
      stashes: ['b-1'],
      moves: [{ id: 'b-2', x: 52, z: 52, rot: 1 }],
      places: [{ id: 's-1', x: 53, z: 53, rot: 0 }],
    })
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/layout/apply', {
      operationId: 'op-layout-2',
      version: 9,
      stashes: ['b-1'],
      moves: [{ id: 'b-2', x: 52, z: 52, rot: 1 }],
      places: [{ id: 's-1', x: 53, z: 53, rot: 0 }],
    })

    await bindDistrictProject('chunk_3_3', 'proj-1', 10)
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/bindings/districts/chunk_3_3', {
      version: 10,
      projectId: 'proj-1',
    })

    await bindDistrictProject('chunk_3_3', null, 11)
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/bindings/districts/chunk_3_3', {
      version: 11,
      projectId: '',
    })

    await bindBuildingEntity('b-1', 'swarm', 'sw-1', 12)
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/bindings/buildings/b-1', {
      version: 12,
      targetKind: 'swarm',
      targetId: 'sw-1',
    })

    await bindBuildingEntity('b-1', '', '', 13)
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/bindings/buildings/b-1', {
      version: 13,
      targetKind: '',
      targetId: '',
    })
  })

  it('normalizes PR reputationAdded settle responses and refreshes state', async () => {
    apiMock
      .mockResolvedValueOnce({
        data: {
          version: 5,
          creditsAdded: 55,
          computeAdded: 0,
          reputationAdded: 19,
          events: [
            { kind: 'pr_merged', credits: 40, reputation: 15, detail: 'ybz21/Roami#42' },
            { kind: 'pr_reviewed', credits: 15, reputation: 4, detail: 'ybz21/Roami#43' },
          ],
        },
      })
      .mockResolvedValueOnce({ data: { version: 5, balance: { credits: 355, compute: 0, reputation: 19 } } })

    const res = await settleTown(undefined, 4)
    expect(res.settled).toBe(true)
    expect(res.deltaCredits).toBe(55)
    expect(res.deltaReputation).toBe(19)
    expect(res.reputationAdded).toBe(19)
    expect(res.events).toHaveLength(2)
    expect(res.events[0]).toMatchObject({ source: 'pr_merged', credits: 40, reputation: 15, label: 'ybz21/Roami#42' })
    expect(res.state?.version).toBe(5)
  })

  it('parses building bindings and gracefully loads read-only projects and swarms', async () => {
    expect(parseBuildingBinding('swarm:sw-9')).toEqual({ targetKind: 'swarm', targetId: 'sw-9' })
    expect(parseBuildingBinding('project:p-2')).toEqual({ targetKind: 'project', targetId: 'p-2' })
    expect(parseBuildingBinding('invalid')).toBeNull()

    apiMock.mockResolvedValueOnce({ data: { projects: [{ key: 'p-1', name: 'Roami' }] } })
    expect(await fetchReadonlyProjects()).toEqual([{ key: 'p-1', name: 'Roami', dir: undefined, archived: false }])

    apiMock
      .mockResolvedValueOnce({ data: { swarms: [{ id: 'sw-1', name: 'Alpha', memberCount: 3, workingCount: 1 }] } })
      .mockResolvedValueOnce({ data: [{ id: 'sw-1', name: 'Alpha Legacy' }, { id: 'sw-2', name: 'Beta', archived: true }] })
    expect(await fetchReadonlySwarms()).toEqual([
      { id: 'sw-1', name: 'Alpha', projectId: undefined, archived: false, memberCount: 3, workingCount: 1 },
      { id: 'sw-2', name: 'Beta', projectId: undefined, archived: true, memberCount: undefined, workingCount: undefined },
    ])
  })
})
