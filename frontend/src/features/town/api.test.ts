import { beforeEach, describe, expect, it, vi } from 'vitest'

const apiMock = vi.fn()
vi.mock('../../api', () => ({
  api: (...args: unknown[]) => apiMock(...args),
}))
vi.mock('../../components/cluster/node-url', () => ({
  nodeApi: (path: string) => `/api${path}`,
}))

import {
  buyBuilding,
  demolishPlacement,
  loadTownBootstrap,
  placeFromInventory,
  settleTown,
  stashPlacement,
  townAssetUrl,
  undoTown,
  updatePlacement,
  updateRoads,
} from './api'

describe('town API client', () => {
  beforeEach(() => {
    apiMock.mockReset()
  })

  it('builds safe asset URLs', () => {
    expect(townAssetUrl('residencial/casa_simples')).toBe('/api/town/assets/residencial/casa_simples.glb')
  })

  it('falls back to local read-only preview mode when backend returns 404', async () => {
    apiMock.mockRejectedValue(Object.assign(new Error('HTTP 404'), { status: 404 }))
    const boot = await loadTownBootstrap()
    expect(boot.previewMode).toBe(true)
    expect(boot.catalog.items).toHaveLength(207)
    expect(boot.terrain.cells).toHaveLength(256)
    expect(boot.state.unlockedDistricts).toContain('chunk_3_3')
  })

  it('sends expected payloads to /api/town/* endpoints', async () => {
    apiMock.mockResolvedValue({ data: { version: 2 } })

    await settleTown()
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/settle', {}, undefined)

    await buyBuilding({ operationId: 'op-1', version: 1, modelId: 'residencial/casa_simples', x: 52, z: 52, rot: 1 })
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

    await updateRoads({ version: 6, add: [{ x: 50, z: 50, kind: 'asphalt' }] })
    expect(apiMock).toHaveBeenLastCalledWith('PUT', '/town/roads', {
      version: 6,
      add: [{ x: 50, z: 50, kind: 'asphalt' }],
    })

    await undoTown(7)
    expect(apiMock).toHaveBeenLastCalledWith('POST', '/town/undo', { version: 7 })
  })
})
