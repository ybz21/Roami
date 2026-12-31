import rawCatalog from './catalog-data.json'
import {
  CHUNK_SIZE,
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  STARTER_DISTRICT_ID,
  WORLD_SIZE,
  type BuildingInstance,
  type CatalogData,
  type CatalogItem,
  type PropSlot,
  type RoadCell,
  type RotationQuarter,
  type TerrainCell,
  type TerrainChunk,
  type TerrainKind,
  type TownState,
} from './types'

export const FALLBACK_CATALOG: CatalogData = rawCatalog as CatalogData

export const CATEGORY_ORDER = [
  'residencial',
  'comercial',
  'publicos',
  'energia',
  'agua',
  'beira_rio',
  'ruas',
  'parques',
  'lazer',
  'industrial',
  'transporte',
  'agro',
  'residuos',
  'vegetacao',
  'mobiliario',
  'anexos',
  'terreno',
  'veiculos',
] as const

export function indexCatalog(items: CatalogItem[]): Map<string, CatalogItem> {
  const map = new Map<string, CatalogItem>()
  for (const item of items) map.set(item.modelId, item)
  return map
}

export function isPropModel(modelId: string): boolean {
  return modelId.startsWith('mobiliario/')
}

export function isPropOverlaySurface(modelId: string): boolean {
  return modelId === 'ruas/calcada' || modelId === 'ruas/praca' || modelId.startsWith('vegetacao/')
}

/** Returns normalized sub-tile corner offsets (0=NW, 1=NE, 2=SW, 3=SE) for 4-slot street props. */
export function getPropSlotOffset(slot: number): { dx: number; dz: number } {
  const s = ((Math.floor(slot) % 4) + 4) % 4
  switch (s) {
    case 0:
      return { dx: -0.32, dz: -0.32 }
    case 1:
      return { dx: 0.32, dz: -0.32 }
    case 2:
      return { dx: -0.32, dz: 0.32 }
    case 3:
    default:
      return { dx: 0.32, dz: 0.32 }
  }
}

/** Maps a raycast hit point's fractional (localX, localZ) in [0, 1) inside a tile to corner slot 0..3. */
export function computePropSlotFromLocal(localX: number, localZ: number): PropSlot {
  const east = localX >= 0.5 ? 1 : 0
  const south = localZ >= 0.5 ? 2 : 0
  return (east + south) as PropSlot
}

export function rotatedFootprint(w: number, h: number, rot: RotationQuarter): { w: number; h: number } {
  return rot % 2 === 1 ? { w: h, h: w } : { w, h }
}

export function demolishRefund(investedCredits: number): number {
  return Math.floor(Math.max(0, investedCredits) * 0.5)
}

export function isItemUnlocked(item: CatalogItem, cityLevel: number): boolean {
  return cityLevel >= item.unlockLv
}

export function isDistrictUnlocked(x: number, z: number, unlockedDistricts: string[]): boolean {
  const cx = Math.floor(x / CHUNK_SIZE)
  const cz = Math.floor(z / CHUNK_SIZE)
  return unlockedDistricts.includes(`chunk_${cx}_${cz}`)
}

const MODEL_NAME_EN_OVERRIDES: Record<string, string> = {
  'energia/subestacao': 'Community Power Station',
  'energia/compute_center': 'AI Compute Center',
  'transporte/skyport_hub': 'Skyport Transit Hub',
}

export interface EvolutionStageLabel {
  zh: string
  en: string
}

interface UtilityEvolutionLine {
  models?: readonly [string, string, string]
  labels: readonly [EvolutionStageLabel, EvolutionStageLabel, EvolutionStageLabel]
}

const UTILITY_EVOLUTION_LINES: Record<string, UtilityEvolutionLine> = {
  'energia/subestacao': {
    models: ['energia/subestacao', 'energia/estacao_gas', 'energia/parque_eolico'],
    labels: [
      { zh: '社区发电站', en: 'Community Power Station' },
      { zh: '清洁燃气电站', en: 'Clean Gas Power Plant' },
      { zh: '山脊风力清洁电站', en: 'Clean Wind Power Farm' },
    ],
  },
  'agua/poco_artesiano': {
    models: ['agua/poco_artesiano', 'agua/caixa_dagua', 'agua/estacao_filtragem'],
    labels: [
      { zh: '深层自流井', en: 'Artesian Well' },
      { zh: '高架圆柱水塔', en: 'Elevated Water Tower' },
      { zh: '现代净水过滤站', en: 'Water Filtration Plant' },
    ],
  },
  'energia/compute_center': {
    labels: [
      { zh: '社区算力节点', en: 'Community Compute Node' },
      { zh: 'AI 超算中心', en: 'AI Supercompute Center' },
      { zh: '未来量子算力枢纽', en: 'Quantum Compute Hub' },
    ],
  },
  'energia/torre_celular': {
    labels: [
      { zh: '街区通信塔', en: 'Neighborhood Cell Tower' },
      { zh: '6G 边缘通信塔', en: '6G Edge Comms Tower' },
      { zh: '全域低空光联枢纽', en: 'Global Aerial Optical Hub' },
    ],
  },
}

function clampTierIndex(tier: number): 0 | 1 | 2 {
  if (!Number.isFinite(tier) || tier <= 1) return 0
  if (tier === 2) return 1
  return 2
}

/** Resolves the 3D render modelId for an evolving utility at Tier 1..3 (same footprint in-place). */
export function resolveEvolutionModelId(baseModelId: string, tier: number): string {
  const line = UTILITY_EVOLUTION_LINES[baseModelId]
  if (!line?.models) return baseModelId
  return line.models[clampTierIndex(tier)]
}

/** Returns the localized evolution stage name for an evolving utility at Tier 1..3, or null for non-evolving buildings. */
export function getEvolutionStageLabel(baseModelId: string, tier: number): EvolutionStageLabel | null {
  const line = UTILITY_EVOLUTION_LINES[baseModelId]
  if (!line) return null
  return line.labels[clampTierIndex(tier)]
}

export function formatModelName(item: CatalogItem, locale: string): string {
  if (locale.toLowerCase().startsWith('zh')) return item.nameZh
  const override = MODEL_NAME_EN_OVERRIDES[item.modelId]
  if (override) return override
  const slug = item.modelId.split('/').pop() || item.modelId
  return slug
    .split('_')
    .map((part) => (part ? part[0].toUpperCase() + part.slice(1) : ''))
    .join(' ')
}

export function filterCatalogItems(
  items: CatalogItem[],
  opts: {
    category?: string
    query?: string
    scope?: 'all' | 'unlocked' | 'prod'
    cityLevel: number
  },
): CatalogItem[] {
  const q = (opts.query || '').trim().toLowerCase()
  return items.filter((item) => {
    if (opts.category && opts.category !== 'all' && item.category !== opts.category) return false
    if (opts.scope === 'unlocked' && !isItemUnlocked(item, opts.cityLevel)) return false
    if (opts.scope === 'prod' && !item.prod) return false
    if (!q) return true
    const enName = MODEL_NAME_EN_OVERRIDES[item.modelId]
    return (
      item.nameZh.toLowerCase().includes(q)
      || (enName ? enName.toLowerCase().includes(q) : false)
      || item.modelId.toLowerCase().includes(q)
      || item.category.toLowerCase().includes(q)
      || item.categoryZh.toLowerCase().includes(q)
      || item.effect.toLowerCase().includes(q)
    )
  })
}

export function terrainAllowedForItem(item: CatalogItem, terrain: TerrainKind): boolean {
  const rule = item.terrain.toLowerCase()
  if (rule.includes('任意') || rule.includes('道路')) return true
  if (rule.includes('ramp')) return terrain === 'ramp'
  if (rule.includes('water')) return terrain === 'water'
  if (rule.includes('hill')) return terrain === 'grass' || terrain === 'forest' || terrain === 'hill'
  if (rule.includes('grass / sand')) return terrain === 'grass' || terrain === 'sand'
  if (rule.includes('sand')) return terrain === 'grass' || terrain === 'forest' || terrain === 'sand'
  return terrain === 'grass' || terrain === 'forest'
}

export interface PlacementValidation {
  valid: boolean
  reason?: 'locked_district' | 'out_of_bounds' | 'terrain' | 'elevation' | 'occupied' | 'adjacency'
}

export function validatePlacement(params: {
  item: CatalogItem
  x: number
  z: number
  rot: RotationQuarter
  slot?: PropSlot
  terrainMap: Map<string, TerrainCell>
  state: TownState
  ignoreBuildingId?: string
}): PlacementValidation {
  const { item, x, z, rot, slot, terrainMap, state, ignoreBuildingId } = params

  if (isPropModel(item.modelId)) {
    if (x < 0 || z < 0 || x >= WORLD_SIZE || z >= WORLD_SIZE) {
      return { valid: false, reason: 'out_of_bounds' }
    }
    if (!isDistrictUnlocked(x, z, state.unlockedDistricts)) {
      return { valid: false, reason: 'locked_district' }
    }
    const key = `${x},${z}`
    const cell = terrainMap.get(key)
    if (!cell) return { valid: false, reason: 'out_of_bounds' }
    if (cell.terrain !== 'grass' && cell.terrain !== 'forest' && cell.terrain !== 'sand' && cell.terrain !== 'hill') {
      return { valid: false, reason: 'terrain' }
    }

    const usedSlots = new Set<number>()
    for (const b of state.placements) {
      if (b.id === ignoreBuildingId) continue
      if (isPropModel(b.modelId)) {
        if (b.x === x && b.z === z) {
          usedSlots.add(b.slot ?? 0)
        }
        continue
      }
      const size = rotatedFootprint(b.w, b.h, b.rot)
      if (x >= b.x && x < b.x + size.w && z >= b.z && z < b.z + size.h) {
        if (!isPropOverlaySurface(b.modelId)) {
          return { valid: false, reason: 'occupied' }
        }
      }
    }

    if (slot !== undefined) {
      if (slot < 0 || slot > 3 || usedSlots.has(slot)) {
        return { valid: false, reason: 'occupied' }
      }
      return { valid: true }
    }
    if (usedSlots.size >= 4) {
      return { valid: false, reason: 'occupied' }
    }
    return { valid: true }
  }

  const { w, h } = rotatedFootprint(item.w, item.h, rot)

  const occupied = new Set<string>()
  for (const b of state.placements) {
    if (b.id === ignoreBuildingId) continue
    const size = rotatedFootprint(b.w, b.h, b.rot)
    for (let dx = 0; dx < size.w; dx++) {
      for (let dz = 0; dz < size.h; dz++) {
        occupied.add(`${b.x + dx},${b.z + dz}`)
      }
    }
  }
  const roadSet = new Set(state.roads.map((r) => `${r.x},${r.z}`))
  const needRoad = item.terrain.includes('道路')

  let baseElevation: number | null = null
  let touchesLand = false
  let touchesWater = false

  for (let dx = 0; dx < w; dx++) {
    for (let dz = 0; dz < h; dz++) {
      const gx = x + dx
      const gz = z + dz
      if (gx < 0 || gz < 0 || gx >= WORLD_SIZE || gz >= WORLD_SIZE) {
        return { valid: false, reason: 'out_of_bounds' }
      }
      if (!isDistrictUnlocked(gx, gz, state.unlockedDistricts)) {
        return { valid: false, reason: 'locked_district' }
      }
      const key = `${gx},${gz}`
      if (occupied.has(key)) return { valid: false, reason: 'occupied' }
      if (needRoad) {
        if (!roadSet.has(key)) return { valid: false, reason: 'terrain' }
      } else if (roadSet.has(key)) {
        return { valid: false, reason: 'occupied' }
      }

      const cell = terrainMap.get(key)
      if (!cell) return { valid: false, reason: 'out_of_bounds' }
      if (!terrainAllowedForItem(item, cell.terrain)) return { valid: false, reason: 'terrain' }
      if (baseElevation === null) baseElevation = cell.elevation
      else if (Math.abs(baseElevation - cell.elevation) > 0.01) return { valid: false, reason: 'elevation' }

      const neighbors = [
        terrainMap.get(`${gx + 1},${gz}`),
        terrainMap.get(`${gx - 1},${gz}`),
        terrainMap.get(`${gx},${gz + 1}`),
        terrainMap.get(`${gx},${gz - 1}`),
      ]
      for (const n of neighbors) {
        if (!n) continue
        if (n.terrain === 'water') touchesWater = true
        else touchesLand = true
      }
    }
  }

  if (item.terrain.includes('邻陆') && !touchesLand) return { valid: false, reason: 'adjacency' }
  if (item.terrain.includes('邻水') && !touchesWater) return { valid: false, reason: 'adjacency' }
  return { valid: true }
}

export function buildTerrainMap(chunk: TerrainChunk | null): Map<string, TerrainCell> {
  const map = new Map<string, TerrainCell>()
  if (!chunk) return map
  for (const cell of chunk.cells) {
    map.set(`${cell.x},${cell.z}`, cell)
  }
  return map
}

/** Deterministic starter chunk_3_3 (16x16) used only for local read-only preview when backend is offline. */
export function buildPreviewTerrainChunk(cx = STARTER_CHUNK_X, cz = STARTER_CHUNK_Z, seed = 20261226): TerrainChunk {
  const originX = cx * CHUNK_SIZE
  const originZ = cz * CHUNK_SIZE
  const cells: TerrainCell[] = []
  for (let lz = 0; lz < CHUNK_SIZE; lz++) {
    for (let lx = 0; lx < CHUNK_SIZE; lx++) {
      const gx = originX + lx
      const gz = originZ + lz
      let terrain: TerrainKind = 'grass'
      let elevation = 0
      let rampDir: number | undefined

      const lakeDist = Math.hypot(lx - 13.5, lz - 13.5)
      if (lakeDist < 4.2) {
        terrain = 'water'
        elevation = -0.15
      } else if (lakeDist < 5.3) {
        terrain = 'sand'
      } else if (lx <= 2 && lz <= 2) {
        terrain = 'hill'
        elevation = 0.6
      } else if ((lx === 3 && lz === 1) || (lx === 1 && lz === 3)) {
        terrain = 'ramp'
        elevation = 0.3
        rampDir = lx === 3 ? 1 : 2
      } else if ((lx + lz * 3) % 7 === 0 && lx !== 7 && lz !== 7) {
        terrain = 'forest'
      }
      cells.push({ x: gx, z: gz, terrain, elevation, rampDir })
    }
  }
  return { cx, cz, seed, size: CHUNK_SIZE, originX, originZ, cells }
}

/** Sample read-only preview state when /api/town is unreachable. */
export function buildPreviewState(): TownState {
  const originX = STARTER_CHUNK_X * CHUNK_SIZE
  const originZ = STARTER_CHUNK_Z * CHUNK_SIZE
  const roads: RoadCell[] = []
  for (let i = 2; i <= 11; i++) {
    roads.push({ x: originX + i, z: originZ + 7, kind: 'asphalt' })
    if (i !== 7) roads.push({ x: originX + 7, z: originZ + i, kind: 'asphalt' })
  }
  const placements: BuildingInstance[] = [
    {
      id: 'preview-hq-1',
      x: originX + 5,
      z: originZ + 5,
      w: 1,
      h: 1,
      modelId: 'comercial/escritorio',
      tier: 1,
      rot: 0,
      locked: true,
      investedCredits: 180,
      label: 'Roami HQ',
      builtAt: Date.now(),
    },
    {
      id: 'preview-home-1',
      x: originX + 8,
      z: originZ + 5,
      w: 1,
      h: 1,
      modelId: 'residencial/casa_simples',
      tier: 1,
      rot: 1,
      investedCredits: 30,
      builtAt: Date.now(),
    },
    {
      id: 'preview-shop-1',
      x: originX + 8,
      z: originZ + 8,
      w: 1,
      h: 1,
      modelId: 'comercial/loja_simples',
      tier: 1,
      rot: 0,
      investedCredits: 40,
      builtAt: Date.now(),
    },
    {
      id: 'preview-pier-1',
      x: originX + 11,
      z: originZ + 12,
      w: 1,
      h: 1,
      modelId: 'beira_rio/trapiche',
      tier: 1,
      rot: 2,
      investedCredits: 45,
      builtAt: Date.now(),
    },
  ]
  return {
    schemaVersion: 1,
    version: 1,
    seed: 20261226,
    mapSize: WORLD_SIZE,
    chunkSize: CHUNK_SIZE,
    baselineDay: new Date().toISOString().slice(0, 10),
    cityLevel: 4,
    cityXp: 240,
    unlockedDistricts: [STARTER_DISTRICT_ID],
    balance: { credits: 420, compute: 60, reputation: 15 },
    settledDays: {},
    roads,
    placements,
    inventory: [
      {
        id: 'preview-stash-1',
        modelId: 'residencial/casa_simples_b',
        tier: 1,
        investedCredits: 30,
      },
    ],
    canUndo: false,
    updatedAt: Date.now(),
  }
}
