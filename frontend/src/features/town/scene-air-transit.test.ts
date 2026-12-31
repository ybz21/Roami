import * as THREE from 'three'
import { describe, expect, it } from 'vitest'
import {
  AIR_TRANSIT_CRUISE_MAX_Y,
  AIR_TRANSIT_CRUISE_MIN_Y,
  AIR_TRANSIT_UNLOCK_LEVEL,
  AirTransitController,
  buildProceduralBuildingModel,
  buildSkyportHubModel,
  collectAirTransitHubs,
  computeAirTransitFleetSize,
  isProceduralBuildingModel,
  MAX_AIR_TRANSIT_SHUTTLES,
  SKYPORT_MODEL_ID,
} from './scene-air-transit'
import { buildComputeCenterModel, COMPUTE_CENTER_MODEL_ID, createComputeCenterGroup } from './scene-compute-center'
import type { BuildingInstance } from './types'

function makeBuilding(id: string, modelId: string, x: number, z: number, w = 2, h = 2): BuildingInstance {
  return {
    id,
    modelId,
    x,
    z,
    w,
    h,
    tier: 1,
    rot: 0,
    investedCredits: 420,
    builtAt: 1_700_000_000_000,
  }
}

describe('low-altitude air transit engine and procedural Skyport hub', () => {
  it('enforces Lv.6 unlock gate and caps fleet size at 8 shuttles', () => {
    expect(AIR_TRANSIT_UNLOCK_LEVEL).toBe(6)
    expect(computeAirTransitFleetSize(1, 6)).toBe(0)
    expect(computeAirTransitFleetSize(5, 10)).toBe(0)
    expect(computeAirTransitFleetSize(6, 0)).toBe(0)
    expect(computeAirTransitFleetSize(6, 1)).toBe(1)

    const lv6 = computeAirTransitFleetSize(6, 3)
    expect(lv6).toBeGreaterThanOrEqual(2)
    expect(lv6).toBeLessThanOrEqual(MAX_AIR_TRANSIT_SHUTTLES)

    const lv15 = computeAirTransitFleetSize(15, 6)
    expect(lv15).toBeGreaterThanOrEqual(6)
    expect(lv15).toBeLessThanOrEqual(MAX_AIR_TRANSIT_SHUTTLES)

    expect(computeAirTransitFleetSize(20, 30)).toBe(MAX_AIR_TRANSIT_SHUTTLES)
  })

  it('builds procedural Skyport 3D model without external GLB dependency', () => {
    expect(isProceduralBuildingModel(SKYPORT_MODEL_ID)).toBe(true)
    expect(isProceduralBuildingModel('transporte/estacao_trem')).toBe(false)
    expect(buildProceduralBuildingModel('transporte/estacao_trem')).toBeNull()

    const model = buildSkyportHubModel()
    let meshCount = 0
    let hasPadRing = false
    let hasWarmNightGlow = false
    let hasBeacon = false
    model.traverse((obj) => {
      if ((obj as THREE.Mesh).isMesh) meshCount++
      if (obj.userData.skyportPadRing) hasPadRing = true
      if (obj.userData.skyportNightGlow === 'warm') hasWarmNightGlow = true
      if (obj.userData.skyportBeacon) hasBeacon = true
    })

    expect(meshCount).toBeGreaterThan(15)
    expect(hasPadRing).toBe(true)
    expect(hasWarmNightGlow).toBe(true)
    expect(hasBeacon).toBe(true)

    const box = new THREE.Box3().setFromObject(model)
    const size = new THREE.Vector3()
    box.getSize(size)
    // Fits cleanly within 2×2 tile footprint (4×4 world units).
    expect(size.x).toBeLessThanOrEqual(4.0)
    expect(size.z).toBeLessThanOrEqual(4.0)
    expect(size.y).toBeGreaterThan(2.2)
  })

  it('builds procedural AI Compute Center 3D model with night glow tags and castShadow disabled', () => {
    expect(isProceduralBuildingModel(COMPUTE_CENTER_MODEL_ID)).toBe(true)
    const viaFactory = buildProceduralBuildingModel(COMPUTE_CENTER_MODEL_ID)
    expect(viaFactory).not.toBeNull()

    const model = buildComputeCenterModel()
    expect(model.userData.disableCastShadow).toBe(true)

    let meshCount = 0
    let rackGlowCount = 0
    let coolingGlowCount = 0
    let antennaGlowCount = 0
    model.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (mesh.isMesh) {
        meshCount++
        expect(mesh.castShadow).toBe(false)
      }
      if (obj.userData.computeNightGlow === 'rack') rackGlowCount++
      if (obj.userData.computeNightGlow === 'cooling') coolingGlowCount++
      if (obj.userData.computeNightGlow === 'antenna') antennaGlowCount++
    })

    expect(meshCount).toBeGreaterThan(25)
    expect(rackGlowCount).toBeGreaterThan(10)
    expect(coolingGlowCount).toBeGreaterThanOrEqual(2)
    expect(antennaGlowCount).toBeGreaterThanOrEqual(3)

    const box = new THREE.Box3().setFromObject(model)
    const size = new THREE.Vector3()
    box.getSize(size)
    expect(size.x).toBeLessThanOrEqual(4.0)
    expect(size.z).toBeLessThanOrEqual(4.0)
    expect(size.y).toBeGreaterThan(2.4)

    // Tier 1 -> Tier 2 -> Tier 3 visual evolution grows taller and adds meshes while staying within 2x2 footprint.
    const t1 = createComputeCenterGroup(1)
    const t2 = createComputeCenterGroup(2)
    const t3 = createComputeCenterGroup(3)
    const measure = (grp: THREE.Group) => {
      let count = 0
      grp.traverse((o) => {
        const m = o as THREE.Mesh
        if (m.isMesh) {
          count++
          expect(m.castShadow).toBe(false)
        }
      })
      const sz = new THREE.Vector3()
      new THREE.Box3().setFromObject(grp).getSize(sz)
      return { count, sz }
    }
    const m1 = measure(t1)
    const m2 = measure(t2)
    const m3 = measure(t3)
    expect(m2.count).toBeGreaterThan(m1.count)
    expect(m3.count).toBeGreaterThan(m2.count)
    expect(m2.sz.y).toBeGreaterThan(m1.sz.y)
    expect(m3.sz.y).toBeGreaterThan(m2.sz.y)
    expect(m3.sz.x).toBeLessThanOrEqual(4.0)
    expect(m3.sz.z).toBeLessThanOrEqual(4.0)
  })

  it('discovers primary skyport hubs plus existing metropolis secondary vertiport nodes', () => {
    const placements: BuildingInstance[] = [
      makeBuilding('sky-1', SKYPORT_MODEL_ID, 50, 50, 2, 2),
      makeBuilding('train-1', 'transporte/estacao_trem', 60, 50, 2, 2),
      makeBuilding('air-1', 'transporte/aeroporto', 70, 50, 4, 4),
      makeBuilding('hosp-1', 'publicos/hospital', 50, 62, 2, 2),
      makeBuilding('tech-1', 'publicos/centro_tecnologia', 62, 62, 2, 2),
      // Several offices, some close together and some spaced out.
      makeBuilding('off-1', 'comercial/escritorio', 50, 50, 1, 1), // overlaps sky-1 -> filtered by spacing
      makeBuilding('off-2', 'comercial/escritorio', 40, 40, 1, 1),
      makeBuilding('off-3', 'comercial/escritorio', 40, 58, 1, 1),
      makeBuilding('off-4', 'comercial/escritorio', 72, 72, 1, 1),
      makeBuilding('off-5', 'comercial/escritorio', 84, 84, 1, 1),
      makeBuilding('off-6', 'comercial/escritorio', 96, 96, 1, 1), // beyond max 4 office hubs
      makeBuilding('house-1', 'residencial/casa_simples', 55, 55, 1, 1), // ignored
    ]

    const hubs = collectAirTransitHubs(placements)
    expect(hubs.find((h) => h.id === 'sky-1')?.priority).toBe('primary')
    expect(hubs.some((h) => h.id === 'train-1')).toBe(true)
    expect(hubs.some((h) => h.id === 'air-1')).toBe(true)
    expect(hubs.some((h) => h.id === 'hosp-1')).toBe(true)
    expect(hubs.some((h) => h.id === 'tech-1')).toBe(true)
    expect(hubs.some((h) => h.id === 'house-1')).toBe(false)
    // 1 primary + 4 civic secondaries + max 4 spaced offices = 9
    expect(hubs.filter((h) => h.modelId === 'comercial/escritorio')).toHaveLength(4)
  })

  it('runs boarding -> takeoff -> cruise -> landing cycle at Lv.6+ with castShadow disabled and clean dispose', () => {
    const controller = new AirTransitController()
    const placements: BuildingInstance[] = [
      makeBuilding('sky-1', SKYPORT_MODEL_ID, 48, 48, 2, 2),
      makeBuilding('train-1', 'transporte/estacao_trem', 60, 48, 2, 2),
      makeBuilding('tech-1', 'publicos/centro_tecnologia', 54, 62, 2, 2),
      makeBuilding('hosp-1', 'publicos/hospital', 42, 60, 2, 2),
    ]

    // Lv.5 starter town must have zero aircraft.
    controller.setCityLevel(5)
    controller.syncHubs(placements)
    expect(controller.getHubCount()).toBe(4)
    expect(controller.getFleetCount()).toBe(0)

    // Reaching Lv.15 unlocks full low-altitude fleet.
    controller.setCityLevel(15)
    expect(controller.getFleetCount()).toBeGreaterThanOrEqual(5)
    expect(controller.getFleetCount()).toBeLessThanOrEqual(MAX_AIR_TRANSIT_SHUTTLES)

    // Every rendered mesh in air transit must have castShadow disabled.
    controller.group.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (mesh.isMesh) {
        expect(mesh.castShadow).toBe(false)
      }
    })

    // Step across ~35 simulated seconds and verify all 4 phases and cruise altitude bounds.
    controller.setWorldHour(22.5)
    const seenPhases = new Set<string>()
    for (let step = 0; step < 350; step++) {
      controller.step(0.1)
      for (const snap of controller.getShuttleSnapshots()) {
        seenPhases.add(snap.phase)
        expect(snap.cruiseY).toBeGreaterThanOrEqual(AIR_TRANSIT_CRUISE_MIN_Y)
        expect(snap.cruiseY).toBeLessThanOrEqual(AIR_TRANSIT_CRUISE_MAX_Y)
        expect(Number.isFinite(snap.x)).toBe(true)
        expect(Number.isFinite(snap.y)).toBe(true)
        expect(Number.isFinite(snap.z)).toBe(true)
      }
    }

    expect(seenPhases.has('boarding')).toBe(true)
    expect(seenPhases.has('takeoff')).toBe(true)
    expect(seenPhases.has('cruise')).toBe(true)
    expect(seenPhases.has('landing')).toBe(true)

    // Dropping below Lv.6 clears active fleet immediately.
    controller.setCityLevel(4)
    expect(controller.getFleetCount()).toBe(0)

    controller.dispose()
    expect(controller.group.children.every((g) => g.children.length === 0)).toBe(true)
  })
})
