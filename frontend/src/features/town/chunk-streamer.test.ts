import { describe, expect, it, vi } from 'vitest'
import { buildPreviewTerrainChunk } from './catalog'
import {
  ChunkStreamer,
  chunkWorldCenter,
  districtId,
  districtUnlockCost,
  getActiveChunkCoords,
  getDistrictBiome,
  getDistrictStatus,
  getOuterRingCoords,
  isDistrictAdjacent,
  parseDistrictId,
  tileToWorldCenterGlobal,
  worldToChunkCoord,
  worldToTileGlobal,
} from './chunk-streamer'

describe('chunk-streamer world coordinates and district economics', () => {
  it('computes exponential district unlock costs matching Go backend formula', () => {
    expect(districtUnlockCost(1)).toBe(0)
    expect(districtUnlockCost(2)).toBe(100)
    expect(districtUnlockCost(3)).toBe(115)
    expect(districtUnlockCost(4)).toBe(132)
    expect(districtUnlockCost(5)).toBe(152)
  })

  it('parses and validates district IDs across the 8x8 grid', () => {
    expect(districtId(3, 3)).toBe('chunk_3_3')
    expect(parseDistrictId('chunk_3_3')).toEqual({ cx: 3, cz: 3 })
    expect(parseDistrictId('chunk_0_7')).toEqual({ cx: 0, cz: 7 })
    expect(parseDistrictId('chunk_8_0')).toBeNull()
    expect(parseDistrictId('chunk_-1_2')).toBeNull()
    expect(parseDistrictId('invalid')).toBeNull()
  })

  it('classifies unlocked, purchasable adjacent, and locked districts', () => {
    const unlocked = new Set(['chunk_3_3'])
    expect(getDistrictStatus(3, 3, unlocked)).toBe('unlocked')
    expect(getDistrictStatus(4, 3, unlocked)).toBe('purchasable')
    expect(getDistrictStatus(2, 3, unlocked)).toBe('purchasable')
    expect(getDistrictStatus(3, 4, unlocked)).toBe('purchasable')
    expect(getDistrictStatus(3, 2, unlocked)).toBe('purchasable')
    // Diagonal is NOT orthogonally adjacent
    expect(isDistrictAdjacent(4, 4, unlocked)).toBe(false)
    expect(getDistrictStatus(4, 4, unlocked)).toBe('locked')
    expect(getDistrictStatus(0, 0, unlocked)).toBe('locked')
  })

  it('maps starter chunk_3_3 center to world origin (0, 0) and round-trips tiles', () => {
    expect(chunkWorldCenter(3, 3)).toEqual({ x: 0, z: 0 })
    const p = tileToWorldCenterGlobal(56, 56)
    expect(worldToTileGlobal(p.x, p.z)).toEqual({ gx: 56, gz: 56 })
    expect(worldToChunkCoord(p.x, p.z)).toEqual({ cx: 3, cz: 3 })

    // Corners of 128x128 world
    const c0 = tileToWorldCenterGlobal(0, 0)
    expect(worldToTileGlobal(c0.x, c0.z)).toEqual({ gx: 0, gz: 0 })
    const c127 = tileToWorldCenterGlobal(127, 127)
    expect(worldToTileGlobal(c127.x, c127.z)).toEqual({ gx: 127, gz: 127 })
    expect(worldToTileGlobal(-9999, 0)).toBeNull()
  })

  it('returns 3x3 active chunks (9 inner, 55 outer) and clamps at map borders', () => {
    const inner = getActiveChunkCoords(3, 3)
    const outer = getOuterRingCoords(3, 3)
    expect(inner).toHaveLength(9)
    expect(outer).toHaveLength(55)
    expect(inner.length + outer.length).toBe(64)

    // Corner chunk (0, 0) yields 2x2 = 4 active chunks and 60 outer chunks.
    expect(getActiveChunkCoords(0, 0)).toHaveLength(4)
    expect(getOuterRingCoords(0, 0)).toHaveLength(60)
    expect(getDistrictBiome(3, 3)).toBe('lake')
    expect(getDistrictBiome(7, 4)).toBe('coast')
    expect(getDistrictBiome(3, 0)).toBe('mountain')
  })

  it('streams 3x3 chunks on demand, deduplicates in-flight fetches, and caches across focus moves', async () => {
    const fetcher = vi.fn(async (cx: number, cz: number) => buildPreviewTerrainChunk(cx, cz))
    const loaded: string[] = []
    const streamer = new ChunkStreamer({
      fetcher,
      initialChunks: [buildPreviewTerrainChunk(3, 3)],
      onChunkLoaded: (c) => loaded.push(districtId(c.cx, c.cz)),
    })

    // Initial focus (3, 3): 1 seeded + 8 fetched.
    const r1 = streamer.updateFocus(3, 3)
    expect(r1.activeKeys).toHaveLength(9)
    expect(r1.added).toHaveLength(9)

    // Calling updateFocus again immediately does not duplicate in-flight requests.
    streamer.updateFocus(3, 3)
    await vi.waitFor(() => {
      expect(streamer.getActiveChunks()).toHaveLength(9)
    })
    expect(fetcher).toHaveBeenCalledTimes(8)
    expect(loaded).toHaveLength(8)

    // Panning one chunk east to (4, 3) only fetches the 3 new eastern chunks (5,2), (5,3), (5,4).
    const r2 = streamer.updateFocus(4, 3)
    expect(r2.added).toEqual(['chunk_5_2', 'chunk_5_3', 'chunk_5_4'])
    expect(r2.removed).toEqual(['chunk_2_2', 'chunk_2_3', 'chunk_2_4'])

    await vi.waitFor(() => {
      expect(streamer.getActiveChunks()).toHaveLength(9)
    })
    expect(fetcher).toHaveBeenCalledTimes(11)
    expect(streamer.getAllCachedChunks()).toHaveLength(12)

    streamer.dispose()
  })
})
