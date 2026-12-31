export const WORLD_SIZE = 128
export const CHUNK_SIZE = 16
export const CHUNKS_PER_AXIS = WORLD_SIZE / CHUNK_SIZE
export const TILE_UNIT = 2
export const STARTER_CHUNK_X = 3
export const STARTER_CHUNK_Z = 3
export const STARTER_DISTRICT_ID = 'chunk_3_3'

export type DistrictStatus = 'unlocked' | 'purchasable' | 'locked'

export type DistrictBiome = 'lake' | 'coast' | 'mountain' | 'forest' | 'plain'

export type TownZoomTier = 'street' | 'district' | 'map'

export type TerrainKind = 'grass' | 'forest' | 'water' | 'sand' | 'hill' | 'ramp'

export type RotationQuarter = 0 | 1 | 2 | 3

export type PropSlot = 0 | 1 | 2 | 3

export type RoadKind = 'asphalt' | 'dirt' | 'bridge'

export interface TownBalance {
  credits: number
  compute: number
  reputation: number
}

export interface DayQuota {
  commitCredits?: number
  settledCommits?: string[]
  todoCleared?: boolean
  dialogueCount?: number
  dialogueCredits?: number
  computeEarned?: number
  prCredits?: number
  settledPrs?: string[]
  commits?: number
  todosCleared?: boolean
  dialogues?: number
  creditsEarned?: number
}

export interface RoadCell {
  x: number
  z: number
  kind?: RoadKind
}

export interface BuildingInstance {
  id: string
  x: number
  z: number
  w: number
  h: number
  modelId: string
  tier: number
  rot: RotationQuarter
  slot?: PropSlot
  locked?: boolean
  investedCredits: number
  label?: string
  builtAt: number
}

export interface StashedBuilding {
  id: string
  modelId: string
  tier: number
  investedCredits: number
  label?: string
  builtAt?: number
  stashedAt?: number
}

export interface TownState {
  schemaVersion: number
  version: number
  seed: number
  mapSize: number
  chunkSize: number
  baselineDay: string
  cityLevel: number
  cityXp: number
  unlockedDistricts: string[]
  balance: TownBalance
  settledDays: Record<string, DayQuota>
  roads: RoadCell[]
  placements: BuildingInstance[]
  inventory: StashedBuilding[]
  districtBindings?: Record<string, string>
  buildingBindings?: Record<string, string>
  pendingBlueprints?: Array<{
    id: string
    author?: string
    planner?: string
    summary: string
    baseVersion: number
    createdAt: number
    expiresAt: number
    estimatedCredits?: number
    estimatedCompute?: number
    ops?: Array<{
      kind: string
      modelId?: string
      buildingId?: string
      x?: number
      z?: number
      rot?: number
      slot?: PropSlot
      label?: string
    }>
  }>
  canUndo?: boolean
  updatedAt: number
}

export interface TerrainCell {
  x: number
  z: number
  terrain: TerrainKind
  elevation: number
  rampDir?: number
}

export interface TerrainChunk {
  cx: number
  cz: number
  seed: number
  size: number
  originX: number
  originZ: number
  cells: TerrainCell[]
}

export interface CatalogTierCost {
  credits: number
  compute: number
}

export interface CatalogItem {
  modelId: string
  category: string
  categoryZh: string
  nameZh: string
  footprint: string
  w: number
  h: number
  terrain: string
  unlockLv: number
  credits: number
  compute: number
  reputation: number
  xp: number
  tier2?: CatalogTierCost
  tier3?: CatalogTierCost
  effect: string
  mvp: boolean
  prod: boolean
  water: boolean
  tris: number
  kb: number
}

export interface CatalogData {
  version: string
  upstream: string
  totalModels: number
  totalCategories: number
  items: CatalogItem[]
}

export interface SettleEvent {
  source: 'commit' | 'todo' | 'dialogue' | string
  credits: number
  compute?: number
  buildingId?: string
  modelId?: string
  label?: string
}

export interface SettleResult {
  settled: boolean
  version?: number
  deltaCredits: number
  deltaCompute: number
  events: SettleEvent[]
  state?: TownState
}

export interface BuyBuildingRequest {
  operationId: string
  version: number
  modelId: string
  x: number
  z: number
  rot: RotationQuarter
  slot?: PropSlot
  label?: string
}

export interface UpdatePlacementRequest {
  version: number
  x?: number
  z?: number
  rot?: RotationQuarter
  slot?: PropSlot
  locked?: boolean
  tier?: number
  label?: string
}

export interface PlaceFromInventoryRequest {
  version: number
  x: number
  z: number
  rot: RotationQuarter
  slot?: PropSlot
}

export interface UpdateRoadsRequest {
  version: number
  add?: RoadCell[]
  remove?: Array<{ x: number; z: number }>
}

export interface UnlockDistrictRequest {
  version: number
  districtId: string
}

export interface LayoutMoveOp {
  id: string
  x: number
  z: number
  rot: RotationQuarter
  slot?: PropSlot
}

export interface LayoutPlaceOp {
  id: string
  x: number
  z: number
  rot: RotationQuarter
  slot?: PropSlot
}

export interface LayoutApplyRequest {
  operationId: string
  version: number
  stashes?: string[]
  moves?: LayoutMoveOp[]
  places?: LayoutPlaceOp[]
}

export interface CameraViewportBounds {
  minTileX: number
  maxTileX: number
  minTileZ: number
  maxTileZ: number
  focusTileX: number
  focusTileZ: number
  focusCx: number
  focusCz: number
  distance: number
  zoomTier: 'street' | 'district'
}

export type TownToolMode =
  | { kind: 'inspect' }
  | { kind: 'place'; modelId: string; rot: RotationQuarter }
  | { kind: 'relocate'; buildingId: string; rot: RotationQuarter }
  | { kind: 'placeInventory'; stashId: string; modelId: string; rot: RotationQuarter }
  | { kind: 'road'; roadAction: RoadKind | 'erase' }

export interface FloatingCredit {
  id: string
  worldX: number
  worldY: number
  worldZ: number
  text: string
  source: string
  createdAt: number
}

export interface CameraSnapshot {
  pos: [number, number, number]
  target: [number, number, number]
}
