import { describe, expect, it } from 'vitest'
import {
  classifyRoadMask,
  computeRoadAutoTiles,
  ROAD_MASK_E,
  ROAD_MASK_N,
  ROAD_MASK_S,
  ROAD_MASK_W,
  selectRoadModelId,
} from './road-autotile'

describe('road 4-neighbor autotiling', () => {
  it('classifies all 16 neighbor bitmasks into shape and quarter-turn rotation', () => {
    expect(classifyRoadMask(0)).toEqual({ shape: 'isolated', rot: 0 })

    // Dead-ends
    expect(classifyRoadMask(ROAD_MASK_N)).toEqual({ shape: 'end', rot: 0 })
    expect(classifyRoadMask(ROAD_MASK_E)).toEqual({ shape: 'end', rot: 1 })
    expect(classifyRoadMask(ROAD_MASK_S)).toEqual({ shape: 'end', rot: 2 })
    expect(classifyRoadMask(ROAD_MASK_W)).toEqual({ shape: 'end', rot: 3 })

    // Straights
    expect(classifyRoadMask(ROAD_MASK_N | ROAD_MASK_S)).toEqual({ shape: 'straight', rot: 0 })
    expect(classifyRoadMask(ROAD_MASK_E | ROAD_MASK_W)).toEqual({ shape: 'straight', rot: 1 })

    // Corners
    expect(classifyRoadMask(ROAD_MASK_N | ROAD_MASK_E)).toEqual({ shape: 'corner', rot: 0 })
    expect(classifyRoadMask(ROAD_MASK_E | ROAD_MASK_S)).toEqual({ shape: 'corner', rot: 1 })
    expect(classifyRoadMask(ROAD_MASK_S | ROAD_MASK_W)).toEqual({ shape: 'corner', rot: 2 })
    expect(classifyRoadMask(ROAD_MASK_W | ROAD_MASK_N)).toEqual({ shape: 'corner', rot: 3 })

    // T-junctions
    expect(classifyRoadMask(ROAD_MASK_N | ROAD_MASK_E | ROAD_MASK_S)).toEqual({ shape: 't', rot: 0 })
    expect(classifyRoadMask(ROAD_MASK_E | ROAD_MASK_S | ROAD_MASK_W)).toEqual({ shape: 't', rot: 1 })
    expect(classifyRoadMask(ROAD_MASK_S | ROAD_MASK_W | ROAD_MASK_N)).toEqual({ shape: 't', rot: 2 })
    expect(classifyRoadMask(ROAD_MASK_W | ROAD_MASK_N | ROAD_MASK_E)).toEqual({ shape: 't', rot: 3 })

    // 4-way crossroad
    expect(classifyRoadMask(ROAD_MASK_N | ROAD_MASK_E | ROAD_MASK_S | ROAD_MASK_W)).toEqual({
      shape: 'cross',
      rot: 0,
    })
  })

  it('computes crossroad, T-junction, corner, straight, end, and bridge autotiles together', () => {
    const tiles = computeRoadAutoTiles([
      { x: 10, z: 10, kind: 'asphalt' }, // cross center
      { x: 10, z: 9, kind: 'asphalt' }, // N end
      { x: 10, z: 11, kind: 'asphalt' }, // S straight -> corner
      { x: 10, z: 12, kind: 'asphalt' }, // corner N+E
      { x: 11, z: 12, kind: 'asphalt' }, // W end
      { x: 9, z: 10, kind: 'dirt' }, // E end (dirt)
      { x: 11, z: 10, kind: 'bridge' }, // bridge connecting W+E
      { x: 12, z: 10, kind: 'asphalt' }, // W end
    ])

    const byKey = new Map(tiles.map((t) => [`${t.x},${t.z}`, t]))

    expect(byKey.get('10,10')).toMatchObject({ shape: 'cross', rot: 0, modelId: 'ruas/asfalto_cruzamento' })
    expect(byKey.get('10,9')).toMatchObject({ shape: 'end', rot: 2, modelId: 'ruas/asfalto_ponta' })
    expect(byKey.get('10,11')).toMatchObject({ shape: 'straight', rot: 0, modelId: 'ruas/asfalto_reta' })
    expect(byKey.get('10,12')).toMatchObject({ shape: 'corner', rot: 0, modelId: 'ruas/asfalto_curva' })
    expect(byKey.get('9,10')).toMatchObject({ shape: 'end', rot: 1, modelId: 'ruas/terra_reta' })
    expect(byKey.get('11,10')).toMatchObject({ shape: 'straight', rot: 1, modelId: 'ruas/ponte' })
    expect(selectRoadModelId('asphalt', 't')).toBe('ruas/asfalto_t')
    expect(selectRoadModelId('dirt', 'corner')).toBe('ruas/terra_curva')
  })
})
