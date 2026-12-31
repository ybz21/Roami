// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { FALLBACK_CATALOG, buildPreviewState } from '../catalog'
import {
  MAX_PROSPERITY_MULTIPLIER,
  MIN_PROSPERITY_MULTIPLIER,
  buildUtilitySupplyDemand,
  computeCityEconomy,
} from './economy-rci'
import { TownSimEngine } from './sim-engine'
import {
  MAX_ACTIVE_VEHICLES,
  SIM_CHUNK_SIZE,
  SIM_WORLD_SIZE,
  TRAFFIC_STRIDE,
  VEHICLE_KINDS,
  type SimBuildingInput,
  type SimCommand,
  type SimEvent,
  type SimRoadInput,
  type SimWorldSnapshot,
} from './sim-protocol'
import { TrafficRouter } from './traffic-router'
import { useTownSimulation } from './useTownSimulation'
import { INFRASTRUCTURE_SPECS, computeUtilityNetwork } from './utility-net'
import {
  MAX_OFFLINE_CATCHUP_MS,
  REAL_MS_PER_GAME_DAY,
  advanceWorldClock,
  catchUpWorldClockOffline,
  createRealtimeWorldClock,
  createWorldClock,
  formatUtcOffsetLabel,
  getLocalRealHour,
  pauseWorldClock,
} from './world-clock'

function makeSnapshot(overrides: Partial<SimWorldSnapshot> = {}): SimWorldSnapshot {
  return {
    version: 1,
    seed: 20261226,
    mapSize: SIM_WORLD_SIZE,
    chunkSize: SIM_CHUNK_SIZE,
    cityLevel: 10,
    unlockedDistricts: ['chunk_3_3'],
    roads: [],
    placements: [],
    ...overrides,
  }
}

function makeBuilding(
  id: string,
  modelId: string,
  x: number,
  z: number,
  w = 1,
  h = 1,
  tier = 1,
): SimBuildingInput {
  return { id, modelId, x, z, w, h, tier, rot: 0 }
}

function makeCrossRoads(originX = 48, originZ = 48): SimRoadInput[] {
  const roads: SimRoadInput[] = []
  for (let i = 1; i <= 14; i++) {
    roads.push({ x: originX + i, z: originZ + 7, kind: 'asphalt' })
    if (i !== 7) roads.push({ x: originX + 7, z: originZ + i, kind: 'asphalt' })
  }
  return roads
}

describe('Roami City Phase 4: World Clock & 48h Closed-Form Offline Catch-Up', () => {
  it('advances 1 game day per 15 real minutes at 1x and scales with 2x / 4x speeds', () => {
    const start = createWorldClock({ nowMs: 10_000, day: 1, timeOfDay: 0, speed: 1 })
    expect(start.phase).toBe('night')
    expect(start.day).toBe(1)

    // 15 minutes at 1x = exactly 1 full game day
    const afterOneDay = advanceWorldClock(start, REAL_MS_PER_GAME_DAY)
    expect(afterOneDay.day).toBe(2)
    expect(afterOneDay.timeOfDay).toBeCloseTo(0, 5)

    // 6 game hours (quarter day = 3.75 min real) -> dawn (06:00)
    const atDawn = advanceWorldClock(start, REAL_MS_PER_GAME_DAY * 0.25)
    expect(atDawn.phase).toBe('dawn')
    expect(atDawn.hour).toBeCloseTo(6, 3)

    // 12 game hours -> day (12:00), peak sunElevation = 1
    const atNoon = advanceWorldClock(start, REAL_MS_PER_GAME_DAY * 0.5)
    expect(atNoon.phase).toBe('day')
    expect(atNoon.sunElevation).toBeCloseTo(1, 3)
    expect(atNoon.daylight).toBeCloseTo(1, 3)

    // 18 game hours -> dusk (18:00)
    const atDusk = advanceWorldClock(start, REAL_MS_PER_GAME_DAY * 0.75)
    expect(atDusk.phase).toBe('dusk')

    // 4x speed completes 1 full game day in 1/4 the real time
    const fastStart = createWorldClock({ nowMs: 10_000, day: 1, timeOfDay: 0, speed: 4 })
    const fastOneDay = advanceWorldClock(fastStart, REAL_MS_PER_GAME_DAY / 4)
    expect(fastOneDay.day).toBe(2)
    expect(fastOneDay.timeOfDay).toBeCloseTo(0, 5)
  })

  it('executes O(1) closed-form offline catch-up and strictly caps at 48 real hours', () => {
    const baseMs = 1_700_000_000_000
    const clock = pauseWorldClock(
      createWorldClock({ nowMs: baseMs, day: 1, timeOfDay: 0, speed: 1 }),
      baseMs,
    )

    // 1 hour offline -> 4 game days, uncapped
    const oneHour = catchUpWorldClockOffline({
      clock,
      nowMs: baseMs + 60 * 60 * 1000,
      baseDailyCredits: 100,
      prosperityMultiplier: 1.5,
    })
    expect(oneHour.report.capped).toBe(false)
    expect(oneHour.report.gameDaysElapsed).toBeCloseTo(4, 4)
    expect(oneHour.report.accruedCredits).toBe(600)
    expect(oneHour.clock.day).toBe(5)
    expect(oneHour.clock.paused).toBe(false)

    // 48 hours offline -> exactly at cap, not flagged as capped
    const exactCap = catchUpWorldClockOffline({
      clock,
      nowMs: baseMs + MAX_OFFLINE_CATCHUP_MS,
      baseDailyCredits: 100,
      prosperityMultiplier: 1.0,
    })
    expect(exactCap.report.capped).toBe(false)
    expect(exactCap.report.appliedRealMs).toBe(MAX_OFFLINE_CATCHUP_MS)
    expect(exactCap.report.gameDaysElapsed).toBeCloseTo(192, 4) // 48h / 15m = 192 game days
    expect(exactCap.report.accruedCredits).toBe(19200)

    // 120 hours (5 days) offline -> strictly capped at 48h, instant closed-form execution
    const t0 = performance.now()
    const overCap = catchUpWorldClockOffline({
      clock,
      nowMs: baseMs + 120 * 60 * 60 * 1000,
      baseDailyCredits: 100,
      prosperityMultiplier: 1.0,
    })
    const elapsedMs = performance.now() - t0
    expect(overCap.report.capped).toBe(true)
    expect(overCap.report.appliedRealMs).toBe(MAX_OFFLINE_CATCHUP_MS)
    expect(overCap.report.gameDaysElapsed).toBeCloseTo(192, 4)
    expect(overCap.clock.day).toBe(exactCap.clock.day)
    expect(elapsedMs).toBeLessThan(20)
  })

  it('does not drift while paused', () => {
    const paused = createWorldClock({ nowMs: 5000, day: 3, timeOfDay: 0.4, speed: 4, paused: true })
    const after = advanceWorldClock(paused, 60_000)
    expect(after.day).toBe(3)
    expect(after.timeOfDay).toBe(paused.timeOfDay)
    expect(after.totalGameMinutes).toBe(paused.totalGameMinutes)
    expect(after.paused).toBe(true)
  })
})

describe('Roami City Phase 4: Full-Category Infrastructure BFS & Positive-Gain Economy', () => {
  it('covers every single modelId in energia(15), agua(18), residuos(6), publicos(14), parques(5), lazer(5)', () => {
    const expectedCounts: Record<string, number> = {
      energia: 15,
      agua: 18,
      residuos: 6,
      publicos: 14,
      parques: 5,
      lazer: 5,
    }

    for (const [category, count] of Object.entries(expectedCounts)) {
      const items = FALLBACK_CATALOG.items.filter((i) => i.category === category)
      expect(items.length).toBe(count)
      for (const item of items) {
        expect(
          INFRASTRUCTURE_SPECS[item.modelId],
          `Missing INFRASTRUCTURE_SPECS entry for ${item.modelId}`,
        ).toBeDefined()
      }
    }
  })

  it('propagates power/water via BFS along roads, extends with substation, and mitigates pollution with parks', () => {
    const roads = makeCrossRoads(48, 48)
    // Add an extended road corridor to the east to test substation radius boost
    for (let x = 63; x <= 78; x++) {
      roads.push({ x, z: 55, kind: 'asphalt' })
    }

    const baseSnap = makeSnapshot({
      roads,
      placements: [
        makeBuilding('p1', 'energia/usina_carvao', 50, 53, 2, 2),
        makeBuilding('w1', 'agua/eta', 52, 53, 2, 2),
        makeBuilding('h1', 'residencial/casa_simples', 54, 54, 1, 1),
        makeBuilding('h_far', 'residencial/casa_simples', 75, 54, 1, 1),
      ],
    })
    const baseUtil = computeUtilityNetwork(baseSnap)
    expect(baseUtil.powerSupply).toBe(90)
    expect(baseUtil.waterSupply).toBe(120)
    // Nearby house is powered & watered
    expect(baseUtil.powerGrid[54 * SIM_WORLD_SIZE + 54]).toBeGreaterThan(0)
    expect(baseUtil.waterGrid[54 * SIM_WORLD_SIZE + 54]).toBeGreaterThan(0)

    // Adding substation boosts power reach +8 tiles to cover the distant house along the road
    const withSubstation = computeUtilityNetwork(
      makeSnapshot({
        roads,
        placements: [
          ...baseSnap.placements,
          makeBuilding('sub1', 'energia/subestacao', 60, 53, 2, 2),
        ],
      }),
    )
    expect(withSubstation.powerGrid[54 * SIM_WORLD_SIZE + 75]).toBeGreaterThan(0)

    // Adding eco park + floating garden mitigates coal pollution and boosts livability
    const withGreen = computeUtilityNetwork(
      makeSnapshot({
        roads,
        placements: [
          ...baseSnap.placements,
          makeBuilding('pk1', 'parques/ecoparque', 51, 56, 3, 3),
          makeBuilding('fg1', 'agua/jardim_flutuante', 55, 56, 3, 3),
        ],
      }),
    )
    const idxNearCoal = 54 * SIM_WORLD_SIZE + 54
    expect(withGreen.livabilityGrid[idxNearCoal]).toBeGreaterThan(baseUtil.livabilityGrid[idxNearCoal])
    expect(withGreen.pollutionGrid[idxNearCoal]).toBeLessThanOrEqual(baseUtil.pollutionGrid[idxNearCoal])
  })

  it('strictly bounds prosperityMultiplier within [0.5, 1.5] and never causes bankruptcy', () => {
    // 1. Worst-case blackout / no water / no roads / heavy pollution / severe congestion
    const deficitSnap = makeSnapshot({
      roads: [],
      placements: [
        makeBuilding('r1', 'residencial/predio_alto', 50, 50, 1, 1),
        makeBuilding('r2', 'residencial/predio_alto', 52, 50, 1, 1),
        makeBuilding('r3', 'residencial/predio_alto', 54, 50, 1, 1),
        makeBuilding('i1', 'industrial/fabrica', 50, 52, 2, 2),
        makeBuilding('i2', 'industrial/fabrica', 52, 52, 2, 2),
      ],
    })
    const deficitUtil = computeUtilityNetwork(deficitSnap)
    const deficitMetrics = computeCityEconomy({
      snapshot: deficitSnap,
      utility: deficitUtil,
      rawCongestion: 1.0,
    })

    expect(deficitMetrics.prosperityMultiplier).toBeGreaterThanOrEqual(MIN_PROSPERITY_MULTIPLIER)
    expect(deficitMetrics.prosperityMultiplier).toBeLessThanOrEqual(0.65)
    expect(deficitMetrics.alerts.some((a) => a.code === 'power_deficit')).toBe(true)
    expect(deficitMetrics.alerts.some((a) => a.code === 'water_deficit')).toBe(true)
    expect(deficitMetrics.alerts.some((a) => a.code === 'traffic_congestion')).toBe(true)
    // All alerts are gentle (info/hint), never destructive
    expect(deficitMetrics.alerts.every((a) => a.severity === 'info' || a.severity === 'hint')).toBe(true)

    // 2. Thriving green, balanced, well-supplied city -> reaches exact 1.5x cap
    const roads = makeCrossRoads(48, 48)
    const thrivingSnap = makeSnapshot({
      roads,
      placements: [
        makeBuilding('r1', 'residencial/predio_apartamentos', 50, 54, 1, 1),
        makeBuilding('r2', 'residencial/conjunto_habitacional', 52, 53, 2, 2),
        makeBuilding('c1', 'comercial/escritorio', 51, 54, 1, 1),
        makeBuilding('e1', 'energia/usina_nuclear', 50, 49, 4, 4),
        makeBuilding('cc1', 'energia/compute_center', 54, 49, 2, 2),
        makeBuilding('cell1', 'energia/torre_celular', 54, 54, 1, 1),
        makeBuilding('w1', 'agua/usina_dessalinizacao', 56, 49, 3, 3),
        makeBuilding('ws1', 'residuos/cooperativa_reciclagem', 56, 53, 2, 2),
        makeBuilding('pk1', 'parques/parque', 50, 56, 4, 4),
        makeBuilding('pb1', 'publicos/prefeitura', 56, 56, 2, 2),
        makeBuilding('tr1', 'transporte/estacao_trem', 58, 56, 2, 2),
      ],
    })
    const thrivingUtil = computeUtilityNetwork(thrivingSnap)
    const thrivingMetrics = computeCityEconomy({
      snapshot: thrivingSnap,
      utility: thrivingUtil,
      rawCongestion: 0.05,
    })

    expect(thrivingMetrics.prosperityMultiplier).toBe(MAX_PROSPERITY_MULTIPLIER)
    expect(thrivingMetrics.powerCoverage).toBe(1)
    expect(thrivingMetrics.waterCoverage).toBe(1)
    expect(thrivingMetrics.roadCoverage).toBe(1)
    expect(thrivingMetrics.rotorSpeedFactor).toBe(1.25)
    expect(thrivingMetrics.alerts.filter((a) => a.severity === 'hint')).toHaveLength(0)
  })

  it('computes 4-utility supply/demand/ratio/status (power, computeGrid, comms, water) and power-compute coupling', () => {
    // Threshold checks: ok (>=100% or 0 demand), tight (70%-99%), shortage (<70%)
    expect(buildUtilitySupplyDemand(0, 0)).toEqual({ supply: 0, demand: 0, ratio: 1, status: 'ok' })
    expect(buildUtilitySupplyDemand(100, 100)).toEqual({ supply: 100, demand: 100, ratio: 1, status: 'ok' })
    expect(buildUtilitySupplyDemand(99, 100)).toEqual({ supply: 99, demand: 100, ratio: 0.99, status: 'tight' })
    expect(buildUtilitySupplyDemand(70, 100)).toEqual({ supply: 70, demand: 100, ratio: 0.7, status: 'tight' })
    expect(buildUtilitySupplyDemand(69, 100)).toEqual({ supply: 69, demand: 100, ratio: 0.69, status: 'shortage' })

    // Residential + shop + CBD office + factory + skyport hub without utility supply -> shortages on power/compute/water;
    // skyport_hub provides +15 low-altitude comms beacon against 46 comms demand -> comms shortage as well.
    const demandSnap = makeSnapshot({
      roads: makeCrossRoads(48, 48),
      placements: [
        makeBuilding('home1', 'residencial/casa_simples', 49, 54, 1, 1), // compute 2, comms 3
        makeBuilding('shop1', 'comercial/loja_simples', 50, 54, 1, 1), // compute 4, comms 5
        makeBuilding('cbd1', 'comercial/escritorio', 51, 54, 1, 1), // compute 18, comms 12
        makeBuilding('fac1', 'industrial/fabrica', 49, 56, 2, 2), // compute 20, comms 16
        makeBuilding('sky1', 'transporte/skyport_hub', 52, 53, 2, 2), // compute 22, comms demand 10, comms supply +15
      ],
    })
    const shortageMetrics = computeCityEconomy({
      snapshot: demandSnap,
      utility: computeUtilityNetwork(demandSnap),
      rawCongestion: 0,
    })
    expect(shortageMetrics.utilities.power.status).toBe('shortage')
    expect(shortageMetrics.utilities.water.status).toBe('shortage')
    expect(shortageMetrics.computeDemand).toBe(66)
    expect(shortageMetrics.computeSupply).toBe(0)
    expect(shortageMetrics.utilities.computeGrid.status).toBe('shortage')
    expect(shortageMetrics.commsSupply).toBe(15)
    expect(shortageMetrics.commsDemand).toBe(46)
    expect(shortageMetrics.utilities.comms.status).toBe('shortage')
    expect(shortageMetrics.alerts.some((a) => a.code === 'compute_deficit')).toBe(true)
    expect(shortageMetrics.alerts.some((a) => a.code === 'comms_deficit')).toBe(true)

    // Adding AI Compute Center (+200 compute, +40 comms, 18 power demand) + Cell Tower (+160 comms, +60 compute) + Solar + Water + Tech Center restores all 4 grids.
    const suppliedSnap = makeSnapshot({
      roads: makeCrossRoads(48, 48),
      placements: [
        ...demandSnap.placements,
        makeBuilding('sol1', 'energia/usina_solar', 56, 49, 3, 3), // 220 power
        makeBuilding('wat1', 'agua/eta', 56, 53, 2, 2), // 120 water
        makeBuilding('cc1', 'energia/compute_center', 54, 49, 2, 2), // +200 compute, +40 comms, 18 power demand
        makeBuilding('cell1', 'energia/torre_celular', 54, 54, 1, 1), // +160 comms, +60 compute, +5 power
        makeBuilding('tech1', 'publicos/centro_tecnologia', 55, 54, 1, 1), // +25 compute, +15 comms
      ],
    })
    const okMetrics = computeCityEconomy({
      snapshot: suppliedSnap,
      utility: computeUtilityNetwork(suppliedSnap),
      rawCongestion: 0,
    })
    expect(okMetrics.utilities.power.status).toBe('ok')
    expect(okMetrics.utilities.water.status).toBe('ok')
    expect(okMetrics.computeSupply).toBe(285) // 200 + 60 + 25
    expect(okMetrics.computeDemand).toBe(66)
    expect(okMetrics.utilities.computeGrid.status).toBe('ok')
    expect(okMetrics.commsSupply).toBe(230) // 15 (skyport) + 40 (compute_center) + 160 (cell) + 15 (tech)
    expect(okMetrics.commsDemand).toBe(46)
    expect(okMetrics.utilities.comms.status).toBe('ok')
    expect(okMetrics.alerts.some((a) => a.code === 'compute_deficit')).toBe(false)
    expect(okMetrics.alerts.some((a) => a.code === 'comms_deficit')).toBe(false)

    // Starter Lv.1 utility combo (1x subestacao + 1x poco_artesiano + 1x torre_celular + 1x compute_center)
    // immediately resolves all 4 shortages on a Lv.1 starter city.
    const starterLv1Snap = makeSnapshot({
      cityLevel: 1,
      roads: makeCrossRoads(48, 48),
      placements: [
        makeBuilding('h1', 'residencial/casa_simples', 49, 54, 1, 1),
        makeBuilding('h2', 'residencial/casa_simples', 50, 54, 1, 1),
        makeBuilding('s1', 'comercial/loja_simples', 51, 54, 1, 1),
        makeBuilding('o1', 'comercial/escritorio', 52, 54, 1, 1),
        makeBuilding('f1', 'industrial/fabrica', 49, 56, 2, 2),
        makeBuilding('sub1', 'energia/subestacao', 56, 49, 2, 2),
        makeBuilding('well1', 'agua/poco_artesiano', 56, 54, 1, 1),
        makeBuilding('cell1', 'energia/torre_celular', 54, 54, 1, 1),
        makeBuilding('cc1', 'energia/compute_center', 54, 49, 2, 2),
      ],
    })
    const starterLv1Metrics = computeCityEconomy({
      snapshot: starterLv1Snap,
      utility: computeUtilityNetwork(starterLv1Snap),
      rawCongestion: 0,
    })
    expect(starterLv1Metrics.utilities.power.status).toBe('ok')
    expect(starterLv1Metrics.utilities.water.status).toBe('ok')
    expect(starterLv1Metrics.utilities.comms.status).toBe('ok')
    expect(starterLv1Metrics.utilities.computeGrid.status).toBe('ok')

    // Verify AI Compute Center consumes 18 power on its own and suffers proportional compute derating when power.ratio < 0.7.
    const ccOnlyNoPower = computeUtilityNetwork(
      makeSnapshot({
        placements: [makeBuilding('cc1', 'energia/compute_center', 50, 50, 2, 2)],
      }),
    )
    expect(ccOnlyNoPower.powerDemand).toBe(18)
    expect(ccOnlyNoPower.powerSupply).toBe(0)
    expect(ccOnlyNoPower.computeSupply).toBe(0) // power ratio 0 < 0.7 -> 200 * 0 = 0
    expect(ccOnlyNoPower.commsSupply).toBe(40)

    // Severe power shortage (power.ratio = 90 / 158 = 0.5696 < 0.7): compute_center (200) derates proportionally while pesquisa (30) is unaffected.
    const deratedSnap = makeSnapshot({
      placements: [
        makeBuilding('cc1', 'energia/compute_center', 50, 50, 2, 2), // +200 compute (derated), +40 comms, 18 power
        makeBuilding('res1', 'publicos/centro_pesquisa', 53, 50, 2, 2), // +30 compute, +10 comms, 28 power
        makeBuilding('coal1', 'energia/usina_carvao', 56, 50, 2, 2), // +90 power
        // Extra factories to push total power demand well above 90 / 0.7 (~129): 2x 2x2 factories = 112 power -> total 18+28+112=158, ratio=90/158=0.5696
        makeBuilding('f1', 'industrial/fabrica', 48, 54, 2, 2),
        makeBuilding('f2', 'industrial/fabrica', 51, 54, 2, 2),
      ],
    })
    const deratedUtil = computeUtilityNetwork(deratedSnap)
    const expectedRatio = deratedUtil.powerSupply / deratedUtil.powerDemand
    expect(expectedRatio).toBeLessThan(0.7)
    expect(deratedUtil.computeSupply).toBe(Math.round(30 + 200 * expectedRatio))
    expect(deratedUtil.commsSupply).toBe(50) // 40 + 10

    // When power.ratio >= 0.7 (tight but not shortage), AI Compute Center keeps full 200 compute output.
    const tightPowerSnap = makeSnapshot({
      placements: [
        makeBuilding('cc1', 'energia/compute_center', 50, 50, 2, 2), // 18 power, +200 compute
        makeBuilding('coal1', 'energia/usina_carvao', 56, 50, 2, 2), // 90 power
        makeBuilding('f1', 'industrial/fabrica', 48, 54, 2, 2), // 56 power
        makeBuilding('f2', 'industrial/oficina', 51, 54, 1, 2), // 28 power -> total 102, ratio = 90/102 = 0.882 >= 0.7
      ],
    })
    const tightPowerUtil = computeUtilityNetwork(tightPowerSnap)
    expect(tightPowerUtil.powerSupply / tightPowerUtil.powerDemand).toBeGreaterThanOrEqual(0.7)
    expect(tightPowerUtil.powerSupply / tightPowerUtil.powerDemand).toBeLessThan(1)
    expect(tightPowerUtil.computeSupply).toBe(200)

    // Prefeitura starter supply: +12 comms, +10 compute (plus 5% civic efficiency boost on power/compute/comms).
    const prefUtil = computeUtilityNetwork(
      makeSnapshot({
        placements: [makeBuilding('pref1', 'publicos/prefeitura', 50, 50, 2, 2)],
      }),
    )
    expect(prefUtil.computeSupply).toBe(Math.round(10 * 1.05))
    expect(prefUtil.commsSupply).toBe(Math.round(12 * 1.05))
  })

  it('scales evolving starter utility capacities strictly across Tier 1 < Tier 2 < Tier 3', () => {
    const powerT1 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('p1', 'energia/subestacao', 50, 50, 2, 2), tier: 1 }] }),
    )
    const powerT2 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('p1', 'energia/subestacao', 50, 50, 2, 2), tier: 2 }] }),
    )
    const powerT3 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('p1', 'energia/subestacao', 50, 50, 2, 2), tier: 3 }] }),
    )
    expect([powerT1.powerSupply, powerT2.powerSupply, powerT3.powerSupply]).toEqual([180, 450, 950])

    const waterT1 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('w1', 'agua/poco_artesiano', 50, 50, 1, 1), tier: 1 }] }),
    )
    const waterT2 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('w1', 'agua/poco_artesiano', 50, 50, 1, 1), tier: 2 }] }),
    )
    const waterT3 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('w1', 'agua/poco_artesiano', 50, 50, 1, 1), tier: 3 }] }),
    )
    expect([waterT1.waterSupply, waterT2.waterSupply, waterT3.waterSupply]).toEqual([140, 320, 700])

    // Supply power alongside compute_center so compute is not derated.
    const ccT1 = computeUtilityNetwork(
      makeSnapshot({
        placements: [
          { ...makeBuilding('p1', 'energia/subestacao', 54, 50, 2, 2), tier: 1 },
          { ...makeBuilding('c1', 'energia/compute_center', 50, 50, 2, 2), tier: 1 },
        ],
      }),
    )
    const ccT2 = computeUtilityNetwork(
      makeSnapshot({
        placements: [
          { ...makeBuilding('p1', 'energia/subestacao', 54, 50, 2, 2), tier: 1 },
          { ...makeBuilding('c1', 'energia/compute_center', 50, 50, 2, 2), tier: 2 },
        ],
      }),
    )
    const ccT3 = computeUtilityNetwork(
      makeSnapshot({
        placements: [
          { ...makeBuilding('p1', 'energia/subestacao', 54, 50, 2, 2), tier: 1 },
          { ...makeBuilding('c1', 'energia/compute_center', 50, 50, 2, 2), tier: 3 },
        ],
      }),
    )
    expect([ccT1.computeSupply, ccT2.computeSupply, ccT3.computeSupply]).toEqual([200, 500, 1100])

    const commsT1 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('t1', 'energia/torre_celular', 50, 50, 1, 1), tier: 1 }] }),
    )
    const commsT2 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('t1', 'energia/torre_celular', 50, 50, 1, 1), tier: 2 }] }),
    )
    const commsT3 = computeUtilityNetwork(
      makeSnapshot({ placements: [{ ...makeBuilding('t1', 'energia/torre_celular', 50, 50, 1, 1), tier: 3 }] }),
    )
    expect([commsT1.commsSupply, commsT2.commsSupply, commsT3.commsSupply]).toEqual([160, 380, 800])
    expect([commsT1.computeSupply, commsT2.computeSupply, commsT3.computeSupply]).toEqual([60, 140, 260])
  })
})

describe('Roami City Phase 4: A* Traffic Router & <= 32 Vehicle Cap', () => {
  it('routes over asphalt and bridges inside 3x3 active chunks, caches paths, and isolates distant chunks to macro stats', () => {
    const roads: SimRoadInput[] = [
      // Connected road + bridge inside chunk_3_3 (x=48..63, z=48..63)
      { x: 50, z: 55, kind: 'asphalt' },
      { x: 51, z: 55, kind: 'asphalt' },
      { x: 52, z: 55, kind: 'bridge' },
      { x: 53, z: 55, kind: 'bridge' },
      { x: 54, z: 55, kind: 'asphalt' },
      { x: 55, z: 55, kind: 'asphalt' },
      // Distant road in chunk_0_0 (outside 3x3 window around chunk_3_3)
      { x: 2, z: 2, kind: 'asphalt' },
      { x: 3, z: 2, kind: 'asphalt' },
      { x: 4, z: 2, kind: 'asphalt' },
    ]
    const snap = makeSnapshot({
      roads,
      placements: [
        makeBuilding('near1', 'residencial/casa_simples', 50, 54),
        makeBuilding('far1', 'residencial/casa_simples', 2, 3),
        makeBuilding('far2', 'comercial/loja_simples', 3, 3),
      ],
    })

    const router = new TrafficRouter({ seed: 42, focusChunk: { cx: 3, cz: 3 } })
    const macro = router.syncWorld(snap)

    // Path across bridge inside active 3x3 window succeeds and is cached
    const path = router.findPath(50, 55, 55, 55)
    expect(path).not.toBeNull()
    expect(path!.length).toBe(6)
    expect(router.getPathCacheSize()).toBeGreaterThanOrEqual(1)
    const cached = router.findPath(50, 55, 55, 55)
    expect(cached).toBe(path) // exact cached reference

    // Distant chunk_0_0 is excluded from A* pathfinding but counted in macro OD stats
    expect(router.findPath(2, 2, 4, 2)).toBeNull()
    expect(macro.activeChunkTrips).toBeGreaterThan(0)
    expect(macro.distantChunkTrips).toBeGreaterThan(0)
    expect(macro.activeDistricts).toBe(2)
  })

  it('hard-caps active vehicles at <= 32 and emits compact stride-4 Float32Array frames', () => {
    // Build a dense road grid covering chunk_3_3 + chunk_3_4 with 200+ roads and 100+ buildings
    const roads: SimRoadInput[] = []
    const placements: SimBuildingInput[] = []
    for (let x = 48; x < 64; x++) {
      for (let z = 48; z < 64; z++) {
        if (x % 2 === 0 || z % 2 === 0) {
          roads.push({ x, z, kind: 'asphalt' })
        } else {
          placements.push(makeBuilding(`b_${x}_${z}`, 'residencial/casa_simples', x, z))
        }
      }
    }

    const router = new TrafficRouter({ seed: 777, focusChunk: { cx: 3, cz: 3 } })
    router.syncWorld(makeSnapshot({ roads, placements }))

    expect(router.getActiveVehicleCount()).toBeLessThanOrEqual(MAX_ACTIVE_VEHICLES)
    expect(router.getActiveVehicleCount()).toBe(MAX_ACTIVE_VEHICLES)

    router.stepVehicles(0.5)
    const frame = router.buildTrafficFrame()
    expect(frame.count).toBe(MAX_ACTIVE_VEHICLES)
    expect(frame.buffer).toBeInstanceOf(Float32Array)
    expect(frame.buffer.length).toBe(MAX_ACTIVE_VEHICLES * TRAFFIC_STRIDE)

    for (let i = 0; i < frame.count; i++) {
      const x = frame.buffer[i * TRAFFIC_STRIDE]
      const z = frame.buffer[i * TRAFFIC_STRIDE + 1]
      const heading = frame.buffer[i * TRAFFIC_STRIDE + 2]
      const kindIdx = frame.buffer[i * TRAFFIC_STRIDE + 3]
      expect(x).toBeGreaterThanOrEqual(32)
      expect(x).toBeLessThanOrEqual(80)
      expect(z).toBeGreaterThanOrEqual(32)
      expect(z).toBeLessThanOrEqual(80)
      expect(Number.isFinite(heading)).toBe(true)
      expect(kindIdx).toBeGreaterThanOrEqual(0)
      expect(kindIdx).toBeLessThan(VEHICLE_KINDS.length)
    }
  })
})

describe('Roami City Phase 4: Deterministic Golden Hash Verification', () => {
  function runScript(seed: number): string {
    const engine = new TownSimEngine({ seed, nowMs: 1_000_000 })
    const snap = makeSnapshot({
      seed,
      roads: makeCrossRoads(48, 48),
      placements: [
        makeBuilding('h1', 'residencial/casa_simples', 50, 54),
        makeBuilding('c1', 'comercial/loja_simples', 52, 54),
        makeBuilding('e1', 'energia/usina_solar', 50, 50, 3, 3),
        makeBuilding('w1', 'agua/eta', 56, 50, 2, 2),
        makeBuilding('p1', 'parques/parede_verde', 54, 54),
      ],
    })
    const script: SimCommand[] = [
      { type: 'init', seed, nowMs: 1_000_000, focusChunk: { cx: 3, cz: 3 }, speed: 1, state: snap },
      { type: 'step', dtMs: 1000 },
      { type: 'step', dtMs: 1000 },
      { type: 'setSpeed', speed: 4, nowMs: 1_002_000 },
      { type: 'step', dtMs: 1000 },
      { type: 'pause', nowMs: 1_003_000 },
      { type: 'resume', nowMs: 1_003_000 + 30 * 60 * 1000 }, // 30 min offline closed-form catch-up
      { type: 'step', dtMs: 1000 },
    ]
    let lastHash = ''
    for (const cmd of script) {
      const res = engine.applyCommand(cmd)
      if (res) lastHash = res.stateHash
    }
    return lastHash
  }

  it('produces an identical Golden Hash across independent runs with the same script', () => {
    const hashA = runScript(20261226)
    const hashB = runScript(20261226)
    const hashDifferentSeed = runScript(999999)

    expect(hashA).toMatch(/^[0-9a-f]{8}$/)
    expect(hashA).toBe(hashB)
    expect(hashA).not.toBe(hashDifferentSeed)
  })
})

describe('Roami City Phase 4: useTownSimulation Hook Lifecycle', () => {
  it('handles visibility pause/resume catch-up and terminates worker on unmount', () => {
    const posted: SimCommand[] = []
    const terminate = vi.fn()
    const engine = new TownSimEngine({ seed: 20261226, nowMs: Date.now() })

    class MockWorker {
      onmessage: ((e: MessageEvent<SimEvent>) => void) | null = null
      onerror: ((e: ErrorEvent) => void) | null = null

      postMessage(cmd: SimCommand) {
        posted.push(cmd)
        if (cmd.type === 'init') {
          this.onmessage?.({ data: { type: 'ready', clock: engine.getClock() } } as MessageEvent<SimEvent>)
          const summary = engine.applyCommand(cmd)
          if (summary) {
            this.onmessage?.({ data: { type: 'tickSummary', ...summary } } as MessageEvent<SimEvent>)
          }
          const frame = engine.stepTrafficFrame(50)
          this.onmessage?.({ data: { type: 'trafficFrame', ...frame } } as MessageEvent<SimEvent>)
          return
        }
        if (cmd.type === 'requestHeatmap') {
          const { size, data } = engine.getHeatmapData(cmd.layer)
          this.onmessage?.({
            data: { type: 'heatmapFrame', layer: cmd.layer, size, data },
          } as MessageEvent<SimEvent>)
          return
        }
        const summary = engine.applyCommand(cmd)
        if (summary) {
          this.onmessage?.({ data: { type: 'tickSummary', ...summary } } as MessageEvent<SimEvent>)
        }
      }

      terminate() {
        terminate()
      }
    }

    const preview = buildPreviewState()
    const onTrafficFrame = vi.fn()

    const { result, unmount } = renderHook(() =>
      useTownSimulation({
        state: preview,
        onTrafficFrame,
        createWorker: () => new MockWorker() as unknown as Worker,
      }),
    )

    expect(result.current.ready).toBe(true)
    expect(result.current.metrics).not.toBeNull()
    expect(onTrafficFrame).toHaveBeenCalledTimes(1)
    expect(result.current.trafficFrameRef.current).not.toBeNull()

    // Request power heatmap
    act(() => {
      result.current.requestHeatmap('power')
    })
    expect(result.current.heatmap?.layer).toBe('power')
    expect(result.current.heatmap?.data.length).toBe(SIM_WORLD_SIZE * SIM_WORLD_SIZE)

    // Simulate tab hide -> pause, tab visible -> resume with offlineCatchup
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(posted.some((c) => c.type === 'pause')).toBe(true)

    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(posted.some((c) => c.type === 'resume')).toBe(true)
    expect(result.current.offlineCatchup).not.toBeNull()

    // Unmount must terminate Worker cleanly
    unmount()
    expect(terminate).toHaveBeenCalledTimes(1)
  })

  it('defaults to local real-time at 1x, switches to fast-forward at 2x/4x, and resyncs on 1x', () => {
    expect(formatUtcOffsetLabel(480)).toBe('UTC+8')
    expect(formatUtcOffsetLabel(-300)).toBe('UTC-5')
    expect(formatUtcOffsetLabel(330)).toBe('UTC+5:30')
    expect(formatUtcOffsetLabel(-210)).toBe('UTC-3:30')
    expect(formatUtcOffsetLabel(0)).toBe('UTC')

    const sample = new Date(2026, 11, 30, 22, 15, 30)
    const sampleHour = getLocalRealHour(sample)
    expect(sampleHour).toBeCloseTo(22.258333, 4)
    const rtClock = createRealtimeWorldClock(sample)
    expect(rtClock.realtime).toBe(true)
    expect(rtClock.phase).toBe('night')
    expect(rtClock.speed).toBe(1)

    const engine = new TownSimEngine({ seed: 20261226, nowMs: Date.now() })
    const posted: SimCommand[] = []
    class MockWorker {
      onmessage: ((e: MessageEvent<SimEvent>) => void) | null = null
      onerror: ((e: ErrorEvent) => void) | null = null
      postMessage(cmd: SimCommand) {
        posted.push(cmd)
        if (cmd.type === 'init') {
          this.onmessage?.({ data: { type: 'ready', clock: engine.getClock() } } as MessageEvent<SimEvent>)
          return
        }
        const summary = engine.applyCommand(cmd)
        if (summary) {
          this.onmessage?.({ data: { type: 'tickSummary', ...summary } } as MessageEvent<SimEvent>)
        }
      }
      terminate() {}
    }

    const preview = buildPreviewState()
    const { result, unmount } = renderHook(() =>
      useTownSimulation({
        state: preview,
        createWorker: () => new MockWorker() as unknown as Worker,
      }),
    )

    // Default 1x is synced to local real-time
    expect(result.current.clock?.realtime).toBe(true)
    expect(result.current.clock?.speed).toBe(1)
    expect(Math.abs((result.current.clock?.hour ?? 0) - getLocalRealHour(new Date()))).toBeLessThan(0.05)

    // Switch to 2x fast-forward preview
    act(() => {
      result.current.setSpeed(2)
    })
    expect(result.current.clock?.realtime).toBe(false)
    expect(result.current.clock?.speed).toBe(2)

    // Switch to 4x fast-forward preview
    act(() => {
      result.current.setSpeed(4)
    })
    expect(result.current.clock?.realtime).toBe(false)
    expect(result.current.clock?.speed).toBe(4)

    // Return to 1x -> immediately realigns with local real-time
    act(() => {
      result.current.setSpeed(1)
    })
    expect(result.current.clock?.realtime).toBe(true)
    expect(result.current.clock?.speed).toBe(1)
    expect(Math.abs((result.current.clock?.hour ?? 0) - getLocalRealHour(new Date()))).toBeLessThan(0.05)
    expect(posted.some((c) => c.type === 'setSpeed' && c.speed === 1 && c.timeOfDay !== undefined)).toBe(true)

    unmount()
  })
})
