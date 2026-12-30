import type {
  CityMetrics,
  SimAlert,
  SimBuildingInput,
  SimWorldSnapshot,
  UtilityStatus,
  UtilitySupplyDemand,
} from './sim-protocol'
import type { UtilityNetworkResult } from './utility-net'

export const MIN_PROSPERITY_MULTIPLIER = 0.5
export const MAX_PROSPERITY_MULTIPLIER = 1.5

export function buildUtilitySupplyDemand(supply: number, demand: number): UtilitySupplyDemand {
  const safeSupply = Math.max(0, Math.round(supply))
  const safeDemand = Math.max(0, Math.round(demand))
  if (safeDemand === 0) {
    return { supply: safeSupply, demand: 0, ratio: 1, status: 'ok' }
  }
  const rawRatio = safeSupply / safeDemand
  const ratio = Number(rawRatio.toFixed(3))
  const status: UtilityStatus = safeSupply >= safeDemand ? 'ok' : rawRatio >= 0.7 ? 'tight' : 'shortage'
  return { supply: safeSupply, demand: safeDemand, ratio, status }
}

/** Population contributions by residential (and hotel) modelId. */
const POPULATION_BY_MODEL: Record<string, number> = {
  'residencial/casa_simples': 8,
  'residencial/casa_simples_b': 8,
  'residencial/casa_simples_precario': 4,
  'residencial/casas_geminadas_precario': 4,
  'residencial/casa_economica': 10,
  'residencial/casa_madeira_sul': 10,
  'residencial/casa_simples_c': 10,
  'residencial/casa_simples_regular': 10,
  'residencial/casa_media': 14,
  'residencial/casas_comunidade': 16,
  'residencial/casas_geminadas': 16,
  'residencial/casas_geminadas_b': 16,
  'residencial/casas_geminadas_regular': 16,
  'residencial/casa_medio_alta': 20,
  'residencial/palafitas': 16,
  'residencial/casa_sobrado': 22,
  'residencial/casa_sotao': 22,
  'residencial/casa_terraco': 22,
  'residencial/casa_encosta': 26,
  'residencial/predio_apartamentos': 34,
  'residencial/predio_apartamentos_precario': 34,
  'residencial/predio_apartamentos_regular': 34,
  'residencial/predio_economico': 34,
  'residencial/conjunto_habitacional': 55,
  'residencial/condominio_guarita': 85,
  'residencial/casa_alto_padrao': 100,
  'residencial/predio_alto': 52,
  'comercial/hotel': 24,
  'transporte/skyport_hub': 30,
}

/** Job contributions by commercial / industrial / agro / public / transport modelId. */
const JOBS_BY_MODEL: Record<string, number> = {
  'comercial/loja_simples': 6,
  'comercial/loja_esquina': 10,
  'comercial/posto_recarga': 4,
  'comercial/mercado': 14,
  'comercial/posto_combustivel': 12,
  'comercial/restaurante': 14,
  'comercial/banco': 18,
  'comercial/hotel': 16,
  'comercial/escritorio': 30,
  'comercial/feira_livre': 32,
  'comercial/galeria_salas': 24,
  'comercial/predio_misto': 24,
  'comercial/shopping': 75,
  'industrial/galpao': 14,
  'industrial/galpao_chapa': 14,
  'industrial/oficina': 14,
  'industrial/alambique': 35,
  'industrial/marmoraria': 35,
  'industrial/olaria': 35,
  'industrial/pavilhao_arco': 35,
  'industrial/serraria': 35,
  'industrial/fabrica': 51,
  'industrial/torrefacao_cafe': 51,
  'industrial/porto': 65,
  'industrial/pavilhao_vidro': 75,
  'agro/areal_rio': 22,
  'agro/curral_leiteria': 22,
  'agro/granja_aves': 22,
  'agro/piscicultura': 22,
  'agro/sede_sitio': 22,
  'agro/silos_graos': 22,
  'agro/pedreira': 40,
  'transporte/rodoviaria': 16,
  'transporte/skyport_hub': 24,
  'transporte/estacao_trem': 24,
  'transporte/aeroporto': 60,
}

/** Transit hubs reduce city-wide congestion. */
const CONGESTION_RELIEF_BY_MODEL: Record<string, number> = {
  'transporte/rodoviaria': 0.08,
  'transporte/skyport_hub': 0.14,
  'transporte/estacao_trem': 0.15,
  'transporte/aeroporto': 0.1,
}

function tierScale(tier: number): number {
  return 1 + Math.max(0, (tier || 1) - 1) * 0.25
}

function clamp(v: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, v))
}

export function buildingPopulation(b: SimBuildingInput): number {
  const base = POPULATION_BY_MODEL[b.modelId]
  if (base !== undefined) return Math.round(base * tierScale(b.tier))
  if (b.modelId.startsWith('residencial/')) {
    return Math.round(10 * Math.max(1, b.w * b.h) * tierScale(b.tier))
  }
  return 0
}

export function buildingJobs(b: SimBuildingInput): number {
  const base = JOBS_BY_MODEL[b.modelId]
  if (base !== undefined) return Math.round(base * tierScale(b.tier))
  const cat = b.modelId.split('/')[0]
  if (cat === 'comercial') return Math.round(12 * Math.max(1, b.w * b.h) * tierScale(b.tier))
  if (cat === 'industrial' && !b.modelId.includes('canteiro_obras')) {
    return Math.round(18 * Math.max(1, b.w * b.h) * tierScale(b.tier))
  }
  if (cat === 'publicos') return Math.round(8 * Math.max(1, b.w * b.h) * tierScale(b.tier))
  if (cat === 'lazer') return Math.round(6 * Math.max(1, b.w * b.h) * tierScale(b.tier))
  return 0
}

/**
 * Compute rotor animation speed factor for GLB built-in `pas_` / `gira_` nodes
 * (wind turbines, ferris wheel, etc.) based on power availability.
 */
export function computeRotorSpeedFactor(powerSatisfaction: number): number {
  const safe = clamp(powerSatisfaction, 0, 1)
  return Number((0.25 + safe * 1.0).toFixed(3))
}

/**
 * Positive-gain RCI economy & prosperity calculator.
 *
 * Strictly enforces the zero-punishment guarantee:
 * - Never causes bankruptcy, debt, or building abandonment.
 * - `prosperityMultiplier` is strictly clamped to [0.5, 1.5].
 * - Full power + water + waste + greenery + road + job balance yields 1.5x.
 * - Severe shortages or congestion smoothly floor at 0.5x with gentle hints.
 */
export function computeCityEconomy(params: {
  snapshot: SimWorldSnapshot
  utility: UtilityNetworkResult
  rawCongestion: number
}): CityMetrics {
  const { snapshot, utility, rawCongestion } = params

  let population = 0
  let jobs = 0
  let transitRelief = 0

  for (const b of snapshot.placements) {
    population += buildingPopulation(b)
    jobs += buildingJobs(b)
    const relief = CONGESTION_RELIEF_BY_MODEL[b.modelId]
    if (relief) transitRelief += relief
  }

  const congestion = Number(clamp(rawCongestion - Math.min(0.45, transitRelief), 0, 1).toFixed(3))

  // Component satisfaction scores in [0, 1]
  const powerCapacityScore =
    utility.powerDemand === 0 ? 1 : clamp(utility.powerSupply / utility.powerDemand, 0, 1)
  const powerScore = powerCapacityScore * 0.65 + utility.poweredBuildingRatio * 0.35

  const waterCapacityScore =
    utility.waterDemand === 0 ? 1 : clamp(utility.waterSupply / utility.waterDemand, 0, 1)
  const waterScore = waterCapacityScore * 0.65 + utility.wateredBuildingRatio * 0.35

  const wasteScore =
    utility.wasteDemand === 0 ? 1 : clamp(utility.wasteCapacity / utility.wasteDemand, 0, 1)

  // Livability score: 50 -> 0.4, 80+ -> 1.0
  const livabilityScore = clamp((utility.avgLivability - 25) / 55, 0, 1)
  const roadScore = clamp(utility.roadConnectedRatio, 0, 1)
  const trafficFlowScore = clamp(1 - congestion, 0, 1)

  // Jobs-to-population harmony (1.0 when balanced or city is still empty)
  let jobsHarmony = 1
  if (population > 0 || jobs > 0) {
    const hi = Math.max(population, jobs, 1)
    const lo = Math.min(population, jobs)
    jobsHarmony = clamp(lo / hi, 0, 1)
  }

  // Weighted composite score in [0, 1] + civic bonus (e.g. Prefeitura)
  const weightedScore =
    powerScore * 0.25 +
    waterScore * 0.22 +
    livabilityScore * 0.18 +
    roadScore * 0.12 +
    trafficFlowScore * 0.10 +
    wasteScore * 0.07 +
    jobsHarmony * 0.06 +
    utility.civicEfficiencyBonus * 0.35

  // Map [0, 1] -> [0.5, 1.5], strictly clamped so city can NEVER go below 0.5x or above 1.5x
  const prosperityMultiplier = Number(
    clamp(MIN_PROSPERITY_MULTIPLIER + clamp(weightedScore, 0, 1) * 1.0, MIN_PROSPERITY_MULTIPLIER, MAX_PROSPERITY_MULTIPLIER).toFixed(3),
  )

  const alerts: SimAlert[] = [...utility.alerts]
  if (congestion >= 0.65) {
    alerts.push({
      code: 'traffic_congestion',
      severity: 'hint',
      messageKey: 'town.sim.alert.traffic_congestion',
      params: { congestionPct: Math.round(congestion * 100) },
    })
  }
  if (population > 30 && jobs < population * 0.45) {
    alerts.push({
      code: 'jobs_shortage',
      severity: 'info',
      messageKey: 'town.sim.alert.jobs_shortage',
      params: { population, jobs },
    })
  } else if (jobs > 30 && population < jobs * 0.45) {
    alerts.push({
      code: 'housing_shortage',
      severity: 'info',
      messageKey: 'town.sim.alert.housing_shortage',
      params: { population, jobs },
    })
  }

  return {
    population,
    jobs,
    powerSupply: utility.powerSupply,
    powerDemand: utility.powerDemand,
    waterSupply: utility.waterSupply,
    waterDemand: utility.waterDemand,
    computeSupply: utility.computeSupply,
    computeDemand: utility.computeDemand,
    commsSupply: utility.commsSupply,
    commsDemand: utility.commsDemand,
    wasteCapacity: utility.wasteCapacity,
    wasteDemand: utility.wasteDemand,
    utilities: {
      power: buildUtilitySupplyDemand(utility.powerSupply, utility.powerDemand),
      computeGrid: buildUtilitySupplyDemand(utility.computeSupply, utility.computeDemand),
      comms: buildUtilitySupplyDemand(utility.commsSupply, utility.commsDemand),
      water: buildUtilitySupplyDemand(utility.waterSupply, utility.waterDemand),
    },
    livability: utility.avgLivability,
    congestion,
    roadCoverage: Number(utility.roadConnectedRatio.toFixed(3)),
    powerCoverage: Number(utility.poweredBuildingRatio.toFixed(3)),
    waterCoverage: Number(utility.wateredBuildingRatio.toFixed(3)),
    prosperityMultiplier,
    rotorSpeedFactor: computeRotorSpeedFactor(powerScore),
    alerts,
  }
}

/** Estimate passive base daily credits from city size for closed-form offline catch-up. */
export function estimateBaseDailyCredits(metrics: Pick<CityMetrics, 'population' | 'jobs'>): number {
  return Math.round(metrics.population * 0.6 + metrics.jobs * 0.8)
}
