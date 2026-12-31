import * as THREE from 'three'
import { rotatedFootprint } from './catalog'
import { tileToWorldCenterGlobal } from './chunk-streamer'
import { buildComputeCenterModel, COMPUTE_CENTER_MODEL_ID } from './scene-compute-center'
import { TILE_UNIT, type BuildingInstance } from './types'

/** Low-altitude eVTOL air transit unlocks once the city reaches Lv.6. */
export const AIR_TRANSIT_UNLOCK_LEVEL = 6

/** Dedicated procedural futuristic vertiport / high-speed air transit station. */
export const SKYPORT_MODEL_ID = 'transporte/skyport_hub'

export const MAX_AIR_TRANSIT_SHUTTLES = 8
export const AIR_TRANSIT_CRUISE_MIN_Y = 6.5
export const AIR_TRANSIT_CRUISE_MAX_Y = 10.5

/** Height of the elevated Skyport landing deck above terrain elevation. */
export const SKYPORT_DECK_HEIGHT = 1.84

const SECONDARY_HUB_DEFAULT_PAD_Y: Record<string, number> = {
  'transporte/estacao_trem': 2.35,
  'transporte/aeroporto': 2.15,
  'publicos/hospital': 2.55,
  'publicos/centro_tecnologia': 2.65,
  'comercial/escritorio': 2.85,
}

const MAX_SECONDARY_OFFICE_HUBS = 4
const MIN_OFFICE_HUB_SPACING = 6.5
const ALTITUDE_LAYERS = [6.6, 7.55, 8.5, 9.45, 10.35] as const

export type AirTransitPhase = 'boarding' | 'takeoff' | 'cruise' | 'landing'

export interface AirTransitHub {
  id: string
  modelId: string
  priority: 'primary' | 'secondary'
  wx: number
  wz: number
  padY: number
  heading: number
}

export interface AirTransitShuttleSnapshot {
  phase: AirTransitPhase
  x: number
  y: number
  z: number
  cruiseY: number
  fromHubId: string
  toHubId: string
}

interface ShuttleVisual {
  root: THREE.Group
  portStrobe: THREE.Mesh
  starboardStrobe: THREE.Mesh
  dorsalStrobe: THREE.Mesh
  glowRings: THREE.Mesh[]
}

interface ShuttleAgent {
  slotIndex: number
  phase: AirTransitPhase
  phaseElapsed: number
  phaseDuration: number
  fromHubIdx: number
  toHubIdx: number
  cruiseY: number
  ctrlX: number
  ctrlZ: number
  isLoop: boolean
  loopRadius: number
  loopCenterX: number
  loopCenterZ: number
  x: number
  y: number
  z: number
  heading: number
  pitch: number
  bank: number
  cruiseSpeed: number
  strobePhase: number
  visual: ShuttleVisual
}

interface HubBeaconVisual {
  hubId: string
  ring: THREE.Mesh
  baseY: number
  phase: number
  isPrimary: boolean
}

function seededRandom(seed: number): () => number {
  let s = seed | 0
  return () => {
    s = (s + 0x6d2b79f5) | 0
    let t = Math.imul(s ^ (s >>> 15), 1 | s)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

function smoothstep01(t: number): number {
  const c = Math.max(0, Math.min(1, t))
  return c * c * (3 - 2 * c)
}

function lerpAngle(current: number, target: number, alpha: number): number {
  let diff = ((target - current + Math.PI) % (Math.PI * 2)) - Math.PI
  if (diff < -Math.PI) diff += Math.PI * 2
  return current + diff * Math.min(1, Math.max(0, alpha))
}

export function isProceduralBuildingModel(modelId: string): boolean {
  return modelId === SKYPORT_MODEL_ID || modelId === COMPUTE_CENTER_MODEL_ID
}

/**
 * Builds the procedural 3D model for a registered procedural building
 * (e.g. transporte/skyport_hub, energia/compute_center),
 * reusable across both the live 3D scene and the offscreen thumbnail renderer with zero GLB fetches.
 */
export function buildProceduralBuildingModel(modelId: string, tier = 1): THREE.Group | null {
  if (modelId === SKYPORT_MODEL_ID) return buildSkyportHubModel()
  if (modelId === COMPUTE_CENTER_MODEL_ID) return buildComputeCenterModel(tier)
  return null
}

/**
 * Procedural futuristic Skyport / Vertiport Transit Hub (2×2 tiles ≈ 3.52×3.52 world units).
 * Features a streamlined silver-white glass concourse hall, warm gallery lights, cantilevered
 * dual-tier vertiport flight deck, glowing cyan guidance ring, and twin aviation beacon pylons.
 */
export function buildSkyportHubModel(): THREE.Group {
  const root = new THREE.Group()
  root.name = 'procedural-skyport-hub'

  const plinthMat = new THREE.MeshStandardMaterial({ color: 0x344354, roughness: 0.68, metalness: 0.24 })
  const silverMat = new THREE.MeshStandardMaterial({ color: 0xeef4fa, roughness: 0.32, metalness: 0.38 })
  const titaniumMat = new THREE.MeshStandardMaterial({ color: 0x9fb2c7, roughness: 0.42, metalness: 0.52 })
  const glassMat = new THREE.MeshStandardMaterial({
    color: 0x76d4f4,
    emissive: 0x0e587a,
    emissiveIntensity: 0.38,
    roughness: 0.16,
    metalness: 0.32,
  })
  const deckPadMat = new THREE.MeshStandardMaterial({ color: 0x1e2a38, roughness: 0.72, metalness: 0.18 })
  const cyanGlowMat = new THREE.MeshStandardMaterial({
    color: 0x48f2ff,
    emissive: 0x14d4f8,
    emissiveIntensity: 0.92,
    roughness: 0.22,
    metalness: 0.1,
  })
  const warmGlowMat = new THREE.MeshStandardMaterial({
    color: 0xffe2a3,
    emissive: 0xffb347,
    emissiveIntensity: 0.62,
    roughness: 0.3,
    metalness: 0.05,
  })
  const beaconMat = new THREE.MeshStandardMaterial({
    color: 0xff6b6b,
    emissive: 0xff3b3b,
    emissiveIntensity: 0.9,
    roughness: 0.2,
    metalness: 0.1,
  })

  // 1. Base plinth & silver apron trim (fits cleanly within 2×2 tile footprint).
  const plinth = new THREE.Mesh(new THREE.BoxGeometry(3.46, 0.12, 3.46), plinthMat)
  plinth.position.y = 0.06
  root.add(plinth)

  const apronTrim = new THREE.Mesh(new THREE.BoxGeometry(3.54, 0.04, 3.54), silverMat)
  apronTrim.position.y = 0.02
  root.add(apronTrim)

  // Glowing front boarding threshold guide line.
  const entryStrip = new THREE.Mesh(new THREE.BoxGeometry(1.9, 0.02, 0.1), cyanGlowMat)
  entryStrip.position.set(0, 0.13, 1.5)
  root.add(entryStrip)

  // 2. Streamlined silver-white glass concourse hall (aerodynamic rounded ends).
  const hallCore = new THREE.Mesh(new THREE.BoxGeometry(2.1, 0.86, 1.84), silverMat)
  hallCore.position.set(0, 0.55, 0)
  root.add(hallCore)

  const endCapGeo = new THREE.CylinderGeometry(0.92, 0.92, 0.86, 16)
  for (const side of [-1, 1]) {
    const cap = new THREE.Mesh(endCapGeo, silverMat)
    cap.position.set(side * 1.05, 0.55, 0)
    root.add(cap)
  }

  // Panoramic cyan glass curtain wall wrapping front & rear concourse facades.
  const glassWall = new THREE.Mesh(new THREE.BoxGeometry(2.34, 0.56, 1.9), glassMat)
  glassWall.position.set(0, 0.54, 0)
  root.add(glassWall)

  const glassCapGeo = new THREE.CylinderGeometry(0.945, 0.945, 0.52, 16)
  for (const side of [-1, 1]) {
    const gCap = new THREE.Mesh(glassCapGeo, glassMat)
    gCap.position.set(side * 1.02, 0.54, 0)
    root.add(gCap)
  }

  // Structural vertical mullions along the concourse glass.
  const mullionGeo = new THREE.BoxGeometry(0.06, 0.62, 1.96)
  for (let i = -2; i <= 2; i++) {
    const mullion = new THREE.Mesh(mullionGeo, titaniumMat)
    mullion.position.set(i * 0.48, 0.55, 0)
    root.add(mullion)
  }

  // Warm-lit passenger gallery overhang & corridor lights (front & rear).
  const awningGeo = new THREE.BoxGeometry(2.38, 0.06, 0.48)
  const warmBarGeo = new THREE.BoxGeometry(2.2, 0.05, 0.08)
  for (const zDir of [-1, 1]) {
    const awning = new THREE.Mesh(awningGeo, silverMat)
    awning.position.set(0, 0.88, zDir * 1.12)
    root.add(awning)

    const warmStrip = new THREE.Mesh(warmBarGeo, warmGlowMat)
    warmStrip.position.set(0, 0.83, zDir * 1.04)
    warmStrip.userData.skyportNightGlow = 'warm'
    root.add(warmStrip)
  }

  // 3. Dual-tier elevated vertiport deck: intermediate mezzanine + cantilevered upper flight pad.
  const mezzanine = new THREE.Mesh(new THREE.BoxGeometry(2.94, 0.1, 2.18), silverMat)
  mezzanine.position.set(0, 1.04, 0)
  root.add(mezzanine)

  // Four angled titanium support struts carrying the upper sky-deck.
  const strutGeo = new THREE.BoxGeometry(0.14, 0.68, 0.14)
  for (const sx of [-0.95, 0.95]) {
    for (const sz of [-0.72, 0.72]) {
      const strut = new THREE.Mesh(strutGeo, titaniumMat)
      strut.position.set(sx, 1.38, sz)
      strut.rotation.z = sx > 0 ? -0.18 : 0.18
      strut.rotation.x = sz > 0 ? 0.14 : -0.14
      root.add(strut)
    }
  }

  // Elevated cantilevered octagonal flight deck (y = 1.66..1.80).
  const upperDeckRim = new THREE.Mesh(new THREE.CylinderGeometry(1.36, 1.44, 0.14, 8), silverMat)
  upperDeckRim.position.set(0, 1.72, 0)
  upperDeckRim.rotation.y = Math.PI / 8
  root.add(upperDeckRim)

  const upperDeckPad = new THREE.Mesh(new THREE.CylinderGeometry(1.16, 1.16, 0.04, 24), deckPadMat)
  upperDeckPad.position.set(0, 1.8, 0)
  root.add(upperDeckPad)

  // Glowing cyan guidance rings & crisp H-pad marker on the upper deck.
  const outerPadRing = new THREE.Mesh(new THREE.TorusGeometry(0.95, 0.036, 8, 32), cyanGlowMat)
  outerPadRing.rotation.x = Math.PI / 2
  outerPadRing.position.set(0, 1.825, 0)
  outerPadRing.userData.skyportPadRing = true
  root.add(outerPadRing)

  const innerPadRing = new THREE.Mesh(new THREE.TorusGeometry(0.58, 0.018, 6, 24), cyanGlowMat)
  innerPadRing.rotation.x = Math.PI / 2
  innerPadRing.position.set(0, 1.824, 0)
  root.add(innerPadRing)

  const hSideGeo = new THREE.BoxGeometry(0.08, 0.015, 0.56)
  for (const hx of [-0.18, 0.18]) {
    const bar = new THREE.Mesh(hSideGeo, cyanGlowMat)
    bar.position.set(hx, 1.824, 0)
    root.add(bar)
  }
  const hCross = new THREE.Mesh(new THREE.BoxGeometry(0.36, 0.015, 0.08), cyanGlowMat)
  hCross.position.set(0, 1.824, 0)
  root.add(hCross)

  // 4. Twin side aviation beacon pylons + rear sculpted sky-arch rib (unobstructed pad overhead).
  const pylonGeo = new THREE.CylinderGeometry(0.075, 0.13, 2.52, 8)
  const pylonLightGeo = new THREE.BoxGeometry(0.04, 1.85, 0.04)
  const beaconOrbGeo = new THREE.SphereGeometry(0.08, 10, 8)

  for (const side of [-1, 1]) {
    const pylon = new THREE.Mesh(pylonGeo, silverMat)
    pylon.position.set(side * 1.48, 1.38, -0.64)
    root.add(pylon)

    const strip = new THREE.Mesh(pylonLightGeo, cyanGlowMat)
    strip.position.set(side * 1.48, 1.45, -0.56)
    root.add(strip)

    const orb = new THREE.Mesh(beaconOrbGeo, beaconMat)
    orb.position.set(side * 1.48, 2.69, -0.64)
    orb.userData.skyportBeacon = true
    root.add(orb)
  }

  const skyArch = new THREE.Mesh(new THREE.TorusGeometry(1.48, 0.055, 8, 24, Math.PI), titaniumMat)
  skyArch.position.set(0, 1.24, -0.96)
  root.add(skyArch)

  return root
}

/**
 * Discovers active low-altitude vertiport nodes from placed city buildings:
 * - Primary hubs: transporte/skyport_hub
 * - Secondary hubs: train stations, airports, hospitals, tech centers, and a well-spaced subset of offices.
 */
export function collectAirTransitHubs(
  placements: BuildingInstance[],
  getTerrainElevation?: (gx: number, gz: number) => number,
  getBuildingTopY?: (buildingId: string) => number | null,
): AirTransitHub[] {
  const primaries: AirTransitHub[] = []
  const civicSecondaries: AirTransitHub[] = []
  const officeCandidates: AirTransitHub[] = []

  const toHub = (b: BuildingInstance, priority: 'primary' | 'secondary', defaultPadOffset: number): AirTransitHub => {
    const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const wx = start.x + ((w - 1) * TILE_UNIT) / 2
    const wz = start.z + ((h - 1) * TILE_UNIT) / 2
    const elev = getTerrainElevation ? getTerrainElevation(b.x, b.z) : 0
    const measuredTop = priority === 'secondary' && getBuildingTopY ? getBuildingTopY(b.id) : null
    const padY = priority === 'primary'
      ? elev + SKYPORT_DECK_HEIGHT
      : measuredTop !== null && Number.isFinite(measuredTop)
        ? Math.max(elev + 1.4, measuredTop + 0.14)
        : elev + defaultPadOffset
    return {
      id: b.id,
      modelId: b.modelId,
      priority,
      wx,
      wz,
      padY,
      heading: -(b.rot * Math.PI) / 2,
    }
  }

  for (const b of placements) {
    if (b.modelId === SKYPORT_MODEL_ID) {
      primaries.push(toHub(b, 'primary', SKYPORT_DECK_HEIGHT))
    } else if (b.modelId === 'comercial/escritorio') {
      officeCandidates.push(toHub(b, 'secondary', SECONDARY_HUB_DEFAULT_PAD_Y[b.modelId]))
    } else if (b.modelId in SECONDARY_HUB_DEFAULT_PAD_Y) {
      civicSecondaries.push(toHub(b, 'secondary', SECONDARY_HUB_DEFAULT_PAD_Y[b.modelId]))
    }
  }

  const selected: AirTransitHub[] = [...primaries, ...civicSecondaries]

  // Include spatially distributed office towers as rooftop air-taxi stops without crowding one block.
  let addedOffices = 0
  for (const office of officeCandidates) {
    if (addedOffices >= MAX_SECONDARY_OFFICE_HUBS) break
    const tooClose = selected.some((h) => Math.hypot(h.wx - office.wx, h.wz - office.wz) < MIN_OFFICE_HUB_SPACING)
    if (tooClose) continue
    selected.push(office)
    addedOffices++
  }

  return selected
}

/**
 * Computes active eVTOL fleet count:
 * - Strictly 0 below Lv.6 (AIR_TRANSIT_UNLOCK_LEVEL) or with no landing hubs.
 * - Scales dynamically up to 6..8 shuttles as city level & hub network expand.
 */
export function computeAirTransitFleetSize(cityLevel: number, hubCount: number): number {
  if (!Number.isFinite(cityLevel) || cityLevel < AIR_TRANSIT_UNLOCK_LEVEL || hubCount <= 0) {
    return 0
  }
  if (hubCount === 1) return 1
  const levelBonus = Math.floor(Math.max(0, cityLevel - AIR_TRANSIT_UNLOCK_LEVEL) / 2)
  const hubBonus = Math.floor((Math.min(hubCount, 4) + Math.max(0, hubCount - 4) * 0.5) * 0.5)
  const desired = 2 + levelBonus + hubBonus
  return Math.min(MAX_AIR_TRANSIT_SHUTTLES, Math.max(2, Math.min(hubCount + 2, desired)))
}

/**
 * Self-contained futuristic low-altitude eVTOL air transit engine.
 * Runs inside TownSceneController's 30 FPS throttled loop with castShadow=false everywhere.
 */
export class AirTransitController {
  public readonly group = new THREE.Group()

  private shuttleGroup = new THREE.Group()
  private beaconGroup = new THREE.Group()
  private hubs: AirTransitHub[] = []
  private shuttles: ShuttleAgent[] = []
  private hubBeacons: HubBeaconVisual[] = []

  private cityLevel = 1
  private worldHour = 10.5
  private clockSec = 0
  private disposed = false
  private rand = seededRandom(20261230)

  // Shared geometries & materials across all shuttles and hub rings (minimal draw/memory footprint).
  private sharedGeos: THREE.BufferGeometry[] = []
  private sharedMats: THREE.Material[] = []

  private bodyGeo: THREE.SphereGeometry
  private keelGeo: THREE.BoxGeometry
  private canopyGeo: THREE.SphereGeometry
  private armGeo: THREE.BoxGeometry
  private shroudGeo: THREE.TorusGeometry
  private fanGlowGeo: THREE.TorusGeometry
  private tailFinGeo: THREE.BoxGeometry
  private strobeGeo: THREE.SphereGeometry
  private hubRingGeo: THREE.RingGeometry

  private pearlBodyMat: THREE.MeshStandardMaterial
  private trimMat: THREE.MeshStandardMaterial
  private canopyMat: THREE.MeshStandardMaterial
  private shroudMat: THREE.MeshStandardMaterial
  private fanGlowMat: THREE.MeshBasicMaterial
  private portStrobeMat: THREE.MeshBasicMaterial
  private starboardStrobeMat: THREE.MeshBasicMaterial
  private dorsalStrobeMat: THREE.MeshBasicMaterial
  private hubRingMat: THREE.MeshBasicMaterial

  constructor() {
    this.group.name = 'air-transit-root'
    this.shuttleGroup.name = 'air-transit-shuttles'
    this.beaconGroup.name = 'air-transit-hub-rings'
    this.group.add(this.beaconGroup, this.shuttleGroup)

    this.bodyGeo = new THREE.SphereGeometry(0.24, 12, 8)
    this.bodyGeo.scale(0.86, 0.56, 2.05)

    this.keelGeo = new THREE.BoxGeometry(0.18, 0.06, 0.56)

    this.canopyGeo = new THREE.SphereGeometry(0.18, 10, 8)
    this.canopyGeo.scale(0.92, 0.58, 1.48)

    this.armGeo = new THREE.BoxGeometry(0.68, 0.032, 0.075)
    this.shroudGeo = new THREE.TorusGeometry(0.135, 0.026, 6, 16)
    this.shroudGeo.rotateX(Math.PI / 2)

    this.fanGlowGeo = new THREE.TorusGeometry(0.1, 0.017, 6, 16)
    this.fanGlowGeo.rotateX(Math.PI / 2)

    this.tailFinGeo = new THREE.BoxGeometry(0.028, 0.16, 0.22)
    this.strobeGeo = new THREE.SphereGeometry(0.034, 6, 6)

    this.hubRingGeo = new THREE.RingGeometry(0.56, 0.72, 24)
    this.hubRingGeo.rotateX(-Math.PI / 2)

    this.pearlBodyMat = new THREE.MeshStandardMaterial({
      color: 0xf4f8fc,
      roughness: 0.26,
      metalness: 0.34,
    })
    this.trimMat = new THREE.MeshStandardMaterial({
      color: 0xd5e2ef,
      roughness: 0.38,
      metalness: 0.44,
    })
    this.canopyMat = new THREE.MeshStandardMaterial({
      color: 0x4ae6ff,
      emissive: 0x0ea5e9,
      emissiveIntensity: 0.75,
      roughness: 0.14,
      metalness: 0.28,
    })
    this.shroudMat = new THREE.MeshStandardMaterial({
      color: 0x2a3748,
      roughness: 0.5,
      metalness: 0.55,
    })
    this.fanGlowMat = new THREE.MeshBasicMaterial({
      color: 0x46f4ff,
      transparent: true,
      opacity: 0.88,
    })
    this.portStrobeMat = new THREE.MeshBasicMaterial({ color: 0xff4545 })
    this.starboardStrobeMat = new THREE.MeshBasicMaterial({ color: 0x2ce68a })
    this.dorsalStrobeMat = new THREE.MeshBasicMaterial({ color: 0xe6fcff })
    this.hubRingMat = new THREE.MeshBasicMaterial({
      color: 0x38e8ff,
      transparent: true,
      opacity: 0.55,
      side: THREE.DoubleSide,
      depthWrite: false,
    })

    this.sharedGeos.push(
      this.bodyGeo,
      this.keelGeo,
      this.canopyGeo,
      this.armGeo,
      this.shroudGeo,
      this.fanGlowGeo,
      this.tailFinGeo,
      this.strobeGeo,
      this.hubRingGeo,
    )
    this.sharedMats.push(
      this.pearlBodyMat,
      this.trimMat,
      this.canopyMat,
      this.shroudMat,
      this.fanGlowMat,
      this.portStrobeMat,
      this.starboardStrobeMat,
      this.dorsalStrobeMat,
      this.hubRingMat,
    )
  }

  public setCityLevel(level: number) {
    if (!Number.isFinite(level)) return
    const next = Math.max(1, Math.floor(level))
    if (next === this.cityLevel) return
    this.cityLevel = next
    this.rebuildFleet()
  }

  public setWorldHour(hour: number) {
    if (!Number.isFinite(hour)) return
    this.worldHour = ((hour % 24) + 24) % 24
  }

  public syncHubs(
    placements: BuildingInstance[],
    getTerrainElevation?: (gx: number, gz: number) => number,
    getBuildingTopY?: (buildingId: string) => number | null,
  ) {
    const nextHubs = collectAirTransitHubs(placements, getTerrainElevation, getBuildingTopY)
    const prevKey = this.hubs.map((h) => `${h.id}@${h.wx.toFixed(1)},${h.wz.toFixed(1)},${h.padY.toFixed(2)}`).join('|')
    const nextKey = nextHubs.map((h) => `${h.id}@${h.wx.toFixed(1)},${h.wz.toFixed(1)},${h.padY.toFixed(2)}`).join('|')
    this.hubs = nextHubs
    if (prevKey !== nextKey || this.shuttles.length !== computeAirTransitFleetSize(this.cityLevel, this.hubs.length)) {
      this.rebuildFleet()
    }
  }

  public getHubCount(): number {
    return this.hubs.length
  }

  public getFleetCount(): number {
    return this.shuttles.length
  }

  public getShuttleSnapshots(): AirTransitShuttleSnapshot[] {
    return this.shuttles.map((s) => ({
      phase: s.phase,
      x: s.x,
      y: s.y,
      z: s.z,
      cruiseY: s.cruiseY,
      fromHubId: this.hubs[s.fromHubIdx]?.id ?? '',
      toHubId: this.hubs[s.toHubIdx]?.id ?? '',
    }))
  }

  private createShuttleVisual(): ShuttleVisual {
    const root = new THREE.Group()

    const body = new THREE.Mesh(this.bodyGeo, this.pearlBodyMat)
    body.position.set(0, 0.14, 0)
    root.add(body)

    const keel = new THREE.Mesh(this.keelGeo, this.trimMat)
    keel.position.set(0, 0.05, 0)
    root.add(keel)

    // Glowing cyan-blue panoramic cockpit glass facing +Z.
    const canopy = new THREE.Mesh(this.canopyGeo, this.canopyMat)
    canopy.position.set(0, 0.21, 0.14)
    root.add(canopy)

    // Fore & aft outrigger arms + four corner ducted fans / anti-gravity glow rings.
    const glowRings: THREE.Mesh[] = []
    for (const zOff of [0.24, -0.22]) {
      const arm = new THREE.Mesh(this.armGeo, this.trimMat)
      arm.position.set(0, 0.13, zOff)
      root.add(arm)

      for (const xOff of [-0.36, 0.36]) {
        const shroud = new THREE.Mesh(this.shroudGeo, this.shroudMat)
        shroud.position.set(xOff, 0.13, zOff)
        root.add(shroud)

        const glow = new THREE.Mesh(this.fanGlowGeo, this.fanGlowMat)
        glow.position.set(xOff, 0.115, zOff)
        root.add(glow)
        glowRings.push(glow)
      }
    }

    // Sleek V-tail stabilizers at aft (-Z).
    for (const side of [-1, 1]) {
      const fin = new THREE.Mesh(this.tailFinGeo, this.trimMat)
      fin.position.set(side * 0.11, 0.24, -0.36)
      fin.rotation.z = side * -0.42
      fin.rotation.x = -0.18
      root.add(fin)
    }

    // Night aviation navigation & anti-collision strobe lights.
    const portStrobe = new THREE.Mesh(this.strobeGeo, this.portStrobeMat)
    portStrobe.position.set(-0.49, 0.14, 0.24)
    portStrobe.visible = false
    root.add(portStrobe)

    const starboardStrobe = new THREE.Mesh(this.strobeGeo, this.starboardStrobeMat)
    starboardStrobe.position.set(0.49, 0.14, 0.24)
    starboardStrobe.visible = false
    root.add(starboardStrobe)

    const dorsalStrobe = new THREE.Mesh(this.strobeGeo, this.dorsalStrobeMat)
    dorsalStrobe.position.set(0, 0.3, -0.34)
    dorsalStrobe.visible = false
    root.add(dorsalStrobe)

    // Strictly disable shadow casting/receiving on all eVTOL meshes for low CPU/GPU cost.
    root.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (mesh.isMesh) {
        mesh.castShadow = false
        mesh.receiveShadow = false
      }
    })

    return { root, portStrobe, starboardStrobe, dorsalStrobe, glowRings }
  }

  private clearActiveMeshes() {
    while (this.shuttleGroup.children.length > 0) {
      this.shuttleGroup.remove(this.shuttleGroup.children[0])
    }
    while (this.beaconGroup.children.length > 0) {
      this.beaconGroup.remove(this.beaconGroup.children[0])
    }
    this.shuttles = []
    this.hubBeacons = []
  }

  private rebuildFleet() {
    this.clearActiveMeshes()
    const desired = computeAirTransitFleetSize(this.cityLevel, this.hubs.length)
    if (desired <= 0 || this.hubs.length === 0) return

    this.rand = seededRandom(20261230 + this.cityLevel * 97 + this.hubs.length * 31)

    // Subtle pulsing cyan holo-rings on active landing hubs so every stop reads as an aerial station.
    this.hubs.forEach((hub, idx) => {
      const ring = new THREE.Mesh(this.hubRingGeo, this.hubRingMat)
      const scale = hub.priority === 'primary' ? 1.42 : 0.92
      ring.scale.setScalar(scale)
      ring.position.set(hub.wx, hub.padY + 0.015, hub.wz)
      ring.castShadow = false
      ring.receiveShadow = false
      this.beaconGroup.add(ring)
      this.hubBeacons.push({
        hubId: hub.id,
        ring,
        baseY: hub.padY + 0.015,
        phase: idx * 1.15,
        isPrimary: hub.priority === 'primary',
      })
    })

    // Spawn staggered fleet across phases so the sky immediately feels alive like scheduled rail departures.
    const initialPhases: AirTransitPhase[] = ['cruise', 'boarding', 'takeoff', 'cruise', 'landing', 'boarding', 'cruise', 'takeoff']
    for (let i = 0; i < desired; i++) {
      const visual = this.createShuttleVisual()
      this.shuttleGroup.add(visual.root)

      const fromIdx = i % this.hubs.length
      const toIdx = this.pickNextHubIndex(fromIdx, i)
      const fromHub = this.hubs[fromIdx]
      const cruiseY = this.altitudeForSlot(i)
      const initialPhase = initialPhases[i % initialPhases.length]

      const agent: ShuttleAgent = {
        slotIndex: i,
        phase: 'boarding',
        phaseElapsed: 0,
        phaseDuration: 3.0 + this.rand() * 2.0,
        fromHubIdx: fromIdx,
        toHubIdx: toIdx,
        cruiseY,
        ctrlX: fromHub.wx,
        ctrlZ: fromHub.wz,
        isLoop: this.hubs.length === 1,
        loopRadius: 7.5 + (i % 3) * 1.8,
        loopCenterX: fromHub.wx + 7.5,
        loopCenterZ: fromHub.wz,
        x: fromHub.wx,
        y: fromHub.padY,
        z: fromHub.wz,
        heading: fromHub.heading,
        pitch: 0,
        bank: 0,
        cruiseSpeed: 3.3 + this.rand() * 1.1,
        strobePhase: this.rand() * Math.PI * 2,
        visual,
      }

      this.configureRouteGeometry(agent)

      // Seed initial phase progress so shuttles don't all depart in lockstep.
      if (initialPhase === 'boarding') {
        agent.phase = 'boarding'
        agent.phaseDuration = 3.0 + this.rand() * 2.0
        agent.phaseElapsed = this.rand() * agent.phaseDuration * 0.7
      } else if (initialPhase === 'takeoff') {
        agent.phase = 'takeoff'
        agent.phaseDuration = this.computeVerticalDuration(fromHub.padY, agent.cruiseY)
        agent.phaseElapsed = this.rand() * agent.phaseDuration * 0.65
      } else if (initialPhase === 'cruise') {
        agent.phase = 'cruise'
        agent.phaseDuration = this.computeCruiseDuration(agent)
        agent.phaseElapsed = (0.15 + this.rand() * 0.7) * agent.phaseDuration
      } else {
        const toHub = this.hubs[agent.toHubIdx]
        agent.phase = 'landing'
        agent.phaseDuration = this.computeVerticalDuration(toHub.padY, agent.cruiseY)
        agent.phaseElapsed = this.rand() * agent.phaseDuration * 0.65
      }

      this.shuttles.push(agent)
      this.applyAgentTransform(agent, 0.016, false)
    }
  }

  private altitudeForSlot(slotIndex: number): number {
    const base = ALTITUDE_LAYERS[slotIndex % ALTITUDE_LAYERS.length]
    const micro = (Math.floor(slotIndex / ALTITUDE_LAYERS.length) % 2) * 0.14
    return Math.min(AIR_TRANSIT_CRUISE_MAX_Y, Math.max(AIR_TRANSIT_CRUISE_MIN_Y, base + micro))
  }

  private pickNextHubIndex(fromIdx: number, slotIndex: number): number {
    if (this.hubs.length <= 1) return fromIdx

    // Prefer distinct destinations, weighting primary skyport_hub stations higher and avoiding crowded pads.
    const occupied = new Set<number>()
    for (const s of this.shuttles) {
      if (s.slotIndex === slotIndex) continue
      if (s.phase === 'boarding') occupied.add(s.fromHubIdx)
      if (s.phase === 'landing' || s.phase === 'cruise') occupied.add(s.toHubIdx)
    }

    const candidates: Array<{ idx: number; weight: number }> = []
    for (let idx = 0; idx < this.hubs.length; idx++) {
      if (idx === fromIdx) continue
      const h = this.hubs[idx]
      let weight = h.priority === 'primary' ? 3.2 : 1.0
      if (occupied.has(idx)) weight *= 0.35
      candidates.push({ idx, weight })
    }

    const total = candidates.reduce((sum, c) => sum + c.weight, 0)
    let pick = this.rand() * total
    for (const c of candidates) {
      pick -= c.weight
      if (pick <= 0) return c.idx
    }
    return candidates[candidates.length - 1].idx
  }

  private configureRouteGeometry(agent: ShuttleAgent) {
    const fromHub = this.hubs[agent.fromHubIdx]
    const toHub = this.hubs[agent.toHubIdx]
    if (!fromHub || !toHub) return

    if (this.hubs.length <= 1 || agent.fromHubIdx === agent.toHubIdx) {
      agent.isLoop = true
      const angle = (agent.slotIndex * 1.7 + this.clockSec * 0.1) % (Math.PI * 2)
      agent.loopRadius = 7.5 + (agent.slotIndex % 3) * 1.6
      agent.loopCenterX = fromHub.wx + Math.cos(angle) * agent.loopRadius
      agent.loopCenterZ = fromHub.wz + Math.sin(angle) * agent.loopRadius
      return
    }

    agent.isLoop = false
    const dx = toHub.wx - fromHub.wx
    const dz = toHub.wz - fromHub.wz
    const dist = Math.hypot(dx, dz) || 1
    // Offset the quadratic control point to the right of travel so opposing routes separate smoothly.
    const rightX = -dz / dist
    const rightZ = dx / dist
    const bend = Math.min(7.5, Math.max(1.8, dist * 0.22))
    agent.ctrlX = (fromHub.wx + toHub.wx) * 0.5 + rightX * bend
    agent.ctrlZ = (fromHub.wz + toHub.wz) * 0.5 + rightZ * bend
  }

  private computeVerticalDuration(padY: number, cruiseY: number): number {
    const climb = Math.abs(cruiseY - padY)
    return Math.max(2.2, Math.min(3.8, climb / 2.4))
  }

  private computeCruiseDuration(agent: ShuttleAgent): number {
    if (agent.isLoop) {
      return (2 * Math.PI * agent.loopRadius) / Math.max(2.0, agent.cruiseSpeed)
    }
    const fromHub = this.hubs[agent.fromHubIdx]
    const toHub = this.hubs[agent.toHubIdx]
    if (!fromHub || !toHub) return 4.0
    const d1 = Math.hypot(agent.ctrlX - fromHub.wx, agent.ctrlZ - fromHub.wz)
    const d2 = Math.hypot(toHub.wx - agent.ctrlX, toHub.wz - agent.ctrlZ)
    const approxArcLen = (d1 + d2) * 0.92
    return Math.max(2.6, approxArcLen / Math.max(2.0, agent.cruiseSpeed))
  }

  public step(dtSec: number) {
    if (this.disposed || this.shuttles.length === 0 || this.hubs.length === 0) return
    const dt = Math.min(0.1, Math.max(0.001, dtSec))
    this.clockSec += dt

    const isNight = this.worldHour >= 19.0 || this.worldHour < 6.0
    const isTwilight = !isNight && (this.worldHour >= 17.5 || this.worldHour < 7.0)

    // Track which hubs currently have a shuttle boarding or landing to accentuate pad ring breathing.
    const activeHubIds = new Set<string>()
    for (const agent of this.shuttles) {
      this.stepAgentStateMachine(agent, dt)
      if (agent.phase === 'boarding') {
        const h = this.hubs[agent.fromHubIdx]
        if (h) activeHubIds.add(h.id)
      } else if (agent.phase === 'landing') {
        const h = this.hubs[agent.toHubIdx]
        if (h) activeHubIds.add(h.id)
      }
      this.applyAgentTransform(agent, dt, isNight || isTwilight)
    }

    // Gentle breathing animation on active vertipad guidance rings.
    this.hubRingMat.opacity = isNight ? 0.72 : 0.48
    for (const beacon of this.hubBeacons) {
      const busy = activeHubIds.has(beacon.hubId)
      const speed = busy ? 2.8 : 1.4
      const amp = busy ? 0.08 : 0.03
      const pulse = Math.sin(this.clockSec * speed + beacon.phase)
      const baseScale = beacon.isPrimary ? 1.42 : 0.92
      beacon.ring.scale.setScalar(baseScale * (1 + pulse * amp))
      beacon.ring.position.y = beacon.baseY + (pulse * 0.5 + 0.5) * 0.025
    }
  }

  private stepAgentStateMachine(agent: ShuttleAgent, dt: number) {
    agent.phaseElapsed += dt
    if (agent.phaseElapsed < agent.phaseDuration) return

    const overflow = agent.phaseElapsed - agent.phaseDuration
    if (agent.phase === 'boarding') {
      agent.toHubIdx = this.pickNextHubIndex(agent.fromHubIdx, agent.slotIndex)
      agent.cruiseY = this.altitudeForSlot(agent.slotIndex + (agent.toHubIdx % 3))
      this.configureRouteGeometry(agent)
      const fromHub = this.hubs[agent.fromHubIdx]
      agent.phase = 'takeoff'
      agent.phaseDuration = this.computeVerticalDuration(fromHub.padY, agent.cruiseY)
      agent.phaseElapsed = Math.min(overflow, agent.phaseDuration * 0.5)
      return
    }

    if (agent.phase === 'takeoff') {
      agent.phase = 'cruise'
      agent.phaseDuration = this.computeCruiseDuration(agent)
      agent.phaseElapsed = Math.min(overflow, agent.phaseDuration * 0.5)
      return
    }

    if (agent.phase === 'cruise') {
      const toHub = this.hubs[agent.toHubIdx]
      agent.phase = 'landing'
      agent.phaseDuration = this.computeVerticalDuration(toHub.padY, agent.cruiseY)
      agent.phaseElapsed = Math.min(overflow, agent.phaseDuration * 0.5)
      return
    }

    // Completed landing -> dock at destination hub and board passengers for 3..5 seconds.
    agent.fromHubIdx = agent.toHubIdx
    agent.phase = 'boarding'
    agent.phaseDuration = 3.0 + this.rand() * 2.0
    agent.phaseElapsed = Math.min(overflow, 0.25)
  }

  private applyAgentTransform(agent: ShuttleAgent, dt: number, showStrobes: boolean) {
    const fromHub = this.hubs[agent.fromHubIdx]
    const toHub = this.hubs[agent.toHubIdx]
    if (!fromHub || !toHub) return

    const rawT = Math.max(0, Math.min(1, agent.phaseElapsed / Math.max(0.001, agent.phaseDuration)))
    let targetHeading = agent.heading
    let targetPitch = 0
    let targetBank = 0
    let rotorGlowScale = 1.0

    if (agent.phase === 'boarding') {
      agent.x = fromHub.wx
      agent.y = fromHub.padY
      agent.z = fromHub.wz
      targetHeading = fromHub.heading
      targetPitch = 0
      targetBank = 0
      rotorGlowScale = 0.72 + Math.sin(this.clockSec * 2.2 + agent.strobePhase) * 0.08
    } else if (agent.phase === 'takeoff') {
      const eased = smoothstep01(rawT)
      agent.x = fromHub.wx
      agent.y = fromHub.padY + (agent.cruiseY - fromHub.padY) * eased
      agent.z = fromHub.wz
      const startAngle = agent.isLoop
        ? Math.atan2(fromHub.wz - agent.loopCenterZ, fromHub.wx - agent.loopCenterX)
        : 0
      const dx = agent.isLoop ? -Math.sin(startAngle) : agent.ctrlX - fromHub.wx
      const dz = agent.isLoop ? Math.cos(startAngle) : agent.ctrlZ - fromHub.wz
      if (Math.hypot(dx, dz) > 0.05) {
        targetHeading = Math.atan2(dx, dz)
      }
      targetPitch = -Math.sin(rawT * Math.PI) * 0.08
      targetBank = 0
      rotorGlowScale = 1.15
    } else if (agent.phase === 'cruise') {
      if (agent.isLoop) {
        const startAngle = Math.atan2(fromHub.wz - agent.loopCenterZ, fromHub.wx - agent.loopCenterX)
        const theta = startAngle + rawT * Math.PI * 2
        agent.x = agent.loopCenterX + Math.cos(theta) * agent.loopRadius
        agent.z = agent.loopCenterZ + Math.sin(theta) * agent.loopRadius
        agent.y = agent.cruiseY + Math.sin(rawT * Math.PI) * 0.35
        const vx = -Math.sin(theta)
        const vz = Math.cos(theta)
        targetHeading = Math.atan2(vx, vz)
        targetBank = -0.14
        targetPitch = 0.03
      } else {
        // Quadratic Bézier flight corridor with gentle altitude arch.
        const u = 1 - rawT
        agent.x = u * u * fromHub.wx + 2 * u * rawT * agent.ctrlX + rawT * rawT * toHub.wx
        agent.z = u * u * fromHub.wz + 2 * u * rawT * agent.ctrlZ + rawT * rawT * toHub.wz
        agent.y = agent.cruiseY + Math.sin(rawT * Math.PI) * 0.32

        const vx = 2 * u * (agent.ctrlX - fromHub.wx) + 2 * rawT * (toHub.wx - agent.ctrlX)
        const vz = 2 * u * (agent.ctrlZ - fromHub.wz) + 2 * rawT * (toHub.wz - agent.ctrlZ)
        const speedHoriz = Math.hypot(vx, vz) || 1
        targetHeading = Math.atan2(vx, vz)

        // Compute subtle natural roll/bank from curve turn rate (2nd derivative cross velocity).
        const ax = 2 * (toHub.wx - 2 * agent.ctrlX + fromHub.wx)
        const az = 2 * (toHub.wz - 2 * agent.ctrlZ + fromHub.wz)
        const cross = (vx * az - vz * ax) / (speedHoriz * speedHoriz * speedHoriz + 1)
        targetBank = THREE.MathUtils.clamp(-cross * 2.4, -0.22, 0.22)
        targetPitch = 0.045
      }
      rotorGlowScale = 1.0
    } else {
      // Landing: smooth vertical descent onto destination vertipad.
      const eased = smoothstep01(rawT)
      agent.x = toHub.wx
      agent.y = agent.cruiseY + (toHub.padY - agent.cruiseY) * eased
      agent.z = toHub.wz
      targetHeading = toHub.heading
      targetPitch = (1 - eased) * 0.05
      targetBank = 0
      rotorGlowScale = 1.12 - eased * 0.25
    }

    const smoothRate = Math.min(1, dt * 6.5)
    agent.heading = lerpAngle(agent.heading, targetHeading, smoothRate)
    agent.pitch += (targetPitch - agent.pitch) * smoothRate
    agent.bank += (targetBank - agent.bank) * smoothRate

    const { root, portStrobe, starboardStrobe, dorsalStrobe, glowRings } = agent.visual
    root.position.set(agent.x, agent.y, agent.z)
    root.rotation.set(agent.pitch, agent.heading, agent.bank, 'YXZ')

    for (let r = 0; r < glowRings.length; r++) {
      glowRings[r].scale.setScalar(rotorGlowScale)
    }

    // Aviation nav lights solid at dusk/night, dorsal anti-collision strobe blinks sharply.
    portStrobe.visible = showStrobes
    starboardStrobe.visible = showStrobes
    const blinkCycle = (this.clockSec * 1.4 + agent.strobePhase) % 1.0
    dorsalStrobe.visible = showStrobes && blinkCycle < 0.22
  }

  public dispose() {
    if (this.disposed) return
    this.disposed = true
    this.clearActiveMeshes()
    for (const geo of this.sharedGeos) geo.dispose()
    for (const mat of this.sharedMats) mat.dispose()
    this.sharedGeos = []
    this.sharedMats = []
  }
}
