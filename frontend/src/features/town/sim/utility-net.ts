import { rotatedFootprint } from '../catalog'
import {
  SIM_WORLD_SIZE,
  type SimAlert,
  type SimBuildingInput,
  type SimWorldSnapshot,
} from './sim-protocol'

export interface InfrastructureSpec {
  powerSupply?: number
  powerSupplyByTier?: readonly [number, number, number]
  powerDemand?: number
  powerRadius?: number
  powerRelay?: boolean
  powerRadiusBoost?: number
  waterSupply?: number
  waterSupplyByTier?: readonly [number, number, number]
  waterRadius?: number
  waterRelay?: boolean
  waterEfficiencyBonus?: number
  computeSupply?: number
  computeSupplyByTier?: readonly [number, number, number]
  commsSupply?: number
  commsSupplyByTier?: readonly [number, number, number]
  wasteCapacity?: number
  livabilityBoost?: number
  livabilityRadius?: number
  pollution?: number
  pollutionRadius?: number
  pollutionMitigation?: number
  civicEfficiencyBonus?: number
  cleanEnergy?: boolean
}

/**
 * Full-category infrastructure specifications matching catalog.json:
 * - energia (15) + comercial/posto_recarga + transporte/skyport_hub
 * - agua (18)
 * - residuos (6)
 * - publicos (14)
 * - parques (5)
 * - lazer (5)
 */
export const INFRASTRUCTURE_SPECS: Record<string, InfrastructureSpec> = {
  // === Energia (15) ===
  'energia/torre_celular': {
    powerSupply: 5,
    powerRadius: 10,
    powerRelay: true,
    commsSupply: 160,
    commsSupplyByTier: [160, 380, 800],
    computeSupply: 60,
    computeSupplyByTier: [60, 140, 260],
  },
  'energia/compute_center': {
    computeSupply: 200,
    computeSupplyByTier: [200, 500, 1100],
    commsSupply: 40,
    powerDemand: 18,
  },
  'energia/torre_transmissao': { powerSupply: 0, powerRadius: 12, powerRelay: true },
  'energia/subestacao': {
    powerSupply: 180,
    powerSupplyByTier: [180, 450, 950],
    powerRadius: 18,
    powerRelay: true,
    powerRadiusBoost: 8,
  },
  'energia/termeletrica': { powerSupply: 90, powerRadius: 20, pollution: 14, pollutionRadius: 8 },
  'energia/usina_carvao': { powerSupply: 90, powerRadius: 20, pollution: 20, pollutionRadius: 10 },
  'energia/biodigestor': { powerSupply: 90, powerRadius: 18, pollution: 4, pollutionRadius: 5 },
  'energia/estacao_gas': { powerSupply: 90, powerRadius: 20, pollution: 8, pollutionRadius: 6 },
  'energia/usina_biomassa': { powerSupply: 90, powerRadius: 18, pollution: 6, pollutionRadius: 6 },
  'energia/usina_mare': {
    powerSupply: 140,
    powerRadius: 24,
    cleanEnergy: true,
    livabilityBoost: 3,
    livabilityRadius: 12,
  },
  'energia/parque_eolico': {
    powerSupply: 120,
    powerRadius: 24,
    cleanEnergy: true,
    livabilityBoost: 4,
    livabilityRadius: 14,
  },
  'energia/usina_cana': { powerSupply: 200, powerRadius: 26, pollution: 6, pollutionRadius: 6 },
  'energia/usina_solar': {
    powerSupply: 220,
    powerRadius: 28,
    cleanEnergy: true,
    livabilityBoost: 5,
    livabilityRadius: 14,
  },
  'energia/hidreletrica': {
    powerSupply: 360,
    powerRadius: 36,
    cleanEnergy: true,
    livabilityBoost: 6,
    livabilityRadius: 16,
  },
  'energia/usina_nuclear': {
    powerSupply: 800,
    powerRadius: 64,
    cleanEnergy: true,
  },
  'comercial/posto_recarga': {
    powerSupply: 15,
    powerRadius: 10,
    cleanEnergy: true,
  },
  'transporte/skyport_hub': {
    commsSupply: 15,
  },

  // === Agua (18) ===
  'agua/bomba_agua': { waterSupply: 35, waterRadius: 12 },
  'agua/caixa_dagua': { waterSupply: 40, waterRadius: 14 },
  'agua/poco_artesiano': { waterSupply: 140, waterSupplyByTier: [140, 320, 700], waterRadius: 16 },
  'agua/estacao_elevatoria': { waterSupply: 45, waterRadius: 16, waterRelay: true },
  'agua/estacao_filtragem': { waterSupply: 50, waterRadius: 14, livabilityBoost: 1, livabilityRadius: 8 },
  'agua/estacao_monitoramento': { waterSupply: 25, waterRadius: 12, livabilityBoost: 2, livabilityRadius: 8 },
  'agua/monitor_qualidade_agua': { waterSupply: 25, waterRadius: 12, livabilityBoost: 2, livabilityRadius: 8 },
  'agua/reservatorio': { waterSupply: 60, waterRadius: 16 },
  'agua/jardim_chuva': {
    waterSupply: 70,
    waterRadius: 14,
    livabilityBoost: 5,
    livabilityRadius: 12,
    pollutionMitigation: 8,
  },
  'agua/eta': { waterSupply: 120, waterRadius: 22 },
  'agua/ete': {
    waterSupply: 120,
    waterRadius: 22,
    livabilityBoost: 2,
    livabilityRadius: 10,
    pollutionMitigation: 12,
  },
  'agua/barragem_subterranea': { waterSupply: 120, waterRadius: 24 },
  'agua/centro_controle_perdas': { waterSupply: 120, waterRadius: 22, waterEfficiencyBonus: 0.05 },
  'agua/piscinao': { waterSupply: 120, waterRadius: 20, livabilityBoost: 2, livabilityRadius: 10 },
  'agua/jardim_flutuante': {
    waterSupply: 180,
    waterRadius: 24,
    livabilityBoost: 10,
    livabilityRadius: 18,
    pollutionMitigation: 15,
  },
  'agua/usina_reuso_agua': {
    waterSupply: 260,
    waterRadius: 28,
    livabilityBoost: 4,
    livabilityRadius: 14,
    pollutionMitigation: 10,
  },
  'agua/centro_pesquisa_agua': {
    waterSupply: 80,
    waterRadius: 20,
    computeSupply: 20,
    waterEfficiencyBonus: 0.2,
    livabilityBoost: 3,
    livabilityRadius: 12,
  },
  'agua/usina_dessalinizacao': { waterSupply: 320, waterRadius: 34 },

  // === Residuos (6) ===
  'residuos/ponto_coleta': { wasteCapacity: 35, livabilityBoost: 1, livabilityRadius: 8 },
  'residuos/ferro_velho': { wasteCapacity: 120, pollution: 8, pollutionRadius: 7 },
  'residuos/lixao': { wasteCapacity: 120, pollution: 14, pollutionRadius: 9 },
  'residuos/cooperativa_reciclagem': {
    wasteCapacity: 160,
    livabilityBoost: 3,
    livabilityRadius: 12,
    pollutionMitigation: 12,
  },
  'residuos/patio_compostagem': {
    wasteCapacity: 160,
    livabilityBoost: 3,
    livabilityRadius: 12,
    pollutionMitigation: 12,
  },
  'residuos/aterro_sanitario': { wasteCapacity: 300, pollution: 10, pollutionRadius: 9 },

  // === Publicos (14) ===
  'publicos/bombeiros': { livabilityBoost: 4, livabilityRadius: 14 },
  'publicos/policia': { livabilityBoost: 4, livabilityRadius: 14 },
  'publicos/posto_saude': { livabilityBoost: 4, livabilityRadius: 14 },
  'publicos/biblioteca': { livabilityBoost: 4, livabilityRadius: 14 },
  'publicos/cemiterio': { livabilityBoost: 5, livabilityRadius: 16 },
  'publicos/escola': { livabilityBoost: 6, livabilityRadius: 18 },
  'publicos/prefeitura': { livabilityBoost: 6, livabilityRadius: 24, civicEfficiencyBonus: 0.1, computeSupply: 10, commsSupply: 12 },
  'publicos/igreja_matriz': { livabilityBoost: 5, livabilityRadius: 18 },
  'publicos/monumento': { livabilityBoost: 5, livabilityRadius: 18 },
  'publicos/hospital': { livabilityBoost: 8, livabilityRadius: 22 },
  'publicos/centro_tecnologia': { livabilityBoost: 3, livabilityRadius: 14, computeSupply: 25, commsSupply: 15 },
  'publicos/centro_pesquisa': { livabilityBoost: 4, livabilityRadius: 18, computeSupply: 30, commsSupply: 10 },
  'publicos/museu': { livabilityBoost: 12, livabilityRadius: 26 },
  'publicos/universidade': { livabilityBoost: 10, livabilityRadius: 28, civicEfficiencyBonus: 0.05, computeSupply: 45, commsSupply: 12 },

  // === Parques (5) ===
  'parques/parede_verde': { livabilityBoost: 6, livabilityRadius: 10, pollutionMitigation: 10 },
  'parques/telhado_verde': { livabilityBoost: 7, livabilityRadius: 14, pollutionMitigation: 14 },
  'parques/ecoparque': { livabilityBoost: 12, livabilityRadius: 22, pollutionMitigation: 24 },
  'parques/parque_linear': { livabilityBoost: 12, livabilityRadius: 22, pollutionMitigation: 24 },
  'parques/parque': { livabilityBoost: 20, livabilityRadius: 32, pollutionMitigation: 36 },

  // === Lazer (5) ===
  'lazer/camping': { livabilityBoost: 7, livabilityRadius: 16, pollutionMitigation: 8 },
  'lazer/campo_varzea': { livabilityBoost: 7, livabilityRadius: 16, pollutionMitigation: 6 },
  'lazer/clube': { livabilityBoost: 7, livabilityRadius: 18, pollutionMitigation: 6 },
  'lazer/parque_diversoes': { livabilityBoost: 14, livabilityRadius: 24, pollutionMitigation: 8 },
  'lazer/estadio': { livabilityBoost: 18, livabilityRadius: 30, pollutionMitigation: 8 },
}

export interface UtilityNetworkResult {
  size: number
  powerGrid: Uint8Array
  waterGrid: Uint8Array
  livabilityGrid: Uint8Array
  pollutionGrid: Uint8Array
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
  poweredBuildingRatio: number
  wateredBuildingRatio: number
  roadConnectedRatio: number
  unconnectedBuildings: number
  avgLivability: number
  civicEfficiencyBonus: number
  waterEfficiencyBonus: number
  alerts: SimAlert[]
}

const DX = [1, -1, 0, 0]
const DZ = [0, 0, 1, -1]

function tierScale(tier: number): number {
  return 1 + Math.max(0, (tier || 1) - 1) * 0.25
}

function pickTieredSupply(
  base: number | undefined,
  byTier: readonly [number, number, number] | undefined,
  tier: number,
  scale: number,
): number {
  if (byTier) {
    const idx = !Number.isFinite(tier) || tier <= 1 ? 0 : tier === 2 ? 1 : 2
    return byTier[idx]
  }
  return base ? Math.round(base * scale) : 0
}

export function getTieredInfrastructureSupply(modelId: string, tier: number): {
  power: number
  water: number
  compute: number
  comms: number
} {
  const spec = getInfrastructureSpec(modelId)
  const scale = tierScale(tier)
  return {
    power: pickTieredSupply(spec.powerSupply, spec.powerSupplyByTier, tier, scale),
    water: pickTieredSupply(spec.waterSupply, spec.waterSupplyByTier, tier, scale),
    compute: pickTieredSupply(spec.computeSupply, spec.computeSupplyByTier, tier, scale),
    comms: pickTieredSupply(spec.commsSupply, spec.commsSupplyByTier, tier, scale),
  }
}

export function getInfrastructureSpec(modelId: string): InfrastructureSpec {
  const direct = INFRASTRUCTURE_SPECS[modelId]
  if (direct) return direct
  const cat = modelId.split('/')[0]
  if (cat === 'vegetacao' || modelId === 'terreno/arvores_mata' || modelId === 'agro/viveiro_mudas') {
    return { livabilityBoost: 2, livabilityRadius: 6, pollutionMitigation: 4 }
  }
  if (cat === 'beira_rio') {
    return { livabilityBoost: 3, livabilityRadius: 8, pollutionMitigation: 3 }
  }
  if (cat === 'industrial' && !modelId.includes('canteiro_obras')) {
    return { pollution: 10, pollutionRadius: 7 }
  }
  return {}
}

const COMPUTE_DEMAND_BY_MODEL: Record<string, number> = {
  'comercial/escritorio': 18,
  'comercial/banco': 14,
  'comercial/hotel': 8,
  'comercial/shopping': 14,
  'comercial/galeria_salas': 8,
  'comercial/predio_misto': 8,
  'comercial/posto_recarga': 6,
  'transporte/skyport_hub': 22,
  'transporte/estacao_trem': 12,
  'transporte/aeroporto': 32,
  'publicos/hospital': 10,
}

const COMMS_DEMAND_BY_MODEL: Record<string, number> = {
  'comercial/escritorio': 12,
  'comercial/banco': 10,
  'comercial/shopping': 12,
  'comercial/hotel': 8,
  'comercial/galeria_salas': 7,
  'comercial/predio_misto': 7,
  'transporte/skyport_hub': 10,
  'transporte/estacao_trem': 8,
  'transporte/aeroporto': 18,
  'publicos/hospital': 8,
}

const COMMS_PRODUCER_EXEMPT_MODELS = new Set([
  'publicos/prefeitura',
  'publicos/centro_tecnologia',
  'publicos/centro_pesquisa',
  'publicos/universidade',
  'energia/torre_celular',
  'energia/compute_center',
])

function buildingComputeDemand(b: SimBuildingInput, area: number, scale: number): number {
  const explicit = COMPUTE_DEMAND_BY_MODEL[b.modelId]
  if (explicit !== undefined) return Math.round(explicit * scale)
  const cat = b.modelId.split('/')[0]
  if (cat === 'residencial') return Math.round(area * 2 * scale)
  if (cat === 'comercial') return Math.round(area * 4 * scale)
  if (cat === 'industrial' && !b.modelId.includes('canteiro_obras')) {
    return Math.round(area * 5 * scale)
  }
  return 0
}

function buildingCommsDemand(b: SimBuildingInput, area: number, scale: number): number {
  const explicit = COMMS_DEMAND_BY_MODEL[b.modelId]
  if (explicit !== undefined) return Math.round(explicit * scale)
  if (COMMS_PRODUCER_EXEMPT_MODELS.has(b.modelId)) return 0
  const cat = b.modelId.split('/')[0]
  if (cat === 'residencial') return Math.round(area * 3 * scale)
  if (cat === 'comercial') return Math.round(area * 5 * scale)
  if (cat === 'industrial' && !b.modelId.includes('canteiro_obras')) {
    return Math.round(area * 4 * scale)
  }
  if (cat === 'publicos' || cat === 'lazer' || cat === 'transporte') {
    return Math.round(area * 3 * scale)
  }
  return 0
}

function buildingDemand(b: SimBuildingInput): {
  power: number
  water: number
  waste: number
  compute: number
  comms: number
  needsRoad: boolean
} {
  const cat = b.modelId.split('/')[0]
  const area = Math.max(1, b.w * b.h)
  const scale = tierScale(b.tier)
  const spec = getInfrastructureSpec(b.modelId)
  const compute = buildingComputeDemand(b, area, scale)
  const comms = buildingCommsDemand(b, area, scale)

  if (
    cat === 'vegetacao' ||
    cat === 'terreno' ||
    cat === 'mobiliario' ||
    cat === 'anexos' ||
    cat === 'beira_rio' ||
    cat === 'veiculos' ||
    cat === 'ruas'
  ) {
    return { power: 0, water: 0, waste: 0, compute: 0, comms: 0, needsRoad: false }
  }

  if (cat === 'parques') {
    return { power: 0, water: Math.round(area * 2), waste: 0, compute: 0, comms: 0, needsRoad: false }
  }

  if (cat === 'energia') {
    const power = spec.powerDemand ? Math.round(spec.powerDemand * scale) : 0
    return { power, water: Math.round(area * 2), waste: Math.round(area * 2), compute: 0, comms: 0, needsRoad: false }
  }
  if (cat === 'agua') {
    return { power: Math.round(area * 3), water: 0, waste: Math.round(area * 1), compute: 0, comms: 0, needsRoad: false }
  }
  if (cat === 'residuos') {
    return { power: Math.round(area * 3), water: Math.round(area * 2), waste: 0, compute: 0, comms: 0, needsRoad: true }
  }
  if (cat === 'residencial') {
    return {
      power: Math.round(area * 6 * scale),
      water: Math.round(area * 6 * scale),
      waste: Math.round(area * 5 * scale),
      compute,
      comms,
      needsRoad: true,
    }
  }
  if (cat === 'comercial') {
    return {
      power: Math.round(area * 9 * scale),
      water: Math.round(area * 7 * scale),
      waste: Math.round(area * 6 * scale),
      compute,
      comms,
      needsRoad: true,
    }
  }
  if (cat === 'industrial') {
    return {
      power: Math.round(area * 14 * scale),
      water: Math.round(area * 10 * scale),
      waste: Math.round(area * 12 * scale),
      compute,
      comms,
      needsRoad: true,
    }
  }
  if (cat === 'publicos' || cat === 'lazer' || cat === 'transporte') {
    return {
      power: Math.round(area * 7 * scale),
      water: Math.round(area * 6 * scale),
      waste: Math.round(area * 5 * scale),
      compute,
      comms,
      needsRoad: true,
    }
  }
  if (cat === 'agro') {
    return {
      power: Math.round(area * 5 * scale),
      water: Math.round(area * 9 * scale),
      waste: Math.round(area * 4 * scale),
      compute,
      comms: 0,
      needsRoad: true,
    }
  }
  return { power: Math.round(area * 4), water: Math.round(area * 4), waste: Math.round(area * 3), compute, comms, needsRoad: false }
}

interface BfsSeed {
  x: number
  z: number
  range: number
}

interface BfsRelay {
  x: number
  z: number
  range: number
}

/**
 * Multi-source BFS over a size x size grid.
 * Road tiles act as low-cost utility conduits (step cost 1); off-road tiles cost 2.
 * Relay tiles (e.g. transmission towers, substations, water booster pumps) re-energize
 * the wave once reached by an active source.
 */
function propagateUtilityBfs(
  size: number,
  roadMask: Uint8Array,
  seeds: BfsSeed[],
  relays: BfsRelay[],
): Uint8Array {
  const total = size * size
  const coverage = new Uint8Array(total)
  if (seeds.length === 0) return coverage

  const bestRemaining = new Int16Array(total)
  bestRemaining.fill(-1)

  const relayMap = new Int16Array(total)
  for (const r of relays) {
    if (r.x >= 0 && r.z >= 0 && r.x < size && r.z < size) {
      const idx = r.z * size + r.x
      if (r.range > relayMap[idx]) relayMap[idx] = r.range
    }
  }

  let maxRange = 1
  // Circular-safe typed queue (worst-case relaxations bounded by total * 4)
  const queue = new Int32Array(total * 4)
  let head = 0
  let tail = 0

  for (const s of seeds) {
    if (s.x < 0 || s.z < 0 || s.x >= size || s.z >= size) continue
    const range = Math.max(1, Math.round(s.range))
    if (range > maxRange) maxRange = range
    const idx = s.z * size + s.x
    if (range > bestRemaining[idx]) {
      bestRemaining[idx] = range
      queue[tail++] = idx
    }
  }

  while (head < tail) {
    const idx = queue[head++]
    const rem = bestRemaining[idx]
    if (rem <= 0) continue

    const x = idx % size
    const z = (idx - x) / size

    for (let d = 0; d < 4; d++) {
      const nx = x + DX[d]
      const nz = z + DZ[d]
      if (nx < 0 || nz < 0 || nx >= size || nz >= size) continue
      const nIdx = nz * size + nx
      const stepCost = roadMask[nIdx] ? 1 : 2
      let nextRem = rem - stepCost
      if (nextRem < 0) continue

      const relayRange = relayMap[nIdx]
      if (relayRange > nextRem) {
        nextRem = relayRange
        if (relayRange > maxRange) maxRange = relayRange
      }

      if (nextRem > bestRemaining[nIdx]) {
        bestRemaining[nIdx] = nextRem
        if (tail < queue.length) {
          queue[tail++] = nIdx
        }
      }
    }
  }

  for (let i = 0; i < total; i++) {
    const rem = bestRemaining[i]
    if (rem >= 0) {
      const pct = Math.max(15, Math.min(100, Math.round(((rem + 1) / (maxRange + 1)) * 100)))
      coverage[i] = pct
    }
  }

  return coverage
}

function addRadialField(
  field: Float32Array,
  size: number,
  cx: number,
  cz: number,
  radius: number,
  strength: number,
): void {
  if (strength <= 0 || radius <= 0) return
  const r = Math.ceil(radius)
  const minX = Math.max(0, Math.floor(cx - r))
  const maxX = Math.min(size - 1, Math.ceil(cx + r))
  const minZ = Math.max(0, Math.floor(cz - r))
  const maxZ = Math.min(size - 1, Math.ceil(cz + r))

  for (let z = minZ; z <= maxZ; z++) {
    const dz = z - cz
    for (let x = minX; x <= maxX; x++) {
      const dx = x - cx
      const dist = Math.hypot(dx, dz)
      if (dist > radius) continue
      const falloff = 1 - dist / (radius + 0.5)
      field[z * size + x] += strength * falloff
    }
  }
}

export function computeUtilityNetwork(snapshot: SimWorldSnapshot): UtilityNetworkResult {
  const size = snapshot.mapSize || SIM_WORLD_SIZE
  const total = size * size
  const roadMask = new Uint8Array(total)

  for (const road of snapshot.roads) {
    if (road.x >= 0 && road.z >= 0 && road.x < size && road.z < size) {
      roadMask[road.z * size + road.x] = 1
    }
  }

  // First pass: collect relays, substation boosts, and supply/demand totals
  let substationBoost = 0
  let waterEfficiencyBonus = 0
  let civicEfficiencyBonus = 0
  let rawPowerSupply = 0
  let rawWaterSupply = 0
  let rawComputeCenterSupply = 0
  let rawOtherComputeSupply = 0
  let rawCommsSupply = 0
  let wasteCapacity = 0
  let powerDemand = 0
  let waterDemand = 0
  let computeDemand = 0
  let commsDemand = 0
  let wasteDemand = 0

  const powerSeeds: BfsSeed[] = []
  const powerRelays: BfsRelay[] = []
  const waterSeeds: BfsSeed[] = []
  const waterRelays: BfsRelay[] = []

  const livabilityBoostField = new Float32Array(total)
  const pollutionRawField = new Float32Array(total)
  const mitigationField = new Float32Array(total)

  // Count substation radius bonus (capped at +16 so single substation adds +8, two add +16)
  for (const b of snapshot.placements) {
    const spec = getInfrastructureSpec(b.modelId)
    if (spec.powerRadiusBoost) {
      substationBoost = Math.min(16, substationBoost + spec.powerRadiusBoost)
    }
  }

  for (const b of snapshot.placements) {
    const spec = getInfrastructureSpec(b.modelId)
    const scale = tierScale(b.tier)
    const fp = { w: Math.max(1, b.w), h: Math.max(1, b.h) }
    const centerX = b.x + (fp.w - 1) * 0.5
    const centerZ = b.z + (fp.h - 1) * 0.5

    const powerOut = pickTieredSupply(spec.powerSupply, spec.powerSupplyByTier, b.tier, scale)
    const waterOut = pickTieredSupply(spec.waterSupply, spec.waterSupplyByTier, b.tier, scale)
    const computeOut = pickTieredSupply(spec.computeSupply, spec.computeSupplyByTier, b.tier, scale)
    const commsOut = pickTieredSupply(spec.commsSupply, spec.commsSupplyByTier, b.tier, scale)

    if (powerOut > 0) rawPowerSupply += powerOut
    if (waterOut > 0) rawWaterSupply += waterOut
    if (computeOut > 0) {
      if (b.modelId === 'energia/compute_center') {
        rawComputeCenterSupply += computeOut
      } else {
        rawOtherComputeSupply += computeOut
      }
    }
    if (commsOut > 0) rawCommsSupply += commsOut
    if (spec.wasteCapacity) wasteCapacity += Math.round(spec.wasteCapacity * scale)
    if (spec.waterEfficiencyBonus) waterEfficiencyBonus = Math.min(0.4, waterEfficiencyBonus + spec.waterEfficiencyBonus)
    if (spec.civicEfficiencyBonus) civicEfficiencyBonus = Math.min(0.25, civicEfficiencyBonus + spec.civicEfficiencyBonus)

    // Seed BFS from every tile of the building footprint
    for (let dx = 0; dx < fp.w; dx++) {
      for (let dz = 0; dz < fp.h; dz++) {
        const tx = b.x + dx
        const tz = b.z + dz
        if (spec.powerSupply && spec.powerSupply > 0 && spec.powerRadius) {
          powerSeeds.push({ x: tx, z: tz, range: spec.powerRadius + substationBoost })
        }
        if (spec.powerRelay && spec.powerRadius) {
          powerRelays.push({ x: tx, z: tz, range: spec.powerRadius + substationBoost })
        }
        if (spec.waterSupply && spec.waterSupply > 0 && spec.waterRadius) {
          waterSeeds.push({ x: tx, z: tz, range: spec.waterRadius })
        }
        if (spec.waterRelay && spec.waterRadius) {
          waterRelays.push({ x: tx, z: tz, range: spec.waterRadius })
        }
      }
    }

    if (spec.livabilityBoost && spec.livabilityRadius) {
      addRadialField(livabilityBoostField, size, centerX, centerZ, spec.livabilityRadius, spec.livabilityBoost * scale)
    }
    if (spec.pollution && spec.pollutionRadius) {
      addRadialField(pollutionRawField, size, centerX, centerZ, spec.pollutionRadius, spec.pollution)
    }
    if (spec.pollutionMitigation) {
      const mRadius = spec.livabilityRadius || spec.waterRadius || 12
      addRadialField(mitigationField, size, centerX, centerZ, mRadius, spec.pollutionMitigation * scale)
    }

    const dem = buildingDemand(b)
    powerDemand += dem.power
    waterDemand += dem.water
    computeDemand += dem.compute
    commsDemand += dem.comms
    wasteDemand += dem.waste
  }

  // Apply water research / loss-control positive efficiency bonus & power-compute coupling
  const powerSupply = Math.round(rawPowerSupply * (1 + civicEfficiencyBonus * 0.5))
  const waterSupply = Math.round(rawWaterSupply * (1 + waterEfficiencyBonus))
  const powerRatio = powerDemand === 0 ? 1 : powerSupply / powerDemand
  const computePowerFactor = powerDemand > 0 && powerRatio < 0.7 ? Math.max(0, powerRatio) : 1
  const effectiveRawComputeSupply = rawOtherComputeSupply + rawComputeCenterSupply * computePowerFactor
  const computeSupply = Math.round(effectiveRawComputeSupply * (1 + civicEfficiencyBonus * 0.5))
  const commsSupply = Math.round(rawCommsSupply * (1 + civicEfficiencyBonus * 0.5))

  const powerGrid = propagateUtilityBfs(size, roadMask, powerSeeds, powerRelays)
  const waterGrid = propagateUtilityBfs(size, roadMask, waterSeeds, waterRelays)

  const livabilityGrid = new Uint8Array(total)
  const pollutionGrid = new Uint8Array(total)
  const BASE_LIVABILITY = 55

  for (let i = 0; i < total; i++) {
    const netPoll = Math.max(0, pollutionRawField[i] - mitigationField[i])
    pollutionGrid[i] = Math.min(100, Math.round(netPoll * 2))
    const rawLiv = BASE_LIVABILITY + livabilityBoostField[i] - netPoll * 0.8
    // Positive-gain floor: even polluted tiles never drop below 25
    livabilityGrid[i] = Math.max(25, Math.min(100, Math.round(rawLiv)))
  }

  // Evaluate building-level coverage & road adjacency
  let powerNeedBuildings = 0
  let poweredBuildings = 0
  let waterNeedBuildings = 0
  let wateredBuildings = 0
  let roadNeedBuildings = 0
  let roadConnectedBuildings = 0
  let livabilitySum = 0
  let livabilityCount = 0

  for (const b of snapshot.placements) {
    const dem = buildingDemand(b)
    const fp = { w: Math.max(1, b.w), h: Math.max(1, b.h) }

    let hasPower = false
    let hasWater = false
    let hasRoad = false
    let tileLivSum = 0
    let tileCount = 0

    for (let dx = 0; dx < fp.w; dx++) {
      for (let dz = 0; dz < fp.h; dz++) {
        const tx = b.x + dx
        const tz = b.z + dz
        if (tx < 0 || tz < 0 || tx >= size || tz >= size) continue
        const idx = tz * size + tx
        if (powerGrid[idx] > 0) hasPower = true
        if (waterGrid[idx] > 0) hasWater = true
        tileLivSum += livabilityGrid[idx]
        tileCount++

        if (dem.needsRoad && !hasRoad) {
          for (let d = 0; d < 4; d++) {
            const nx = tx + DX[d]
            const nz = tz + DZ[d]
            if (nx >= 0 && nz >= 0 && nx < size && nz < size && roadMask[nz * size + nx]) {
              hasRoad = true
              break
            }
          }
        }
      }
    }

    if (dem.power > 0) {
      powerNeedBuildings++
      if (hasPower) poweredBuildings++
    }
    if (dem.water > 0) {
      waterNeedBuildings++
      if (hasWater) wateredBuildings++
    }
    if (dem.needsRoad) {
      roadNeedBuildings++
      if (hasRoad) roadConnectedBuildings++
    }
    if (tileCount > 0) {
      livabilitySum += tileLivSum / tileCount
      livabilityCount++
    }
  }

  const poweredBuildingRatio = powerNeedBuildings === 0 ? 1 : poweredBuildings / powerNeedBuildings
  const wateredBuildingRatio = waterNeedBuildings === 0 ? 1 : wateredBuildings / waterNeedBuildings
  const roadConnectedRatio = roadNeedBuildings === 0 ? 1 : roadConnectedBuildings / roadNeedBuildings
  const unconnectedBuildings = roadNeedBuildings - roadConnectedBuildings
  const avgLivability = livabilityCount === 0 ? BASE_LIVABILITY : Math.round(livabilitySum / livabilityCount)

  // Gentle, non-punitive health-check alerts (for HUD & Phase 6 Agent Planner)
  const alerts: SimAlert[] = []
  if (powerDemand > 0 && powerSupply < powerDemand) {
    alerts.push({
      code: 'power_deficit',
      severity: 'hint',
      messageKey: 'town.sim.alert.power_deficit',
      params: { supply: powerSupply, demand: powerDemand },
    })
  } else if (powerNeedBuildings > 0 && poweredBuildingRatio < 0.85) {
    alerts.push({
      code: 'power_coverage_gap',
      severity: 'info',
      messageKey: 'town.sim.alert.power_coverage_gap',
      params: { coveredPct: Math.round(poweredBuildingRatio * 100) },
    })
  }

  if (waterDemand > 0 && waterSupply < waterDemand) {
    alerts.push({
      code: 'water_deficit',
      severity: 'hint',
      messageKey: 'town.sim.alert.water_deficit',
      params: { supply: waterSupply, demand: waterDemand },
    })
  } else if (waterNeedBuildings > 0 && wateredBuildingRatio < 0.85) {
    alerts.push({
      code: 'water_coverage_gap',
      severity: 'info',
      messageKey: 'town.sim.alert.water_coverage_gap',
      params: { coveredPct: Math.round(wateredBuildingRatio * 100) },
    })
  }

  if (computeDemand > 0 && computeSupply < computeDemand) {
    alerts.push({
      code: 'compute_deficit',
      severity: 'hint',
      messageKey: 'town.sim.alert.compute_deficit',
      params: { supply: computeSupply, demand: computeDemand },
    })
  }

  if (commsDemand > 0 && commsSupply < commsDemand) {
    alerts.push({
      code: 'comms_deficit',
      severity: 'hint',
      messageKey: 'town.sim.alert.comms_deficit',
      params: { supply: commsSupply, demand: commsDemand },
    })
  }

  if (wasteDemand > 0 && wasteCapacity < wasteDemand) {
    alerts.push({
      code: 'waste_deficit',
      severity: 'info',
      messageKey: 'town.sim.alert.waste_deficit',
      params: { capacity: wasteCapacity, demand: wasteDemand },
    })
  }

  if (avgLivability < 55 && snapshot.placements.length > 0) {
    alerts.push({
      code: 'low_livability',
      severity: 'info',
      messageKey: 'town.sim.alert.low_livability',
      params: { livability: avgLivability },
    })
  }

  if (unconnectedBuildings > 0) {
    alerts.push({
      code: 'unconnected_buildings',
      severity: 'info',
      messageKey: 'town.sim.alert.unconnected_buildings',
      params: { count: unconnectedBuildings },
    })
  }

  return {
    size,
    powerGrid,
    waterGrid,
    livabilityGrid,
    pollutionGrid,
    powerSupply,
    powerDemand,
    waterSupply,
    waterDemand,
    computeSupply,
    computeDemand,
    commsSupply,
    commsDemand,
    wasteCapacity,
    wasteDemand,
    poweredBuildingRatio,
    wateredBuildingRatio,
    roadConnectedRatio,
    unconnectedBuildings,
    avgLivability,
    civicEfficiencyBonus,
    waterEfficiencyBonus,
    alerts,
  }
}
