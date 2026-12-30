import { CHUNK_SIZE, WORLD_SIZE, type BuildingInstance, type RoadCell, type TownState } from '../types'

export const SIM_WORLD_SIZE = WORLD_SIZE
export const SIM_CHUNK_SIZE = CHUNK_SIZE
export const SIM_CHUNKS_PER_AXIS = WORLD_SIZE / CHUNK_SIZE // 8
export const MAX_ACTIVE_VEHICLES = 32
export const TRAFFIC_STRIDE = 4 // [x, z, heading, kindIdx]

export type SimSpeed = 1 | 2 | 4

export type DayPhase = 'dawn' | 'day' | 'dusk' | 'night'

export type HeatmapLayer = 'none' | 'power' | 'water' | 'livability' | 'traffic'

export interface ChunkCoord {
  cx: number
  cz: number
}

export interface SimBuildingInput {
  id: string
  x: number
  z: number
  w: number
  h: number
  modelId: string
  tier: number
  rot: 0 | 1 | 2 | 3
}

export interface SimRoadInput {
  x: number
  z: number
  kind?: 'asphalt' | 'dirt' | 'bridge'
}

export interface SimWorldSnapshot {
  version: number
  seed: number
  mapSize: number
  chunkSize: number
  cityLevel: number
  unlockedDistricts: string[]
  roads: SimRoadInput[]
  placements: SimBuildingInput[]
}

export interface WorldClockState {
  day: number
  /** Normalized time of day in [0, 1). 0 = 00:00, 0.25 = 06:00, 0.5 = 12:00, 0.75 = 18:00. */
  timeOfDay: number
  /** Hour of day in [0, 24). */
  hour: number
  phase: DayPhase
  /** Deterministic solar elevation in [-1, 1] for lighting/sky interpolation. */
  sunElevation: number
  /** Normalized daylight intensity in [0, 1]. */
  daylight: number
  totalGameMinutes: number
  speed: SimSpeed
  paused: boolean
  lastRealMs: number
  /** True when synced 1:1 with the user's local wall-clock time. */
  realtime?: boolean
}

export interface OfflineCatchupReport {
  requestedRealMs: number
  appliedRealMs: number
  capped: boolean
  gameDaysElapsed: number
  accruedCredits: number
}

export type SimAlertCode =
  | 'power_deficit'
  | 'power_coverage_gap'
  | 'water_deficit'
  | 'water_coverage_gap'
  | 'compute_deficit'
  | 'comms_deficit'
  | 'waste_deficit'
  | 'low_livability'
  | 'traffic_congestion'
  | 'unconnected_buildings'
  | 'jobs_shortage'
  | 'housing_shortage'

export type UtilityStatus = 'ok' | 'tight' | 'shortage'

export interface UtilitySupplyDemand {
  supply: number
  demand: number
  /** Supply / demand ratio (1 when demand === 0). */
  ratio: number
  /** ok (>=100% or zero demand), tight (70%-99%), shortage (<70%). */
  status: UtilityStatus
}

export interface CityUtilitiesMetrics {
  power: UtilitySupplyDemand
  computeGrid: UtilitySupplyDemand
  comms: UtilitySupplyDemand
  water: UtilitySupplyDemand
}

export interface SimAlert {
  code: SimAlertCode
  severity: 'info' | 'hint'
  /** i18n lookup key for UI rendering (e.g. 'town.sim.alert.power_deficit'). */
  messageKey: string
  params: Record<string, number>
}

export interface CityMetrics {
  population: number
  jobs: number
  powerSupply: number
  powerDemand: number
  waterSupply: number
  waterDemand: number
  computeSupply: number
  computeDemand: number
  commsSupply: number
  commsDemand: number
  wasteCapacity: number
  wasteDemand: number
  /** Real-time city infrastructure supply/demand balances (power / compute / comms / water). */
  utilities: CityUtilitiesMetrics
  /** 0..100 overall livability index. */
  livability: number
  /** 0..1 normalized road congestion (0 = free flow, 1 = heavy). */
  congestion: number
  /** 0..1 fraction of buildings with adjacent road access. */
  roadCoverage: number
  /** 0..1 fraction of buildings inside power coverage. */
  powerCoverage: number
  /** 0..1 fraction of buildings inside water coverage. */
  waterCoverage: number
  /** Positive-gain endogenous multiplier strictly clamped to [0.5, 1.5]. */
  prosperityMultiplier: number
  /** Normalized rotor/turbine animation multiplier for pas_ / gira_ GLB nodes in [0.25, 1.25]. */
  rotorSpeedFactor: number
  alerts: SimAlert[]
}

export type SimMetrics = CityMetrics

export interface CoverageGrids {
  size: number
  /** 0..100 per tile (length = size * size). */
  power: Uint8Array
  /** 0..100 per tile (length = size * size). */
  water: Uint8Array
  /** 0..100 per tile (length = size * size). */
  livability: Uint8Array
  /** 0..100 per tile (length = size * size). */
  traffic: Uint8Array
}

export interface MacroTrafficStats {
  activeVehicles: number
  activeChunkTrips: number
  distantChunkTrips: number
  totalDailyCommuters: number
  avgCongestion: number
  /** Number of 16x16 chunks with at least one building or road. */
  activeDistricts: number
}

export const VEHICLE_KINDS = [
  'veiculos/carro',
  'veiculos/carro_eletrico',
  'veiculos/taxi',
  'veiculos/onibus',
  'veiculos/caminhao',
  'veiculos/caminhao_lixo',
  'veiculos/bicicleta',
  'veiculos/ambulancia',
  'veiculos/caminhao_bombeiros',
  'veiculos/caminhao_pipa',
] as const

export type VehicleKind = (typeof VEHICLE_KINDS)[number]

/** Main Thread -> Web Worker commands */
export type SimCommand =
  | {
      type: 'init'
      seed: number
      nowMs: number
      focusChunk?: ChunkCoord
      speed?: SimSpeed
      paused?: boolean
      state?: SimWorldSnapshot
    }
  | {
      type: 'syncState'
      state: SimWorldSnapshot
      nowMs?: number
    }
  | {
      type: 'setSpeed'
      speed: SimSpeed
      nowMs?: number
      /** Optional normalized timeOfDay [0, 1) to anchor the simulation clock. */
      timeOfDay?: number
    }
  | {
      type: 'setFocusChunk'
      cx: number
      cz: number
    }
  | {
      type: 'pause'
      nowMs: number
    }
  | {
      type: 'resume'
      nowMs: number
      catchUp?: boolean
    }
  | {
      type: 'step'
      dtMs: number
    }
  | {
      type: 'requestHeatmap'
      layer: HeatmapLayer
    }

/** Web Worker -> Main Thread events */
export type SimEvent =
  | {
      type: 'ready'
      clock: WorldClockState
    }
  | {
      type: 'tickSummary'
      tick: number
      clock: WorldClockState
      metrics: CityMetrics
      macroStats: MacroTrafficStats
      stateHash: string
      offlineCatchup?: OfflineCatchupReport
    }
  | {
      type: 'heatmapFrame'
      layer: HeatmapLayer
      size: number
      /** 0..100 per tile, length = size * size. Transferred via ArrayBuffer. */
      data: Uint8Array
    }
  | {
      type: 'trafficFrame'
      timestampMs: number
      count: number
      stride: typeof TRAFFIC_STRIDE
      /** Compact Float32Array: [x, z, heading, kindIdx] * count. Transferred zero-copy. */
      buffer: Float32Array
    }
  | {
      type: 'error'
      message: string
    }

export function extractWorldSnapshot(state: TownState): SimWorldSnapshot {
  return {
    version: state.version,
    seed: state.seed,
    mapSize: state.mapSize || SIM_WORLD_SIZE,
    chunkSize: state.chunkSize || SIM_CHUNK_SIZE,
    cityLevel: state.cityLevel,
    unlockedDistricts: [...state.unlockedDistricts],
    roads: state.roads.map((r: RoadCell) => ({ x: r.x, z: r.z, kind: r.kind })),
    placements: state.placements.map((b: BuildingInstance) => ({
      id: b.id,
      x: b.x,
      z: b.z,
      w: b.w,
      h: b.h,
      modelId: b.modelId,
      tier: b.tier,
      rot: b.rot,
    })),
  }
}

/** Deterministic FNV-1a 32-bit hash for Golden Hash verification. */
export function fnv1aHash(input: string): string {
  let hash = 0x811c9dc5
  for (let i = 0; i < input.length; i++) {
    hash ^= input.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193)
  }
  return (hash >>> 0).toString(16).padStart(8, '0')
}

/** Deterministic Mulberry32 PRNG for reproducible simulation behavior. */
export function createSeededRng(seed: number): () => number {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}
