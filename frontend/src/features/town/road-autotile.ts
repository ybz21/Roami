import type { RoadCell, RoadKind, RotationQuarter } from './types'

export const ROAD_MASK_N = 1 // z - 1
export const ROAD_MASK_E = 2 // x + 1
export const ROAD_MASK_S = 4 // z + 1
export const ROAD_MASK_W = 8 // x - 1

export type RoadShape = 'isolated' | 'end' | 'straight' | 'corner' | 't' | 'cross'

export interface RoadAutoTile {
  x: number
  z: number
  kind: RoadKind
  mask: number
  shape: RoadShape
  rot: RotationQuarter
  modelId: string
}

export function normalizeRoadKind(kind?: string): RoadKind {
  if (kind === 'bridge') return 'bridge'
  if (kind === 'dirt') return 'dirt'
  return 'asphalt'
}

export function indexRoads(roads: RoadCell[]): Map<string, RoadCell> {
  const map = new Map<string, RoadCell>()
  for (const cell of roads) {
    map.set(`${cell.x},${cell.z}`, cell)
  }
  return map
}

export function computeRoadMask(x: number, z: number, roadIndex: ReadonlyMap<string, RoadCell>): number {
  let mask = 0
  if (roadIndex.has(`${x},${z - 1}`)) mask |= ROAD_MASK_N
  if (roadIndex.has(`${x + 1},${z}`)) mask |= ROAD_MASK_E
  if (roadIndex.has(`${x},${z + 1}`)) mask |= ROAD_MASK_S
  if (roadIndex.has(`${x - 1},${z}`)) mask |= ROAD_MASK_W
  return mask
}

/**
 * Classifies a 4-neighbor bitmask (N=1, E=2, S=4, W=8) into road shape and clockwise quarter-turn rotation.
 * Canonical unrotated (rot=0) orientations:
 * - straight: N-S
 * - end: connects N
 * - corner: connects N + E
 * - t: connects N + E + S (missing W)
 * - cross: connects N + E + S + W
 */
export function classifyRoadMask(mask: number): { shape: RoadShape; rot: RotationQuarter } {
  switch (mask & 0xf) {
    case 0:
      return { shape: 'isolated', rot: 0 }
    // Single-neighbor dead-ends
    case ROAD_MASK_N:
      return { shape: 'end', rot: 0 }
    case ROAD_MASK_E:
      return { shape: 'end', rot: 1 }
    case ROAD_MASK_S:
      return { shape: 'end', rot: 2 }
    case ROAD_MASK_W:
      return { shape: 'end', rot: 3 }
    // Straight segments
    case ROAD_MASK_N | ROAD_MASK_S:
      return { shape: 'straight', rot: 0 }
    case ROAD_MASK_E | ROAD_MASK_W:
      return { shape: 'straight', rot: 1 }
    // 90-degree corners
    case ROAD_MASK_N | ROAD_MASK_E:
      return { shape: 'corner', rot: 0 }
    case ROAD_MASK_E | ROAD_MASK_S:
      return { shape: 'corner', rot: 1 }
    case ROAD_MASK_S | ROAD_MASK_W:
      return { shape: 'corner', rot: 2 }
    case ROAD_MASK_W | ROAD_MASK_N:
      return { shape: 'corner', rot: 3 }
    // T-junctions
    case ROAD_MASK_N | ROAD_MASK_E | ROAD_MASK_S:
      return { shape: 't', rot: 0 }
    case ROAD_MASK_E | ROAD_MASK_S | ROAD_MASK_W:
      return { shape: 't', rot: 1 }
    case ROAD_MASK_S | ROAD_MASK_W | ROAD_MASK_N:
      return { shape: 't', rot: 2 }
    case ROAD_MASK_W | ROAD_MASK_N | ROAD_MASK_E:
      return { shape: 't', rot: 3 }
    // 4-way crossroad
    case ROAD_MASK_N | ROAD_MASK_E | ROAD_MASK_S | ROAD_MASK_W:
    default:
      return { shape: 'cross', rot: 0 }
  }
}

export function selectRoadModelId(kind: RoadKind, shape: RoadShape): string {
  if (kind === 'bridge') return 'ruas/ponte'
  if (kind === 'dirt') {
    return shape === 'corner' ? 'ruas/terra_curva' : 'ruas/terra_reta'
  }
  switch (shape) {
    case 'corner':
      return 'ruas/asfalto_curva'
    case 't':
      return 'ruas/asfalto_t'
    case 'cross':
      return 'ruas/asfalto_cruzamento'
    case 'end':
    case 'isolated':
      return 'ruas/asfalto_ponta'
    case 'straight':
    default:
      return 'ruas/asfalto_reta'
  }
}

export function computeRoadAutoTile(cell: RoadCell, roadIndex: ReadonlyMap<string, RoadCell>): RoadAutoTile {
  const kind = normalizeRoadKind(cell.kind)
  const mask = computeRoadMask(cell.x, cell.z, roadIndex)
  const { shape, rot } = classifyRoadMask(mask)
  return {
    x: cell.x,
    z: cell.z,
    kind,
    mask,
    shape,
    rot,
    modelId: selectRoadModelId(kind, shape),
  }
}

export function computeRoadAutoTiles(roads: RoadCell[]): RoadAutoTile[] {
  const index = indexRoads(roads)
  return roads.map((cell) => computeRoadAutoTile(cell, index))
}
