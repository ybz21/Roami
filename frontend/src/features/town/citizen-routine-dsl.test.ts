import * as THREE from 'three'
import { describe, expect, it } from 'vitest'
import {
  buildCitizenProfile,
  buildSchedulesForRole,
  CITIZEN_ROUTINE_JSON_SCHEMA,
  classifyLocalCalendarDay,
  createTripSnapshot,
  findActiveRoutineSlot,
  formatCitizenName,
  inferCitizenRoleFromModelId,
  rollRoutineDestination,
  type CitizenProfileJSON,
} from './citizen-routine-dsl'
import { tileToWorldCenterGlobal } from './chunk-streamer'
import {
  buildRoadGraphNodes,
  buildSidewalkWaypointsFromNodes,
  computeRoadPathAStar,
  LivingWorldController,
  ROAD_PATH_CACHE_LIMIT,
  RoadPathfinder,
  SIDEWALK_OFFSET,
} from './scene-living-world'
import { WORLD_SIZE, type BuildingInstance, type RoadCell } from './types'

function makeBuilding(
  id: string,
  modelId: string,
  x: number,
  z: number,
  w = 1,
  h = 1,
): BuildingInstance {
  return {
    id,
    modelId,
    x,
    z,
    w,
    h,
    tier: 1,
    rot: 0,
    investedCredits: 120,
    builtAt: 1_700_000_000_000,
  }
}

const RICH_TOWN_PLACEMENTS: BuildingInstance[] = [
  makeBuilding('res-1', 'residencial/casa_simples', 50, 50, 1, 1),
  makeBuilding('res-2', 'residencial/predio_apartamentos', 52, 50, 2, 2),
  makeBuilding('off-1', 'comercial/escritorio', 56, 52, 2, 2),
  makeBuilding('tech-1', 'publicos/centro_tecnologia', 58, 54, 2, 2),
  makeBuilding('hosp-1', 'publicos/hospital', 54, 58, 2, 2),
  makeBuilding('uni-1', 'publicos/universidade', 60, 58, 2, 2),
  makeBuilding('rest-1', 'comercial/restaurante', 55, 51, 1, 1),
  makeBuilding('shop-1', 'comercial/loja_esquina', 53, 52, 1, 1),
  makeBuilding('mkt-1', 'comercial/mercado', 54, 53, 2, 1),
  makeBuilding('port-1', 'industrial/porto', 62, 64, 2, 2),
  makeBuilding('pier-1', 'beira_rio/trapiche', 60, 64, 1, 1),
  makeBuilding('sky-1', 'transporte/skyport_hub', 48, 56, 2, 2),
  makeBuilding('park-1', 'lazer/parque_diversoes', 64, 54, 2, 2),
  makeBuilding('mus-1', 'publicos/museu', 58, 48, 2, 2),
  makeBuilding('mon-1', 'publicos/monumento', 56, 56, 1, 1),
  makeBuilding('plaza-1', 'parques/parque', 55, 55, 2, 2),
]

describe('classifyLocalCalendarDay', () => {
  it('distinguishes weekdays, weekends, fixed Gregorian holidays, and 2026 lunar holidays', () => {
    // Ordinary weekdays (Mon..Fri)
    expect(classifyLocalCalendarDay(new Date(2026, 2, 16))).toBe('weekday') // Mon Mar 16, 2026
    expect(classifyLocalCalendarDay(new Date(2026, 2, 20))).toBe('weekday') // Fri Mar 20, 2026
    expect(classifyLocalCalendarDay(new Date(2026, 11, 30))).toBe('weekday') // Wed Dec 30, 2026

    // Ordinary weekends (Sat/Sun)
    expect(classifyLocalCalendarDay(new Date(2026, 2, 21))).toBe('weekend') // Sat Mar 21, 2026
    expect(classifyLocalCalendarDay(new Date(2026, 2, 22))).toBe('weekend') // Sun Mar 22, 2026

    // Fixed Gregorian statutory holidays
    expect(classifyLocalCalendarDay(new Date(2026, 0, 1))).toBe('holiday') // New Year's Day
    expect(classifyLocalCalendarDay(new Date(2026, 4, 1))).toBe('holiday') // Labor Day
    expect(classifyLocalCalendarDay(new Date(2026, 4, 3))).toBe('holiday') // Labor Day (Sunday -> still holiday)
    expect(classifyLocalCalendarDay(new Date(2026, 9, 1))).toBe('holiday') // National Day
    expect(classifyLocalCalendarDay(new Date(2026, 9, 7))).toBe('holiday') // National Day Golden Week
    expect(classifyLocalCalendarDay(new Date(2026, 11, 25))).toBe('holiday') // Christmas

    // 2026 lunar statutory holiday Gregorian mappings
    expect(classifyLocalCalendarDay(new Date(2026, 1, 17))).toBe('holiday') // 2026 Spring Festival
    expect(classifyLocalCalendarDay(new Date(2026, 5, 19))).toBe('holiday') // 2026 Dragon Boat Festival
    expect(classifyLocalCalendarDay(new Date(2026, 8, 25))).toBe('holiday') // 2026 Mid-Autumn Festival
  })
})

describe('building attributes -> role and schedule binding', () => {
  it('maps real building modelIds to expected occupations', () => {
    expect(inferCitizenRoleFromModelId('comercial/escritorio')).toBe('engineer')
    expect(inferCitizenRoleFromModelId('publicos/centro_tecnologia')).toBe('engineer')
    expect(inferCitizenRoleFromModelId('publicos/hospital')).toBe('doctor')
    expect(inferCitizenRoleFromModelId('publicos/universidade')).toBe('researcher')
    expect(inferCitizenRoleFromModelId('publicos/escola')).toBe('researcher')
    expect(inferCitizenRoleFromModelId('comercial/restaurante')).toBe('shopkeeper')
    expect(inferCitizenRoleFromModelId('comercial/loja_simples')).toBe('shopkeeper')
    expect(inferCitizenRoleFromModelId('industrial/porto')).toBe('harbor_worker')
    expect(inferCitizenRoleFromModelId('beira_rio/trapiche')).toBe('harbor_worker')
    expect(inferCitizenRoleFromModelId('transporte/skyport_hub')).toBe('transit_dispatcher')
    expect(inferCitizenRoleFromModelId('transporte/estacao_trem')).toBe('transit_dispatcher')
    expect(inferCitizenRoleFromModelId('lazer/parque_diversoes')).toBe('freelancer')
    expect(inferCitizenRoleFromModelId(null)).toBe('freelancer')
  })

  it('binds real residential/work coordinates, jitter in [-25..+25], and role-aware weekend schedules', () => {
    const profiles = Array.from({ length: 30 }, (_, i) =>
      buildCitizenProfile({ index: i, placements: RICH_TOWN_PLACEMENTS }),
    )

    for (const p of profiles) {
      expect(p.home.buildingId).toBeTruthy()
      expect(p.home.modelId?.startsWith('residencial/')).toBe(true)
      expect(p.jitterMinutes).toBeGreaterThanOrEqual(-25)
      expect(p.jitterMinutes).toBeLessThanOrEqual(25)
      expect(formatCitizenName(p, 'zh-CN')).toBe(p.name.zh)
      expect(formatCitizenName(p, 'en-US')).toBe(p.name.en)
    }

    // Regular office workers keep only 10% weekend overtime; doctors/dispatchers keep 45% shift duty.
    const engineerWeekend = buildSchedulesForRole('engineer', true).weekend
    const engineerDaySlot = engineerWeekend.find((s) => s.from === 10.5)!
    const engWorkChoice = engineerDaySlot.choices.find((c) => c.dest.type === 'work')
    expect(engWorkChoice?.weight).toBe(10)

    const doctorWeekend = buildSchedulesForRole('doctor', true).weekend
    const doctorDaySlot = doctorWeekend.find((s) => s.from === 10.5)!
    const docWorkChoice = doctorDaySlot.choices.find((c) => c.dest.type === 'work')
    expect(docWorkChoice?.weight).toBe(45)

    // Holiday midday favors plaza + leisure + waterfront strongly.
    const holidayMidday = buildSchedulesForRole('engineer', true).holiday.find((s) => s.from === 11.5)!
    const outingWeight = holidayMidday.choices
      .filter((c) => c.action === 'plaza' || c.action === 'leisure' || c.action === 'waterfront')
      .reduce((sum, c) => sum + c.weight, 0)
    expect(outingWeight).toBeGreaterThanOrEqual(80)
  })
})

describe('rollRoutineDestination weighted draws and coordinate resolution', () => {
  const fixedEngineer: CitizenProfileJSON = {
    schemaVersion: 1,
    id: 'cit_test_eng',
    name: { zh: '林知夏', en: 'Clara Lin' },
    role: 'engineer',
    home: { buildingId: 'res-1', modelId: 'residencial/casa_simples', x: 50, z: 50 },
    work: { buildingId: 'off-1', modelId: 'comercial/escritorio', x: 56, z: 52 },
    jitterMinutes: 0,
    schedules: buildSchedulesForRole('engineer', true),
  }

  it('produces deterministic results and matches weighted weekday probabilities', () => {
    const first = rollRoutineDestination({
      profile: fixedEngineer,
      calendarKind: 'weekday',
      worldHour: 8.2,
      placements: RICH_TOWN_PLACEMENTS,
      drawSeed: 7,
    })
    const second = rollRoutineDestination({
      profile: fixedEngineer,
      calendarKind: 'weekday',
      worldHour: 8.2,
      placements: RICH_TOWN_PLACEMENTS,
      drawSeed: 7,
    })
    expect(first).toEqual(second)

    // Morning commute 07:30..09:00 -> ~80% commute_work, ~20% coffee_errand
    let commuteCount = 0
    let coffeeCount = 0
    const samples = 400
    for (let s = 0; s < samples; s++) {
      const r = rollRoutineDestination({
        profile: fixedEngineer,
        calendarKind: 'weekday',
        worldHour: 8.0,
        placements: RICH_TOWN_PLACEMENTS,
        drawSeed: s,
      })
      expect(r.x).toBeGreaterThanOrEqual(0)
      expect(r.x).toBeLessThan(WORLD_SIZE)
      expect(r.z).toBeGreaterThanOrEqual(0)
      expect(r.z).toBeLessThan(WORLD_SIZE)
      if (r.action === 'commute_work') commuteCount++
      if (r.action === 'coffee_errand') coffeeCount++
    }
    expect(commuteCount / samples).toBeGreaterThan(0.7)
    expect(commuteCount / samples).toBeLessThan(0.9)
    expect(coffeeCount / samples).toBeGreaterThan(0.1)

    // Lunch 12:00..13:30 -> 50% dine, 25% shop, 15% waterfront, 10% work
    const lunchCounts: Record<string, number> = {}
    for (let s = 0; s < samples; s++) {
      const r = rollRoutineDestination({
        profile: fixedEngineer,
        calendarKind: 'weekday',
        worldHour: 12.5,
        placements: RICH_TOWN_PLACEMENTS,
        drawSeed: s,
      })
      lunchCounts[r.action] = (lunchCounts[r.action] ?? 0) + 1
    }
    expect((lunchCounts.dine ?? 0) / samples).toBeGreaterThan(0.4)
    expect((lunchCounts.shop ?? 0) / samples).toBeGreaterThan(0.15)
    expect((lunchCounts.waterfront ?? 0) / samples).toBeGreaterThan(0.08)
    expect((lunchCounts.work ?? 0) / samples).toBeGreaterThan(0.04)

    // Overnight 21:30..06:00 (wrap-around midnight) -> ~95% sleep, ~5% night_stroll
    let sleepCount = 0
    for (let s = 0; s < samples; s++) {
      const r = rollRoutineDestination({
        profile: fixedEngineer,
        calendarKind: 'weekday',
        worldHour: 2.0,
        placements: RICH_TOWN_PLACEMENTS,
        drawSeed: s,
      })
      if (r.action === 'sleep') sleepCount++
    }
    expect(sleepCount / samples).toBeGreaterThan(0.88)

    // Trip snapshot structure
    const trip = createTripSnapshot({
      fromX: 50,
      fromZ: 50,
      resolved: first,
      calendarKind: 'weekday',
      startedAtHour: 8.2,
    })
    expect(trip).toMatchObject({
      fromX: 50,
      fromZ: 50,
      toX: first.x,
      toZ: first.z,
      action: first.action,
      calendarKind: 'weekday',
      startedAtHour: 8.2,
    })
  })

  it('applies per-citizen jitterMinutes when selecting the active slot', () => {
    const earlyProfile: CitizenProfileJSON = { ...fixedEngineer, jitterMinutes: 25 }
    const lateProfile: CitizenProfileJSON = { ...fixedEngineer, jitterMinutes: -25 }

    // At 07:20 (7.333h), +25m shifts effective hour to 7.75h (commute slot), while -25m stays at 6.92h (wake-up slot).
    const earlySlot = findActiveRoutineSlot(earlyProfile, 'weekday', 7 + 20 / 60).slot
    const lateSlot = findActiveRoutineSlot(lateProfile, 'weekday', 7 + 20 / 60).slot
    expect(earlySlot.from).toBe(7.5)
    expect(lateSlot.from).toBe(6.0)
  })
})

describe('graceful fallbacks and JSON serializability', () => {
  it('falls back to sidewalk or home coordinates when residential/work/category buildings are missing', () => {
    const sidewalkTiles = [
      { x: 54, z: 54 },
      { x: 55, z: 54 },
      { x: 56, z: 54 },
    ]
    const profile = buildCitizenProfile({
      index: 0,
      placements: [],
      sidewalkFallbackTiles: sidewalkTiles,
    })

    expect(profile.home.buildingId).toBeNull()
    expect(profile.work).toBeNull()
    expect(profile.role).toBe('freelancer')
    expect(sidewalkTiles.some((t) => t.x === profile.home.x && t.z === profile.home.z)).toBe(true)

    // Roll a lunch restaurant slot in a building-less town -> falls back cleanly to sidewalk tiles.
    const resolved = rollRoutineDestination({
      profile,
      calendarKind: 'weekday',
      worldHour: 12.5,
      placements: [],
      sidewalkFallbackTiles: sidewalkTiles,
      drawSeed: 1,
    })
    expect(resolved.buildingId).toBeUndefined()
    expect(resolved.x).toBeGreaterThanOrEqual(0)
    expect(resolved.x).toBeLessThan(WORLD_SIZE)

    // Even with neither buildings nor sidewalks, falls back to home coordinates without throwing.
    const noRoadsProfile = buildCitizenProfile({ index: 2, placements: [], sidewalkFallbackTiles: [] })
    const noRoadsResolved = rollRoutineDestination({
      profile: noRoadsProfile,
      calendarKind: 'holiday',
      worldHour: 14.0,
      placements: [],
      sidewalkFallbackTiles: [],
      drawSeed: 3,
    })
    expect(noRoadsResolved.x).toBe(noRoadsProfile.home.x)
    expect(noRoadsResolved.z).toBe(noRoadsProfile.home.z)
  })

  it('round-trips CitizenProfileJSON and schema cleanly through JSON.stringify / JSON.parse', () => {
    const profile = buildCitizenProfile({ index: 5, placements: RICH_TOWN_PLACEMENTS })
    const serialized = JSON.stringify(profile)
    const parsed = JSON.parse(serialized) as CitizenProfileJSON
    expect(parsed).toEqual(profile)

    const schemaRoundTrip = JSON.parse(JSON.stringify(CITIZEN_ROUTINE_JSON_SCHEMA))
    expect(schemaRoundTrip.title).toBe('CitizenProfileJSON')
    expect(schemaRoundTrip.required).toContain('schedules')
  })
})

describe('LivingWorldController routine integration and ray picking', () => {
  it('drives citizens on 2s routine cadence, disables castShadow, and picks visible citizens by ray', () => {
    const controller = new LivingWorldController()
    const roads: RoadCell[] = []
    for (let x = 48; x <= 64; x++) {
      roads.push({ x, z: 54, kind: 'asphalt' })
    }
    for (let z = 48; z <= 64; z++) {
      roads.push({ x: 56, z, kind: 'asphalt' })
    }

    controller.setCalendarKind('weekday')
    controller.setWorldHour(12.5)
    controller.setPopulation(120)
    controller.syncWorld(roads, RICH_TOWN_PLACEMENTS)

    expect(controller.getCitizenCount()).toBeGreaterThan(0)
    expect(controller.getCitizenCount()).toBeLessThanOrEqual(90)

    // Verify 4 InstancedMeshes with castShadow disabled.
    const instancedMeshes: THREE.InstancedMesh[] = []
    controller.group.traverse((obj) => {
      if ((obj as THREE.InstancedMesh).isInstancedMesh) {
        const im = obj as THREE.InstancedMesh
        instancedMeshes.push(im)
        expect(im.castShadow).toBe(false)
      }
    })
    expect(instancedMeshes).toHaveLength(4)

    // Step across 3 seconds so the 2s routine cadence runs at least once.
    for (let i = 0; i < 60; i++) {
      controller.step(0.05)
    }

    // Find a visible citizen and aim a ray directly through their torso center.
    let targetSelection = null
    for (let idx = 1; idx <= controller.getCitizenCount(); idx++) {
      const id = `cit_${String(idx).padStart(3, '0')}`
      const candidate = controller.getCitizenById(id)
      if (candidate && !candidate.indoors) {
        targetSelection = candidate
        break
      }
    }
    expect(targetSelection).not.toBeNull()

    const targetPos = new THREE.Vector3(
      targetSelection!.worldPos.x,
      targetSelection!.worldPos.y,
      targetSelection!.worldPos.z,
    )
    // Aim straight down onto the selected citizen so no other walker lies closer along the ray.
    const origin = targetPos.clone().add(new THREE.Vector3(0, 6, 0))
    const dir = new THREE.Vector3(0, -1, 0)
    const picked = controller.pickCitizenAtRay(new THREE.Ray(origin, dir), 0.2)

    expect(picked).not.toBeNull()
    expect(picked!.profile.id).toBe(targetSelection!.profile.id)
    expect(picked!.trip.calendarKind).toBe('weekday')
    expect(controller.getRoadPathCacheSize()).toBeGreaterThan(0)

    // Re-syncing roads flushes and rebuilds the path cache cleanly.
    controller.syncWorld(roads.slice(0, 5), RICH_TOWN_PLACEMENTS)
    expect(controller.getRoadPathCacheSize()).toBeLessThanOrEqual(ROAD_PATH_CACHE_LIMIT)

    // A ray far away misses all citizens.
    const miss = controller.pickCitizenAtRay(
      new THREE.Ray(new THREE.Vector3(500, 10, 500), new THREE.Vector3(0, -1, 0)),
    )
    expect(miss).toBeNull()

    controller.dispose()
  })

  it('finds shortest A* road path around obstacles with ±0.43 sidewalk offsets, 512 LRU cache, and disconnected fallback', () => {
    // U-shaped road looping around a blocked building/water interior at x=51..55, z=50..53:
    // Left vertical arm (x=50, z=50..54), bottom bridge (x=50..56, z=54), right vertical arm (x=56, z=50..54).
    const uRoads: RoadCell[] = []
    for (let z = 50; z <= 54; z++) uRoads.push({ x: 50, z, kind: 'asphalt' })
    for (let x = 51; x <= 55; x++) uRoads.push({ x, z: 54, kind: 'asphalt' })
    for (let z = 50; z <= 54; z++) uRoads.push({ x: 56, z, kind: 'asphalt' })

    const nodes = buildRoadGraphNodes(uRoads)
    const pathfinder = new RoadPathfinder(ROAD_PATH_CACHE_LIMIT)
    pathfinder.setGraph(nodes)

    // Snap from a home just west of (50, 50) to a workplace just east of (56, 50).
    const fromWorld = tileToWorldCenterGlobal(49, 50)
    const destWorld = tileToWorldCenterGlobal(57, 50)
    const planned = pathfinder.planSidewalkRoute(fromWorld.x, fromWorld.z, destWorld, 1)

    expect(planned.nodePath).not.toBeNull()
    const pathNodes = planned.nodePath!.map((idx) => nodes[idx])
    // Shortest path along the U-road has 4 steps south + 6 steps east + 4 steps north = 14 edges (15 nodes).
    expect(pathNodes).toHaveLength(15)
    expect({ x: pathNodes[0].x, z: pathNodes[0].z }).toEqual({ x: 50, z: 50 })
    expect({ x: pathNodes[14].x, z: pathNodes[14].z }).toEqual({ x: 56, z: 50 })

    // Every consecutive step is a valid 4-neighbor road edge and never cuts through the interior obstacle (51..55, 50..53).
    for (let i = 0; i < pathNodes.length; i++) {
      const n = pathNodes[i]
      const insideObstacle = n.x >= 51 && n.x <= 55 && n.z >= 50 && n.z <= 53
      expect(insideObstacle).toBe(false)
      if (i > 0) {
        const prev = pathNodes[i - 1]
        expect(Math.abs(n.x - prev.x) + Math.abs(n.z - prev.z)).toBe(1)
      }
    }

    // Verify sidewalk waypoints carry exact ±0.43 lateral offset on every road tile along the sequence.
    const sidewalkOnly = buildSidewalkWaypointsFromNodes(nodes, planned.nodePath!, 1)
    expect(sidewalkOnly).toHaveLength(pathNodes.length)
    for (let i = 0; i < pathNodes.length; i++) {
      const dx = Math.abs(sidewalkOnly[i].x - pathNodes[i].wx)
      const dz = Math.abs(sidewalkOnly[i].z - pathNodes[i].wz)
      // Straight segments have (0.43, 0) or (0, 0.43); 90° corners have (0.43, 0.43).
      expect(Math.max(dx, dz)).toBeCloseTo(SIDEWALK_OFFSET, 5)
    }

    // Disconnected road island degrades gracefully without throwing.
    const splitRoads: RoadCell[] = [
      { x: 40, z: 40, kind: 'asphalt' },
      { x: 41, z: 40, kind: 'asphalt' },
      { x: 70, z: 70, kind: 'asphalt' },
      { x: 71, z: 70, kind: 'asphalt' },
    ]
    const splitNodes = buildRoadGraphNodes(splitRoads)
    expect(computeRoadPathAStar(splitNodes, 0, 2)).toBeNull()
    pathfinder.setGraph(splitNodes)
    expect(pathfinder.getCacheSize()).toBe(0) // setGraph clears previous cache
    const degraded = pathfinder.planSidewalkRoute(
      splitNodes[0].wx,
      splitNodes[0].wz,
      { x: splitNodes[2].wx, z: splitNodes[2].wz },
      -1,
    )
    expect(degraded.nodePath).toBeNull()
    expect(degraded.waypoints).toEqual([{ x: splitNodes[2].wx, z: splitNodes[2].wz }])

    // Verify LRU cache caps strictly at 512 entries.
    const gridRoads: RoadCell[] = []
    for (let x = 20; x < 46; x++) {
      gridRoads.push({ x, z: 20, kind: 'asphalt' })
    }
    const gridNodes = buildRoadGraphNodes(gridRoads)
    pathfinder.setGraph(gridNodes)
    for (let a = 0; a < gridNodes.length; a++) {
      for (let b = 0; b < gridNodes.length; b++) {
        pathfinder.findNodePath(a, b)
      }
    }
    expect(pathfinder.getCacheSize()).toBe(ROAD_PATH_CACHE_LIMIT)
  })
})
