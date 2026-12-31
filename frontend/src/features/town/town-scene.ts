import * as THREE from 'three'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import {
  computePropSlotFromLocal,
  getPropSlotOffset,
  isPropModel,
  resolveEvolutionModelId,
  rotatedFootprint,
} from './catalog'
import {
  WORLD_ANCHOR_TILE_X,
  WORLD_ANCHOR_TILE_Z,
  chunkWorldCenter,
  getDistrictBiome,
  getOuterRingCoords,
  getWorldBounds,
  tileToWorldCenterGlobal,
  worldToChunkCoord,
  worldToTileGlobal,
} from './chunk-streamer'
import {
  TownModelLoader,
  disposeMaterialTextures,
  instantiateSharedPrototype,
  isWindowGlowMaterial,
} from './model-loader'
import { computeRoadAutoTiles, ROAD_MASK_E, ROAD_MASK_N, ROAD_MASK_S, ROAD_MASK_W } from './road-autotile'
import { applyAtmosphereHour, createAtmosphereRig, type AtmosphereRig } from './scene-atmosphere'
import {
  AirTransitController,
  isProceduralBuildingModel,
} from './scene-air-transit'
import { COMPUTE_CENTER_MODEL_ID } from './scene-compute-center'
import { LivingWorldController, type CitizenSelection } from './scene-living-world'
import { SceneGameFeel } from './scene-game-feel'
import type { CalendarDayKind } from './citizen-routine-dsl'
import { buildSculptedTerrainGroup } from './scene-terrain'
import type { CitySignals } from './sim/citizen-utility-ai'
import { getLocalRealHour } from './sim/world-clock'
import {
  CHUNK_SIZE,
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  TILE_UNIT,
  WORLD_SIZE,
  type BuildingInstance,
  type CameraSnapshot,
  type CameraViewportBounds,
  type CatalogItem,
  type PropSlot,
  type RoadCell,
  type RoadKind,
  type RotationQuarter,
  type TerrainCell,
  type TerrainChunk,
  type TerrainKind,
} from './types'

export interface GhostPreviewSpec {
  x: number
  z: number
  w: number
  h: number
  rot: RotationQuarter
  valid: boolean
  isProp?: boolean
  slot?: PropSlot
}

export interface TownRenderStats {
  drawCalls: number
  triangles: number
  geometries: number
  textures: number
}

export interface TownSceneCallbacks {
  onSelectBuilding: (buildingId: string | null) => void
  onSelectCitizen?: (citizen: CitizenSelection | null) => void
  onFollowCitizenChange?: (citizenId: string | null) => void
  onClickTile: (gx: number, gz: number, slot?: PropSlot) => void
  onHoverTile: (gx: number | null, gz: number | null, slot?: PropSlot) => void
  onContextLost?: () => void
  onContextRestored?: () => void
  onFrame?: () => void
  onCameraChange?: (bounds: CameraViewportBounds) => void
}

const TERRAIN_COLORS: Record<TerrainKind, number> = {
  grass: 0x9bd688,
  forest: 0x88c87a,
  water: 0x6fd0e8,
  sand: 0xe9dcb2,
  hill: 0x8fc97e,
  ramp: 0xa0d28c,
}

const ROAD_COLORS: Record<RoadKind, number> = {
  asphalt: 0x39414a,
  dirt: 0x9c7b54,
  bridge: 0x7a6552,
}

const CATEGORY_COLORS: Record<string, number> = {
  residencial: 0xd88c6a,
  comercial: 0x5c9ce6,
  beira_rio: 0x47b0b8,
  ruas: 0x6e7681,
  terreno: 0x6ea063,
  vegetacao: 0x3d8b4e,
  industrial: 0x9b8875,
  anexos: 0xb99d7a,
  mobiliario: 0x8ea0b5,
  energia: 0xe3b341,
  agua: 0x4ca6e8,
  residuos: 0x7c8f73,
  agro: 0x9bb556,
  veiculos: 0xd96b6b,
  publicos: 0x7b8cde,
  parques: 0x52a866,
  lazer: 0xe082a0,
  transporte: 0x62a8d4,
}

const DISTRICT_ZOOM_THRESHOLD = 32
const COMMS_TOWER_MODEL_ID = 'energia/torre_celular'

export function tileToWorldCenter(gx: number, gz: number, _chunk?: TerrainChunk): { x: number; z: number } {
  return tileToWorldCenterGlobal(gx, gz)
}

export function worldToTile(wx: number, wz: number, _chunk?: TerrainChunk): { gx: number; gz: number } | null {
  return worldToTileGlobal(wx, wz)
}

function worldToTileAndSlot(wx: number, wz: number): { gx: number; gz: number; slot: PropSlot } | null {
  const tx = wx / TILE_UNIT + WORLD_ANCHOR_TILE_X
  const tz = wz / TILE_UNIT + WORLD_ANCHOR_TILE_Z
  const gx = Math.floor(tx)
  const gz = Math.floor(tz)
  if (gx < 0 || gz < 0 || gx >= WORLD_SIZE || gz >= WORLD_SIZE) return null
  return {
    gx,
    gz,
    slot: computePropSlotFromLocal(tx - gx, tz - gz),
  }
}

export class TownSceneController {
  private container: HTMLElement
  private callbacks: TownSceneCallbacks
  private renderer: THREE.WebGLRenderer
  private scene: THREE.Scene
  private camera: THREE.PerspectiveCamera
  private controls: OrbitControls
  private atmosphere: AtmosphereRig
  private forestCrowns: THREE.InstancedMesh[] = []
  private shoreFoam: THREE.InstancedMesh | null = null
  private cloudGroup = new THREE.Group()
  private cloudItems: Array<{ mesh: THREE.Group; speed: number; baseY: number; phase: number }> = []
  private livingWorld = new LivingWorldController()
  private airTransit = new AirTransitController()
  private gameFeel: SceneGameFeel
  private roads: RoadCell[] = []
  private animStartMs = performance.now()
  private lastFrameMs = performance.now()
  private lastRenderMs = 0
  private lastShadowMs = 0
  private shadowDirty = true
  private interacting = false
  private worldHour = getLocalRealHour()
  private modelLoader: TownModelLoader

  private terrainGroup = new THREE.Group()
  private outerSkirtGroup = new THREE.Group()
  private roadGroup = new THREE.Group()
  private buildingGroup = new THREE.Group()
  private overlayGroup = new THREE.Group()
  private groundPickPlane: THREE.Mesh

  private terrainMap = new Map<string, TerrainCell>()
  private unlockedDistricts = new Set<string>(['chunk_3_3'])
  private focusCx = STARTER_CHUNK_X
  private focusCz = STARTER_CHUNK_Z
  private lastZoomTier: 'street' | 'district' = 'street'
  private lastReportedFocus = ''
  private catalogMap = new Map<string, CatalogItem>()
  private placements: BuildingInstance[] = []
  private placementsInitialized = false
  private buildingNodes = new Map<
    string,
    { group: THREE.Group; isProd: boolean; modelId: string; renderModelId: string; tier: number }
  >()
  private tileToBuildingId = new Map<string, string>()
  private propSlotToBuildingId = new Map<string, string>()
  private roadTileSet = new Set<string>()

  // Shared translucent material for production-building highlight mode (never mutates original materials).
  private dimmedMaterial: THREE.MeshStandardMaterial
  private prodRingGeo: THREE.RingGeometry
  private prodRingMat: THREE.MeshBasicMaterial
  private commsTier2RingGeo: THREE.TorusGeometry
  private commsTier3RingGeo: THREE.TorusGeometry
  private commsTipOrbGeo: THREE.SphereGeometry
  private commsTier2Mat: THREE.MeshStandardMaterial
  private commsTier3Mat: THREE.MeshStandardMaterial
  private selectionGeo: THREE.EdgesGeometry
  private selectionMat: THREE.LineBasicMaterial
  private selectionBox: THREE.LineSegments | null = null
  private hoverMat: THREE.LineBasicMaterial
  private hoverBox: THREE.LineSegments
  private hoveredBuildingId: string | null = null
  private citizenSelectionRingGeo: THREE.RingGeometry
  private citizenSelectionRingMat: THREE.MeshBasicMaterial
  private citizenSelectionRing: THREE.Mesh
  private ghostMesh: THREE.Mesh
  private ghostValidMat: THREE.MeshBasicMaterial
  private ghostInvalidMat: THREE.MeshBasicMaterial
  private originalMaterials = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
  private protectedMaterials = new Set<THREE.Material>()
  private protectedGeometries = new Set<THREE.BufferGeometry>()

  private highlightProduction = false
  private selectedBuildingId: string | null = null
  private selectedCitizenId: string | null = null
  private pickBuildings = true
  private reducedMotion = false

  private raycaster = new THREE.Raycaster()
  private pointer = new THREE.Vector2()
  private pointerDownPos: { x: number; y: number } | null = null

  private rafId: number | null = null
  private disposed = false
  private contextLost = false
  private resizeObserver: ResizeObserver | null = null

  private boundPointerDown: (e: PointerEvent) => void
  private boundPointerUp: (e: PointerEvent) => void
  private boundPointerMove: (e: PointerEvent) => void
  private boundWheel: () => void
  private boundVisibilityChange: () => void
  private boundContextLost: (e: Event) => void
  private boundContextRestored: () => void

  constructor(container: HTMLElement, callbacks: TownSceneCallbacks, theme: 'dark' | 'light' = 'dark', initialCamera?: CameraSnapshot) {
    this.container = container
    this.callbacks = callbacks

    this.renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'default' })
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 1.5))
    this.renderer.shadowMap.enabled = true
    this.renderer.shadowMap.type = THREE.PCFShadowMap
    this.renderer.shadowMap.autoUpdate = false
    this.renderer.shadowMap.needsUpdate = true
    this.renderer.outputColorSpace = THREE.SRGBColorSpace
    this.renderer.toneMapping = THREE.ACESFilmicToneMapping
    this.renderer.toneMappingExposure = 1.06
    this.renderer.domElement.className = 'town-canvas'
    this.container.appendChild(this.renderer.domElement)

    this.scene = new THREE.Scene()
    this.camera = new THREE.PerspectiveCamera(42, Math.max(1, container.clientWidth) / Math.max(1, container.clientHeight), 0.5, 360)
    if (initialCamera) {
      this.camera.position.set(...initialCamera.pos)
    } else {
      this.camera.position.set(14, 24, 34)
    }

    this.controls = new OrbitControls(this.camera, this.renderer.domElement)
    this.controls.enableDamping = true
    this.controls.dampingFactor = 0.08
    this.controls.minDistance = 8
    this.controls.maxDistance = 90
    this.controls.minPolarAngle = 0.35
    this.controls.maxPolarAngle = Math.PI / 2.25
    if (initialCamera) {
      this.controls.target.set(...initialCamera.target)
    } else {
      this.controls.target.set(0, 0, 4)
    }
    this.controls.addEventListener('start', () => {
      this.interacting = true
    })
    this.controls.addEventListener('end', () => {
      this.interacting = false
      this.shadowDirty = true
    })

    this.gameFeel = new SceneGameFeel(this.camera, this.controls.target, {
      onFollowChange: (entityId) => this.callbacks.onFollowCitizenChange?.(entityId),
      minCameraDistance: this.controls.minDistance,
      maxCameraDistance: this.controls.maxDistance,
    })

    this.atmosphere = createAtmosphereRig()
    this.modelLoader = new TownModelLoader({
      onPrototypeLoaded: (proto) => {
        if (proto.nightGlowEligible) {
          const glowMats = Array.from(proto.sharedMaterials).filter(isWindowGlowMaterial)
          if (glowMats.length > 0) {
            this.atmosphere.registerNightGlowMaterials(glowMats, 'window')
          }
        }
      },
    })

    this.initAmbientLife()

    this.scene.add(
      this.atmosphere.skyMesh,
      this.atmosphere.ambientLight,
      this.atmosphere.hemiLight,
      this.atmosphere.sunLight,
      this.atmosphere.sunLight.target,
      this.atmosphere.fillLight,
      this.atmosphere.oceanMesh,
      this.cloudGroup,
    )
    this.scene.add(
      this.outerSkirtGroup,
      this.terrainGroup,
      this.roadGroup,
      this.buildingGroup,
      this.livingWorld.group,
      this.airTransit.group,
      this.gameFeel.group,
      this.overlayGroup,
    )

    // Full 128x128 ground picking plane centered on world bounds.
    const bounds = getWorldBounds()
    const worldSpan = WORLD_SIZE * TILE_UNIT
    const pickGeo = new THREE.PlaneGeometry(worldSpan, worldSpan)
    pickGeo.rotateX(-Math.PI / 2)
    const pickMat = new THREE.MeshBasicMaterial({ visible: false })
    this.groundPickPlane = new THREE.Mesh(pickGeo, pickMat)
    this.groundPickPlane.position.set((bounds.minX + bounds.maxX) / 2, 0, (bounds.minZ + bounds.maxZ) / 2)
    this.scene.add(this.groundPickPlane)

    this.dimmedMaterial = new THREE.MeshStandardMaterial({
      color: 0x8b949e,
      transparent: true,
      opacity: 0.24,
      roughness: 0.9,
      metalness: 0.05,
      depthWrite: false,
    })
    this.prodRingGeo = new THREE.RingGeometry(0.65, 0.92, 24)
    this.prodRingGeo.rotateX(-Math.PI / 2)
    this.prodRingMat = new THREE.MeshBasicMaterial({ color: 0x3fb950, side: THREE.DoubleSide })

    this.commsTier2RingGeo = new THREE.TorusGeometry(0.42, 0.032, 8, 24)
    this.commsTier2RingGeo.rotateX(Math.PI / 2)
    this.commsTier3RingGeo = new THREE.TorusGeometry(0.54, 0.038, 8, 28)
    this.commsTier3RingGeo.rotateX(Math.PI / 2)
    this.commsTipOrbGeo = new THREE.SphereGeometry(0.085, 10, 8)
    this.commsTier2Mat = new THREE.MeshStandardMaterial({
      color: 0x62f4ff,
      emissive: 0x14d4ff,
      emissiveIntensity: 1.05,
      roughness: 0.18,
      metalness: 0.12,
    })
    this.commsTier3Mat = new THREE.MeshStandardMaterial({
      color: 0xffe08a,
      emissive: 0xffb838,
      emissiveIntensity: 1.15,
      roughness: 0.18,
      metalness: 0.28,
    })

    const tmpSelBox = new THREE.BoxGeometry(1, 1, 1)
    this.selectionGeo = new THREE.EdgesGeometry(tmpSelBox)
    tmpSelBox.dispose()
    this.selectionMat = new THREE.LineBasicMaterial({ color: 0x58a6ff })

    this.hoverMat = new THREE.LineBasicMaterial({ color: 0x79c0ff, transparent: true, opacity: 0.72 })
    this.hoverBox = new THREE.LineSegments(this.selectionGeo, this.hoverMat)
    this.hoverBox.visible = false
    this.overlayGroup.add(this.hoverBox)

    this.citizenSelectionRingGeo = new THREE.RingGeometry(0.24, 0.34, 20)
    this.citizenSelectionRingGeo.rotateX(-Math.PI / 2)
    this.citizenSelectionRingMat = new THREE.MeshBasicMaterial({ color: 0x58a6ff, side: THREE.DoubleSide })
    this.citizenSelectionRing = new THREE.Mesh(this.citizenSelectionRingGeo, this.citizenSelectionRingMat)
    this.citizenSelectionRing.visible = false
    this.overlayGroup.add(this.citizenSelectionRing)

    const ghostGeo = new THREE.BoxGeometry(1, 0.24, 1)
    this.ghostValidMat = new THREE.MeshBasicMaterial({ color: 0x3fb950, transparent: true, opacity: 0.45, depthWrite: false })
    this.ghostInvalidMat = new THREE.MeshBasicMaterial({ color: 0xf85149, transparent: true, opacity: 0.5, depthWrite: false })
    this.ghostMesh = new THREE.Mesh(ghostGeo, this.ghostValidMat)
    this.ghostMesh.visible = false
    this.overlayGroup.add(this.ghostMesh)

    for (const m of [
      this.dimmedMaterial,
      this.prodRingMat,
      this.commsTier2Mat,
      this.commsTier3Mat,
      this.selectionMat,
      this.hoverMat,
      this.citizenSelectionRingMat,
      this.ghostValidMat,
      this.ghostInvalidMat,
      pickMat,
    ]) {
      this.protectedMaterials.add(m)
    }
    for (const g of [
      this.prodRingGeo,
      this.commsTier2RingGeo,
      this.commsTier3RingGeo,
      this.commsTipOrbGeo,
      this.selectionGeo,
      this.citizenSelectionRingGeo,
      ghostGeo,
      pickGeo,
    ]) {
      this.protectedGeometries.add(g)
    }

    this.setThemeMode(theme)
    this.handleResize()

    this.boundPointerDown = (e) => {
      this.gameFeel.cancelFlyTo()
      if (e.button !== 0) {
        this.gameFeel.handleUserInput('drag')
        return
      }
      this.pointerDownPos = { x: e.clientX, y: e.clientY }
    }
    this.boundPointerUp = (e) => {
      if (e.button !== 0 || !this.pointerDownPos) return
      const dist = Math.hypot(e.clientX - this.pointerDownPos.x, e.clientY - this.pointerDownPos.y)
      this.pointerDownPos = null
      if (dist > 6) return
      this.handleClick(e)
    }
    this.boundPointerMove = (e) => {
      if (this.pointerDownPos && this.gameFeel.isFollowing()) {
        const dist = Math.hypot(e.clientX - this.pointerDownPos.x, e.clientY - this.pointerDownPos.y)
        if (dist > 4) {
          this.gameFeel.handleUserInput('drag')
        }
      }
      this.handlePointerMove(e)
    }
    this.boundWheel = () => {
      this.gameFeel.handleUserInput('wheel')
    }
    this.boundVisibilityChange = () => {
      if (document.hidden) this.stopLoop()
      else if (!this.disposed && !this.contextLost) this.startLoop()
    }
    this.boundContextLost = (e) => {
      e.preventDefault()
      this.contextLost = true
      this.stopLoop()
      this.callbacks.onContextLost?.()
    }
    this.boundContextRestored = () => {
      this.contextLost = false
      this.callbacks.onContextRestored?.()
      if (!this.disposed && !document.hidden) this.startLoop()
    }

    const dom = this.renderer.domElement
    dom.addEventListener('pointerdown', this.boundPointerDown)
    dom.addEventListener('pointerup', this.boundPointerUp)
    dom.addEventListener('pointermove', this.boundPointerMove)
    dom.addEventListener('wheel', this.boundWheel, { passive: true })
    dom.addEventListener('webglcontextlost', this.boundContextLost)
    dom.addEventListener('webglcontextrestored', this.boundContextRestored)
    document.addEventListener('visibilitychange', this.boundVisibilityChange)

    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver(() => this.handleResize())
      this.resizeObserver.observe(this.container)
    }

    if (!document.hidden) this.startLoop()
  }

  public setThemeMode(_theme: 'dark' | 'light') {
    applyAtmosphereHour(this.atmosphere, this.scene, this.worldHour)
  }

  /** Syncs sun angle, sky/fog warmth, ocean shimmer, and citizen/traffic schedule to the 24h world clock. */
  public setWorldHour(hour: number) {
    if (!Number.isFinite(hour)) return
    this.worldHour = ((hour % 24) + 24) % 24
    applyAtmosphereHour(this.atmosphere, this.scene, this.worldHour)
    this.livingWorld.setWorldHour(this.worldHour)
    this.airTransit.setWorldHour(this.worldHour)
    this.syncSkyportNightLighting()
    this.shadowDirty = true
  }

  /** Unlocks and scales the low-altitude eVTOL air transit network based on current city level. */
  public setCityLevel(level: number) {
    if (!Number.isFinite(level)) return
    this.airTransit.setCityLevel(level)
  }

  /** Scales active visible low-poly citizens to the current simulated city population. */
  public setPopulation(population: number) {
    if (!Number.isFinite(population)) return
    this.livingWorld.setPopulation(population)
  }

  public setCalendarKind(kind: CalendarDayKind) {
    this.livingWorld.setCalendarKind(kind)
  }

  public setDayOfWeek(dayOfWeek: number) {
    this.livingWorld.setDayOfWeek(dayOfWeek)
  }

  /** Feeds live city utility supply/demand ratios and livability into citizen Utility AI. */
  public setCitySignals(signals: Partial<CitySignals>) {
    this.livingWorld.setCitySignals(signals)
  }

  public setSelectedCitizen(citizenId: string | null) {
    this.selectedCitizenId = citizenId
    this.updateCitizenSelectionRing()
  }

  public getCitizenById(citizenId: string): CitizenSelection | null {
    return this.livingWorld.getCitizenById(citizenId)
  }

  private updateCitizenSelectionRing() {
    if (!this.selectedCitizenId) {
      this.citizenSelectionRing.visible = false
      return
    }
    const sel = this.livingWorld.getCitizenById(this.selectedCitizenId)
    if (!sel || sel.indoors) {
      this.citizenSelectionRing.visible = false
      return
    }
    this.citizenSelectionRing.visible = true
    this.citizenSelectionRing.position.set(sel.worldPos.x, 0.11, sel.worldPos.z)
  }

  private initAmbientLife() {
    // 1. Fluffy low-poly clouds drifting slowly across the coastal sky.
    const cloudGeo = new THREE.DodecahedronGeometry(1.4, 0)
    const cloudMat = new THREE.MeshStandardMaterial({
      color: 0xffffff,
      roughness: 0.95,
      metalness: 0,
      transparent: true,
      opacity: 0.86,
      flatShading: true,
    })
    this.protectedGeometries.add(cloudGeo)
    this.protectedMaterials.add(cloudMat)

    for (let i = 0; i < 12; i++) {
      const cluster = new THREE.Group()
      const puffs = 3 + (i % 3)
      for (let p = 0; p < puffs; p++) {
        const m = new THREE.Mesh(cloudGeo, cloudMat)
        m.position.set((p - 1) * 1.6, (p % 2) * 0.45, ((p * 7) % 3 - 1) * 0.7)
        const s = 0.8 + ((i + p) % 3) * 0.35
        m.scale.set(s * 1.35, s * 0.65, s)
        cluster.add(m)
      }
      const x = -85 + ((i * 29) % 170)
      const z = -75 + ((i * 41) % 150)
      const baseY = 21 + (i % 4) * 2.2
      cluster.position.set(x, baseY, z)
      this.cloudGroup.add(cluster)
      this.cloudItems.push({
        mesh: cluster,
        speed: 0.55 + (i % 4) * 0.22,
        baseY,
        phase: i * 0.9,
      })
    }
  }

  public setReducedMotion(reduced: boolean) {
    this.reducedMotion = reduced
    this.gameFeel.setReducedMotion(reduced)
  }

  public setCatalog(items: CatalogItem[]) {
    this.catalogMap.clear()
    for (const item of items) this.catalogMap.set(item.modelId, item)
  }

  /** Convenience single-chunk wrapper preserved for compatibility. */
  public setTerrain(chunk: TerrainChunk) {
    this.setChunks([chunk], chunk.cx, chunk.cz, Array.from(this.unlockedDistricts))
  }

  /**
   * Batched InstancedMesh terrain rendering for the active 3x3 chunk window (<= 6 draw calls total)
   * plus a single-draw-call 2D silhouette skirt for outer-ring chunks to prevent world edge voids.
   */
  public setChunks(chunks: TerrainChunk[], focusCx: number, focusCz: number, unlockedDistricts: string[]) {
    this.focusCx = focusCx
    this.focusCz = focusCz
    this.unlockedDistricts = new Set(unlockedDistricts)
    this.terrainMap.clear()

    for (const chunk of chunks) {
      for (const cell of chunk.cells) {
        this.terrainMap.set(`${cell.x},${cell.z}`, cell)
      }
    }

    this.clearGroup(this.terrainGroup)
    const refs = buildSculptedTerrainGroup(chunks, this.terrainMap, this.terrainGroup)
    this.forestCrowns = refs.forestCrowns
    this.shoreFoam = refs.shoreFoam

    this.rebuildOuterRingSkirt(focusCx, focusCz)
    this.syncAirTransitHubs()
  }

  private rebuildOuterRingSkirt(focusCx: number, focusCz: number) {
    this.clearGroup(this.outerSkirtGroup)
    const chunkSpan = CHUNK_SIZE * TILE_UNIT

    // 1. Vast continuous green mainland horizon extending North, West, and East (strictly inland behind the
    // northernmost curve of the southern coastline at z ≈ -8 world units) so it never covers the open sea.
    const coastWorldZ = -8
    const mainlandDepth = 420
    const mainlandWidth = 860
    const mainlandGeo = new THREE.PlaneGeometry(mainlandWidth, mainlandDepth)
    mainlandGeo.rotateX(-Math.PI / 2)
    const mainlandMat = new THREE.MeshStandardMaterial({
      color: 0x94d381,
      roughness: 0.9,
      metalness: 0.01,
    })
    const mainlandMesh = new THREE.Mesh(mainlandGeo, mainlandMat)
    mainlandMesh.position.set(0, -0.06, coastWorldZ - mainlandDepth / 2)
    mainlandMesh.receiveShadow = true
    mainlandMesh.name = 'mainland-green-horizon'
    this.outerSkirtGroup.add(mainlandMesh)

    // 2. Soft distant mountain silhouettes along the far northern outer chunks (cz <= 1).
    const outer = getOuterRingCoords(focusCx, focusCz).filter((coord) => getDistrictBiome(coord.cx, coord.cz) === 'mountain')
    if (outer.length > 0) {
      const mGeo = new THREE.ConeGeometry(chunkSpan * 0.52, 5.2, 6)
      const mMat = new THREE.MeshStandardMaterial({ color: 0x7cb56e, roughness: 0.9, flatShading: true })
      const mInst = new THREE.InstancedMesh(mGeo, mMat, outer.length)
      mInst.name = 'outer-northern-mountains'
      const dummy = new THREE.Object3D()
      outer.forEach((coord, idx) => {
        const center = chunkWorldCenter(coord.cx, coord.cz)
        dummy.position.set(center.x, 2.2, center.z)
        dummy.rotation.set(0, (coord.cx * 0.7) % Math.PI, 0)
        dummy.scale.set(1.15, 0.9 + (coord.cx % 3) * 0.25, 1.15)
        dummy.updateMatrix()
        mInst.setMatrixAt(idx, dummy.matrix)
      })
      mInst.instanceMatrix.needsUpdate = true
      this.outerSkirtGroup.add(mInst)
    }
  }

  /** Batched InstancedMesh road rendering with 4-neighbor autotile lane markings and bridge rails. */
  public setRoads(roads: RoadCell[]) {
    this.clearGroup(this.roadGroup)
    this.roads = roads
    this.roadTileSet = new Set(roads.map((r) => `${r.x},${r.z}`))
    if (!roads.length) {
      this.repositionPropPlacements()
      this.livingWorld.syncWorld(this.roads, this.placements)
      return
    }

    const autoTiles = computeRoadAutoTiles(roads)
    const buckets = new Map<RoadKind, typeof autoTiles>()
    for (const tile of autoTiles) {
      const list = buckets.get(tile.kind) || []
      list.push(tile)
      buckets.set(tile.kind, list)
    }

    const dummy = new THREE.Object3D()
    for (const [kind, list] of buckets.entries()) {
      const deckHeight = kind === 'bridge' ? 0.14 : 0.08
      const geo = new THREE.BoxGeometry(TILE_UNIT - 0.04, deckHeight, TILE_UNIT - 0.04)
      const mat = new THREE.MeshStandardMaterial({ color: ROAD_COLORS[kind], roughness: 0.85, metalness: 0.04 })
      const inst = new THREE.InstancedMesh(geo, mat, list.length)
      inst.receiveShadow = true
      inst.name = `road-${kind}`

      list.forEach((tile, idx) => {
        const pos = tileToWorldCenterGlobal(tile.x, tile.z)
        const cell = this.terrainMap.get(`${tile.x},${tile.z}`)
        const elev = kind === 'bridge' ? 0.1 : (cell?.elevation ?? 0) + 0.04
        dummy.position.set(pos.x, elev, pos.z)
        dummy.rotation.set(0, -(tile.rot * Math.PI) / 2, 0)
        dummy.scale.set(1, 1, 1)
        dummy.updateMatrix()
        inst.setMatrixAt(idx, dummy.matrix)
      })
      inst.instanceMatrix.needsUpdate = true
      this.roadGroup.add(inst)
    }

    // Batched directional lane markings oriented by 4-neighbor connectivity (1 draw call).
    const markMatrices: THREE.Matrix4[] = []
    const halfArm = TILE_UNIT * 0.25
    const armLen = TILE_UNIT * 0.42
    for (const tile of autoTiles) {
      if (tile.kind !== 'asphalt') continue
      const pos = tileToWorldCenterGlobal(tile.x, tile.z)
      const cell = this.terrainMap.get(`${tile.x},${tile.z}`)
      const markY = (cell?.elevation ?? 0) + 0.095

      const pushArm = (dx: number, dz: number, sx: number, sz: number) => {
        dummy.position.set(pos.x + dx, markY, pos.z + dz)
        dummy.rotation.set(0, 0, 0)
        dummy.scale.set(sx, 1, sz)
        dummy.updateMatrix()
        markMatrices.push(dummy.matrix.clone())
      }

      if (tile.mask === 0) {
        pushArm(0, 0, 0.26, 0.26)
      } else {
        if (tile.mask & ROAD_MASK_N) pushArm(0, -halfArm, 0.12, armLen)
        if (tile.mask & ROAD_MASK_S) pushArm(0, halfArm, 0.12, armLen)
        if (tile.mask & ROAD_MASK_E) pushArm(halfArm, 0, armLen, 0.12)
        if (tile.mask & ROAD_MASK_W) pushArm(-halfArm, 0, armLen, 0.12)
      }
    }

    if (markMatrices.length > 0) {
      const markGeo = new THREE.BoxGeometry(1, 0.015, 1)
      const markMat = new THREE.MeshBasicMaterial({ color: 0xd9e1ec })
      const markInst = new THREE.InstancedMesh(markGeo, markMat, markMatrices.length)
      markInst.name = 'road-autotile-markings'
      markMatrices.forEach((m, i) => markInst.setMatrixAt(i, m))
      markInst.instanceMatrix.needsUpdate = true
      this.roadGroup.add(markInst)
    }

    // Batched bridge side-rails oriented along the bridge axis (1 draw call).
    const bridges = buckets.get('bridge') || []
    if (bridges.length > 0) {
      const railGeo = new THREE.BoxGeometry(0.12, 0.22, TILE_UNIT - 0.08)
      const railMat = new THREE.MeshStandardMaterial({ color: 0xb09a7e, roughness: 0.78 })
      const railInst = new THREE.InstancedMesh(railGeo, railMat, bridges.length * 2)
      railInst.name = 'road-bridge-rails'
      let idx = 0
      for (const b of bridges) {
        const pos = tileToWorldCenterGlobal(b.x, b.z)
        const horizontal = b.rot % 2 === 1
        const offset = TILE_UNIT * 0.44
        for (const side of [-1, 1]) {
          dummy.position.set(
            pos.x + (horizontal ? 0 : side * offset),
            0.24,
            pos.z + (horizontal ? side * offset : 0),
          )
          dummy.rotation.set(0, horizontal ? Math.PI / 2 : 0, 0)
          dummy.scale.set(1, 1, 1)
          dummy.updateMatrix()
          railInst.setMatrixAt(idx++, dummy.matrix)
        }
      }
      railInst.instanceMatrix.needsUpdate = true
      this.roadGroup.add(railInst)
    }

    this.roads = roads
    this.repositionPropPlacements()
    this.livingWorld.syncWorld(this.roads, this.placements)
  }

  private repositionPropPlacements() {
    for (const b of this.placements) {
      if (!isPropModel(b.modelId)) continue
      const entry = this.buildingNodes.get(b.id)
      if (entry) this.positionBuildingGroup(entry.group, b)
    }
  }

  public setPlacements(placements: BuildingInstance[]) {
    this.placements = placements
    const nextIds = new Set(placements.map((p) => p.id))
    this.tileToBuildingId.clear()
    this.propSlotToBuildingId.clear()

    for (const [id, entry] of this.buildingNodes.entries()) {
      if (!nextIds.has(id)) {
        this.gameFeel.cancelBuildingEffect(id)
        this.buildingGroup.remove(entry.group)
        this.modelLoader.disposeInstance(entry.group, this.protectedGeometries, this.protectedMaterials)
        this.buildingNodes.delete(id)
      }
    }

    for (const b of placements) {
      const prop = isPropModel(b.modelId)
      if (prop) {
        this.propSlotToBuildingId.set(`${b.x},${b.z},${b.slot ?? 0}`, b.id)
      } else {
        const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
        for (let dz = 0; dz < h; dz++) {
          for (let dx = 0; dx < w; dx++) {
            this.tileToBuildingId.set(`${b.x + dx},${b.z + dz}`, b.id)
          }
        }
      }
      const item = this.catalogMap.get(b.modelId)
      const isProd = Boolean(item?.prod)
      const effectiveTier = b.tier || 1
      const renderModelId = resolveEvolutionModelId(b.modelId, effectiveTier)
      const existing = this.buildingNodes.get(b.id)
      const needsModelSwap =
        !existing
        || existing.modelId !== b.modelId
        || existing.renderModelId !== renderModelId
        || (b.modelId === COMPUTE_CENTER_MODEL_ID && existing.tier !== effectiveTier)

      if (needsModelSwap) {
        const isNewPlacement = this.placementsInitialized && !existing
        const isTierUpgrade = this.placementsInitialized && Boolean(existing) && effectiveTier > existing.tier
        if (existing) {
          this.gameFeel.cancelBuildingEffect(b.id)
          this.buildingGroup.remove(existing.group)
          this.modelLoader.disposeInstance(existing.group, this.protectedGeometries, this.protectedMaterials)
        }
        const group = this.createBuildingGroup(b, renderModelId, item, isProd)
        this.buildingGroup.add(group)
        this.buildingNodes.set(b.id, { group, isProd, modelId: b.modelId, renderModelId, tier: effectiveTier })
        if (isNewPlacement) {
          this.gameFeel.triggerPlacementPop(b.id, group, prop ? 0.45 : Math.max(b.w, b.h) * TILE_UNIT)
        } else if (isTierUpgrade) {
          this.gameFeel.triggerUpgradePulse(b.id, group, prop ? 0.45 : Math.max(b.w, b.h) * TILE_UNIT)
        }
        void this.tryUpgradeWithGlb(b, renderModelId, group, item, isProd)
      } else {
        const upgraded = this.placementsInitialized && effectiveTier > existing.tier
        const tierChanged = existing.tier !== effectiveTier
        existing.tier = effectiveTier
        this.positionBuildingGroup(existing.group, b)
        if (tierChanged && b.modelId === COMMS_TOWER_MODEL_ID) {
          this.syncCommsTierBeacon(existing.group, b.modelId, effectiveTier, b.id)
        }
        if (upgraded) {
          this.gameFeel.triggerUpgradePulse(b.id, existing.group, prop ? 0.45 : Math.max(b.w, b.h) * TILE_UNIT)
        }
      }
    }
    this.placementsInitialized = true

    this.applyHighlightProduction()
    this.updateSelectionVisual()
    this.updateHoverVisual()
    this.livingWorld.syncWorld(this.roads, this.placements)
    this.syncAirTransitHubs()
    this.shadowDirty = true
  }

  public setSelectedBuilding(buildingId: string | null) {
    this.selectedBuildingId = buildingId
    this.updateSelectionVisual()
    this.updateHoverVisual()
  }

  public setPickBuildings(enabled: boolean) {
    this.pickBuildings = enabled
    if (!enabled) {
      this.hoveredBuildingId = null
      this.hoverBox.visible = false
    }
  }

  public setHighlightProduction(enabled: boolean) {
    if (this.highlightProduction === enabled) return
    this.highlightProduction = enabled
    this.applyHighlightProduction()
  }

  public setGhostPreview(spec: GhostPreviewSpec | null) {
    if (!spec) {
      this.ghostMesh.visible = false
      return
    }
    const start = tileToWorldCenterGlobal(spec.x, spec.z)
    const cell = this.terrainMap.get(`${spec.x},${spec.z}`)
    const elev = cell ? Math.max(0, cell.elevation) : 0

    if (spec.isProp) {
      const { dx, dz } = getPropSlotOffset(spec.slot ?? 0)
      const onRoad = this.roadTileSet.has(`${spec.x},${spec.z}`)
      const pad = 0.36 * TILE_UNIT
      this.ghostMesh.visible = true
      this.ghostMesh.material = spec.valid ? this.ghostValidMat : this.ghostInvalidMat
      this.ghostMesh.scale.set(pad, 0.5, pad)
      this.ghostMesh.position.set(start.x + dx * TILE_UNIT, elev + (onRoad ? 0.14 : 0.08), start.z + dz * TILE_UNIT)
      return
    }

    const { w, h } = rotatedFootprint(spec.w, spec.h, spec.rot)
    const cx = start.x + ((w - 1) * TILE_UNIT) / 2
    const cz = start.z + ((h - 1) * TILE_UNIT) / 2

    this.ghostMesh.visible = true
    this.ghostMesh.material = spec.valid ? this.ghostValidMat : this.ghostInvalidMat
    this.ghostMesh.scale.set(w * TILE_UNIT - 0.12, 1, h * TILE_UNIT - 0.12)
    this.ghostMesh.position.set(cx, elev + 0.16, cz)
  }

  /** Smoothly glides the camera to world coordinates (x, z) with optional distance. */
  public flyTo(x: number, z: number, distance?: number) {
    this.gameFeel.flyTo(x, z, distance)
    if (this.reducedMotion) {
      this.controls.update()
      this.clampTarget()
    }
  }

  /** Smoothly glides the camera to the center of district (cx, cz). */
  public flyToDistrict(cx: number, cz: number) {
    const center = chunkWorldCenter(cx, cz)
    this.gameFeel.flyTo(center.x, center.z, undefined, { minDistance: 22, maxDistance: 48 })
    if (this.reducedMotion) {
      this.controls.update()
      this.clampTarget()
    }
  }

  /** Smoothly glides the camera to a specific tile coordinate. */
  public flyToTile(gx: number, gz: number) {
    const pos = tileToWorldCenterGlobal(gx, gz)
    this.gameFeel.flyTo(pos.x, pos.z)
    if (this.reducedMotion) {
      this.controls.update()
      this.clampTarget()
    }
  }

  /** Smoothly engages aerial sightseeing follow-cam on a citizen. */
  public startFollowCitizen(citizenId: string): boolean {
    return this.gameFeel.followEntity(citizenId, () => {
      const sel = this.livingWorld.getCitizenById(citizenId)
      return sel ? sel.worldPos : null
    })
  }

  /** Smoothly releases follow-cam back to free orbit without jarring camera jumps. */
  public stopFollow() {
    this.gameFeel.stopFollow()
  }

  public getFollowedCitizenId(): string | null {
    return this.gameFeel.getFollowedEntityId()
  }

  public getViewportBounds(): CameraViewportBounds {
    const t = this.controls.target
    const dist = this.camera.position.distanceTo(t)
    const focusTile = worldToTileGlobal(t.x, t.z) ?? { gx: STARTER_CHUNK_X * CHUNK_SIZE + 8, gz: STARTER_CHUNK_Z * CHUNK_SIZE + 8 }
    const focusChunk = worldToChunkCoord(t.x, t.z)
    const halfSpanTiles = THREE.MathUtils.clamp((dist * 0.65) / TILE_UNIT, 4, 40)
    const aspect = Math.max(0.5, this.camera.aspect || 1.5)
    const halfX = halfSpanTiles * Math.min(aspect, 2.2)
    const halfZ = halfSpanTiles
    return {
      minTileX: Math.max(0, focusTile.gx - halfX),
      maxTileX: Math.min(WORLD_SIZE, focusTile.gx + halfX),
      minTileZ: Math.max(0, focusTile.gz - halfZ),
      maxTileZ: Math.min(WORLD_SIZE, focusTile.gz + halfZ),
      focusTileX: focusTile.gx,
      focusTileZ: focusTile.gz,
      focusCx: focusChunk.cx,
      focusCz: focusChunk.cz,
      distance: dist,
      zoomTier: dist >= DISTRICT_ZOOM_THRESHOLD ? 'district' : 'street',
    }
  }

  public getBuildingWorldAnchor(buildingId: string): { x: number; y: number; z: number } | null {
    const entry = this.buildingNodes.get(buildingId)
    if (!entry) return null
    const p = entry.group.position
    return { x: p.x, y: p.y + 2.6, z: p.z }
  }

  public projectWorldToScreen(x: number, y: number, z: number): { x: number; y: number; visible: boolean } {
    const v = new THREE.Vector3(x, y, z)
    v.project(this.camera)
    const rect = this.renderer.domElement.getBoundingClientRect()
    const visible = v.z >= -1 && v.z <= 1
    return {
      x: (v.x * 0.5 + 0.5) * rect.width,
      y: (-v.y * 0.5 + 0.5) * rect.height,
      visible,
    }
  }

  public getCameraSnapshot(): CameraSnapshot {
    const p = this.camera.position
    const t = this.controls.target
    return {
      pos: [Number(p.x.toFixed(2)), Number(p.y.toFixed(2)), Number(p.z.toFixed(2))],
      target: [Number(t.x.toFixed(2)), Number(t.y.toFixed(2)), Number(t.z.toFixed(2))],
    }
  }

  public getRenderStats(): TownRenderStats {
    return {
      drawCalls: this.renderer.info.render.calls,
      triangles: this.renderer.info.render.triangles,
      geometries: this.renderer.info.memory.geometries,
      textures: this.renderer.info.memory.textures,
    }
  }

  public getMemoryStats(): TownRenderStats {
    return this.getRenderStats()
  }

  public dispose() {
    if (this.disposed) return
    this.disposed = true
    this.stopLoop()

    const dom = this.renderer.domElement
    dom.removeEventListener('pointerdown', this.boundPointerDown)
    dom.removeEventListener('pointerup', this.boundPointerUp)
    dom.removeEventListener('pointermove', this.boundPointerMove)
    dom.removeEventListener('wheel', this.boundWheel)
    dom.removeEventListener('webglcontextlost', this.boundContextLost)
    dom.removeEventListener('webglcontextrestored', this.boundContextRestored)
    document.removeEventListener('visibilitychange', this.boundVisibilityChange)
    this.resizeObserver?.disconnect()
    this.resizeObserver = null

    this.clearGroup(this.outerSkirtGroup)
    this.clearGroup(this.terrainGroup)
    this.clearGroup(this.roadGroup)
    this.clearGroup(this.buildingGroup)
    this.clearGroup(this.overlayGroup)
    this.clearGroup(this.cloudGroup)
    this.livingWorld.dispose()
    this.airTransit.dispose()
    this.gameFeel.dispose()
    this.cloudItems = []
    this.forestCrowns = []
    this.shoreFoam = null
    this.buildingNodes.clear()
    this.tileToBuildingId.clear()
    this.propSlotToBuildingId.clear()
    this.roadTileSet.clear()

    this.atmosphere.dispose()
    this.modelLoader.dispose()

    const disposedTexs = new Set<THREE.Texture>()
    for (const geo of this.protectedGeometries) geo.dispose()
    for (const mat of this.protectedMaterials) {
      disposeMaterialTextures(mat, disposedTexs)
      mat.dispose()
    }
    this.protectedGeometries.clear()
    this.protectedMaterials.clear()

    this.controls.dispose()
    this.renderer.dispose()
    if (dom.parentElement === this.container) {
      this.container.removeChild(dom)
    }
  }

  private syncCommsTierBeacon(group: THREE.Group, modelId: string, tier: number, buildingId: string) {
    const existingBeacon = group.getObjectByName('comms-tier-beacon')
    if (existingBeacon) {
      group.remove(existingBeacon)
    }
    if (modelId !== COMMS_TOWER_MODEL_ID || tier < 2) return

    const beacon = new THREE.Group()
    beacon.name = 'comms-tier-beacon'
    beacon.userData.buildingId = buildingId

    const lowerRing = new THREE.Mesh(this.commsTier2RingGeo, this.commsTier2Mat)
    lowerRing.position.y = 2.05
    lowerRing.castShadow = false
    lowerRing.receiveShadow = false
    lowerRing.userData.buildingId = buildingId
    this.originalMaterials.set(lowerRing, this.commsTier2Mat)
    beacon.add(lowerRing)

    if (tier >= 3) {
      const upperHalo = new THREE.Mesh(this.commsTier3RingGeo, this.commsTier3Mat)
      upperHalo.position.y = 2.38
      upperHalo.rotation.z = 0.24
      upperHalo.castShadow = false
      upperHalo.receiveShadow = false
      upperHalo.userData.buildingId = buildingId
      this.originalMaterials.set(upperHalo, this.commsTier3Mat)
      beacon.add(upperHalo)

      const crownOrb = new THREE.Mesh(this.commsTipOrbGeo, this.commsTier3Mat)
      crownOrb.position.y = 2.66
      crownOrb.castShadow = false
      crownOrb.receiveShadow = false
      crownOrb.userData.buildingId = buildingId
      this.originalMaterials.set(crownOrb, this.commsTier3Mat)
      beacon.add(crownOrb)
    } else {
      const crownOrb = new THREE.Mesh(this.commsTipOrbGeo, this.commsTier2Mat)
      crownOrb.position.y = 2.42
      crownOrb.castShadow = false
      crownOrb.receiveShadow = false
      crownOrb.userData.buildingId = buildingId
      this.originalMaterials.set(crownOrb, this.commsTier2Mat)
      beacon.add(crownOrb)
    }

    group.add(beacon)
  }

  private createBuildingGroup(
    b: BuildingInstance,
    renderModelId: string,
    item: CatalogItem | undefined,
    isProd: boolean,
  ): THREE.Group {
    const group = new THREE.Group()
    group.userData.buildingId = b.id
    group.userData.isProd = isProd

    if (isProceduralBuildingModel(renderModelId)) {
      const procedural = this.modelLoader.instantiateProcedural(
        renderModelId,
        b.id,
        this.originalMaterials,
        b.tier || 1,
      )
      if (procedural) {
        group.add(procedural)
        this.applySkyportNightLightingToGroup(group)
        if (isProd) {
          const ring = new THREE.Mesh(this.prodRingGeo, this.prodRingMat)
          ring.position.y = 0.06
          ring.scale.setScalar(Math.max(b.w, b.h))
          ring.visible = this.highlightProduction
          ring.name = 'prod-ring'
          group.add(ring)
        }
        this.positionBuildingGroup(group, b)
        return group
      }
    }

    const color = CATEGORY_COLORS[item?.category || ''] ?? 0x7d8590
    const isProp = isPropModel(b.modelId)
    const height = isProp
      ? 0.34
      : isProd
        ? 2.4
        : item?.water
          ? 0.55
          : item && item.w * item.h >= 4
            ? 2.0
            : 1.15 + Math.min(0.8, (b.tier - 1) * 0.35)
    const placeholder = this.modelLoader.createPlaceholderBuilding(
      isProp ? 0.26 : b.w * TILE_UNIT * 0.78,
      height,
      isProp ? 0.26 : b.h * TILE_UNIT * 0.78,
      color,
      b.id,
      this.originalMaterials,
    )
    group.add(placeholder)

    if (isProd) {
      const ring = new THREE.Mesh(this.prodRingGeo, this.prodRingMat)
      ring.position.y = 0.06
      ring.scale.setScalar(Math.max(b.w, b.h))
      ring.visible = this.highlightProduction
      ring.name = 'prod-ring'
      group.add(ring)
    }

    this.syncCommsTierBeacon(group, b.modelId, b.tier || 1, b.id)
    this.positionBuildingGroup(group, b)
    return group
  }

  private positionBuildingGroup(group: THREE.Group, b: BuildingInstance) {
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const cell = this.terrainMap.get(`${b.x},${b.z}`)
    const elev = cell ? (cell.terrain === 'water' ? -0.46 : cell.elevation) : 0
    if (isPropModel(b.modelId)) {
      const { dx, dz } = getPropSlotOffset(b.slot ?? 0)
      const onRoad = this.roadTileSet.has(`${b.x},${b.z}`)
      group.position.set(start.x + dx * TILE_UNIT, elev + (onRoad ? 0.08 : 0), start.z + dz * TILE_UNIT)
      group.rotation.y = -(b.rot * Math.PI) / 2
      return
    }
    const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
    const cx = start.x + ((w - 1) * TILE_UNIT) / 2
    const cz = start.z + ((h - 1) * TILE_UNIT) / 2
    group.position.set(cx, elev, cz)
    group.rotation.y = -(b.rot * Math.PI) / 2
  }

  private async tryUpgradeWithGlb(
    b: BuildingInstance,
    renderModelId: string,
    group: THREE.Group,
    item: CatalogItem | undefined,
    isProd: boolean,
  ) {
    if (isProceduralBuildingModel(renderModelId)) return
    const proto = await this.modelLoader.loadGlbPrototype(renderModelId)
    if (!proto || this.disposed) return
    const current = this.buildingNodes.get(b.id)
    if (!current || current.group !== group) return

    const toRemove = group.children.filter((c) => c.name !== 'prod-ring' && c.name !== 'comms-tier-beacon')
    for (const child of toRemove) {
      group.remove(child)
      this.modelLoader.disposeInstance(child, this.protectedGeometries, this.protectedMaterials)
    }

    const footprintSpan = Math.max(b.w, b.h) * TILE_UNIT
    const clone = instantiateSharedPrototype(proto, footprintSpan, b.id, this.originalMaterials)
    group.add(clone)

    if (isProd && !group.getObjectByName('prod-ring')) {
      const ring = new THREE.Mesh(this.prodRingGeo, this.prodRingMat)
      ring.position.y = 0.06
      ring.scale.setScalar(Math.max(item?.w || b.w, item?.h || b.h))
      ring.visible = this.highlightProduction
      ring.name = 'prod-ring'
      group.add(ring)
    }
    group.userData.glbLoaded = true
    this.applyHighlightProduction()
    this.syncAirTransitHubs()
  }

  private syncAirTransitHubs() {
    this.airTransit.syncHubs(
      this.placements,
      (gx, gz) => {
        const cell = this.terrainMap.get(`${gx},${gz}`)
        return cell ? (cell.terrain === 'water' ? -0.46 : cell.elevation) : 0
      },
      (buildingId) => {
        const entry = this.buildingNodes.get(buildingId)
        if (!entry || !entry.group.userData.glbLoaded) return null
        entry.group.updateMatrixWorld(true)
        const box = new THREE.Box3().setFromObject(entry.group)
        return Number.isFinite(box.max.y) ? box.max.y : null
      },
    )
  }

  private syncSkyportNightLighting() {
    for (const entry of this.buildingNodes.values()) {
      if (isProceduralBuildingModel(entry.modelId)) {
        this.applySkyportNightLightingToGroup(entry.group)
      }
    }
  }

  private applySkyportNightLightingToGroup(group: THREE.Group) {
    const g = this.atmosphere.nightGlow
    const warmIntensity = THREE.MathUtils.lerp(0.42, 1.25, g)
    const padIntensity = THREE.MathUtils.lerp(0.82, 1.25, g)
    const beaconIntensity = THREE.MathUtils.lerp(0.72, 1.35, g)
    const rackIntensity = THREE.MathUtils.lerp(0.78, 1.65, g)
    const coolingIntensity = THREE.MathUtils.lerp(0.68, 1.5, g)
    const antennaIntensity = THREE.MathUtils.lerp(0.7, 1.45, g)

    group.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (!mesh.isMesh) return
      const orig = this.originalMaterials.get(mesh)
      const mat = (Array.isArray(orig) ? orig[0] : orig) ?? (Array.isArray(mesh.material) ? mesh.material[0] : mesh.material)
      if (!(mat instanceof THREE.MeshStandardMaterial)) return
      if (mesh.userData.skyportNightGlow === 'warm') {
        mat.emissiveIntensity = warmIntensity
      } else if (mesh.userData.skyportPadRing) {
        mat.emissiveIntensity = padIntensity
      } else if (mesh.userData.skyportBeacon) {
        mat.emissiveIntensity = beaconIntensity
      } else if (mesh.userData.computeNightGlow === 'rack') {
        mat.emissiveIntensity = rackIntensity
      } else if (mesh.userData.computeNightGlow === 'cooling') {
        mat.emissiveIntensity = coolingIntensity
      } else if (mesh.userData.computeNightGlow === 'antenna') {
        mat.emissiveIntensity = antennaIntensity
      }
    })
  }

  /** Swaps non-production meshes to a dedicated translucent material without mutating shared original materials. */
  private applyHighlightProduction() {
    for (const entry of this.buildingNodes.values()) {
      const ring = entry.group.getObjectByName('prod-ring')
      if (ring) ring.visible = this.highlightProduction && entry.isProd

      entry.group.traverse((obj) => {
        const mesh = obj as THREE.Mesh
        if (!mesh.isMesh || mesh.name === 'prod-ring') return
        const orig = this.originalMaterials.get(mesh)
        if (!orig) return
        if (this.highlightProduction && !entry.isProd) {
          mesh.material = this.dimmedMaterial
        } else {
          mesh.material = orig
        }
      })
    }
  }

  private updateSelectionVisual() {
    if (this.selectionBox) {
      this.overlayGroup.remove(this.selectionBox)
      this.selectionBox = null
    }
    if (!this.selectedBuildingId) return
    const b = this.placements.find((p) => p.id === this.selectedBuildingId)
    if (!b) return
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const cell = this.terrainMap.get(`${b.x},${b.z}`)
    const elev = cell ? cell.elevation : 0
    const box = new THREE.LineSegments(this.selectionGeo, this.selectionMat)
    if (isPropModel(b.modelId)) {
      const { dx, dz } = getPropSlotOffset(b.slot ?? 0)
      const onRoad = this.roadTileSet.has(`${b.x},${b.z}`)
      const pad = 0.36 * TILE_UNIT
      box.scale.set(pad, 0.9, pad)
      box.position.set(start.x + dx * TILE_UNIT, elev + (onRoad ? 0.53 : 0.45), start.z + dz * TILE_UNIT)
    } else {
      const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
      const cx = start.x + ((w - 1) * TILE_UNIT) / 2
      const cz = start.z + ((h - 1) * TILE_UNIT) / 2
      box.scale.set(w * TILE_UNIT, 2.6, h * TILE_UNIT)
      box.position.set(cx, elev + 1.3, cz)
    }
    this.selectionBox = box
    this.overlayGroup.add(box)
  }

  private updateHoverVisual() {
    if (!this.pickBuildings || !this.hoveredBuildingId || this.hoveredBuildingId === this.selectedBuildingId) {
      this.hoverBox.visible = false
      return
    }
    const b = this.placements.find((p) => p.id === this.hoveredBuildingId)
    if (!b) {
      this.hoverBox.visible = false
      return
    }
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const cell = this.terrainMap.get(`${b.x},${b.z}`)
    const elev = cell ? cell.elevation : 0
    if (isPropModel(b.modelId)) {
      const { dx, dz } = getPropSlotOffset(b.slot ?? 0)
      const onRoad = this.roadTileSet.has(`${b.x},${b.z}`)
      const pad = 0.36 * TILE_UNIT
      this.hoverBox.scale.set(pad, 0.85, pad)
      this.hoverBox.position.set(start.x + dx * TILE_UNIT, elev + (onRoad ? 0.505 : 0.425), start.z + dz * TILE_UNIT)
    } else {
      const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
      const cx = start.x + ((w - 1) * TILE_UNIT) / 2
      const cz = start.z + ((h - 1) * TILE_UNIT) / 2
      this.hoverBox.scale.set(w * TILE_UNIT * 1.02, 2.5, h * TILE_UNIT * 1.02)
      this.hoverBox.position.set(cx, elev + 1.25, cz)
    }
    this.hoverBox.visible = true
  }

  private updatePointer(e: PointerEvent) {
    const rect = this.renderer.domElement.getBoundingClientRect()
    this.pointer.x = ((e.clientX - rect.left) / Math.max(1, rect.width)) * 2 - 1
    this.pointer.y = -((e.clientY - rect.top) / Math.max(1, rect.height)) * 2 + 1
  }

  private handlePointerMove(e: PointerEvent) {
    this.updatePointer(e)
    this.raycaster.setFromCamera(this.pointer, this.camera)
    const hits = this.raycaster.intersectObject(this.groundPickPlane, false)
    if (!hits.length) {
      this.hoveredBuildingId = null
      this.hoverBox.visible = false
      this.callbacks.onHoverTile(null, null)
      return
    }
    const hit = worldToTileAndSlot(hits[0].point.x, hits[0].point.z)
    if (hit) {
      const nextHovered = this.pickBuildings
        ? (this.propSlotToBuildingId.get(`${hit.gx},${hit.gz},${hit.slot}`)
          ?? this.tileToBuildingId.get(`${hit.gx},${hit.gz}`)
          ?? null)
        : null
      if (nextHovered !== this.hoveredBuildingId) {
        this.hoveredBuildingId = nextHovered
        this.updateHoverVisual()
      }
      this.callbacks.onHoverTile(hit.gx, hit.gz, hit.slot)
    } else {
      this.hoveredBuildingId = null
      this.hoverBox.visible = false
      this.callbacks.onHoverTile(null, null)
    }
  }

  /** Bidirectional raycast: pick visible citizens or buildings in inspect mode, otherwise ground tile. */
  private handleClick(e: PointerEvent) {
    this.updatePointer(e)
    this.raycaster.setFromCamera(this.pointer, this.camera)

    if (this.pickBuildings) {
      const citizenHit = this.livingWorld.pickCitizenHitAtRay(this.raycaster.ray)
      const buildingHits = this.raycaster.intersectObjects(this.buildingGroup.children, true)
      if (citizenHit && (!buildingHits.length || citizenHit.distance <= buildingHits[0].distance + 1.0)) {
        this.callbacks.onSelectBuilding(null)
        this.callbacks.onSelectCitizen?.(citizenHit.selection)
        return
      }
      if (buildingHits.length > 0) {
        let node: THREE.Object3D | null = buildingHits[0].object
        while (node && !node.userData.buildingId) node = node.parent
        if (node?.userData.buildingId) {
          this.callbacks.onSelectCitizen?.(null)
          this.callbacks.onSelectBuilding(String(node.userData.buildingId))
          return
        }
      }
    }

    const groundHits = this.raycaster.intersectObject(this.groundPickPlane, false)
    if (groundHits.length > 0) {
      const hit = worldToTileAndSlot(groundHits[0].point.x, groundHits[0].point.z)
      if (hit) {
        this.callbacks.onSelectCitizen?.(null)
        this.callbacks.onClickTile(hit.gx, hit.gz, hit.slot)
        return
      }
    }
    this.callbacks.onSelectCitizen?.(null)
    this.callbacks.onSelectBuilding(null)
  }

  private handleResize() {
    if (this.disposed) return
    const width = Math.max(1, this.container.clientWidth)
    const height = Math.max(1, this.container.clientHeight)
    this.camera.aspect = width / height
    this.camera.updateProjectionMatrix()
    this.renderer.setSize(width, height, false)
  }

  private clampTarget() {
    const bounds = getWorldBounds()
    this.controls.target.x = THREE.MathUtils.clamp(this.controls.target.x, bounds.minX, bounds.maxX)
    this.controls.target.z = THREE.MathUtils.clamp(this.controls.target.z, bounds.minZ, bounds.maxZ)
    this.controls.target.y = THREE.MathUtils.clamp(this.controls.target.y, -1, 4)

    // Keep directional light shadow box (±38 world units) and sky dome anchored to controls.target.
    this.atmosphere.skyMesh.position.set(this.controls.target.x, 0, this.controls.target.z)
    this.atmosphere.sunLight.target.position.copy(this.controls.target)
    const sunDir = this.atmosphere.skyUniforms.uSunDir.value
    this.atmosphere.sunLight.position.set(
      this.controls.target.x + sunDir.x * 52,
      Math.max(18, sunDir.y * 58),
      this.controls.target.z + sunDir.z * 52,
    )
  }

  private syncCameraTelemetry() {
    const vp = this.getViewportBounds()
    const focusKey = `${vp.focusCx}_${vp.focusCz}_${vp.zoomTier}`
    if (focusKey !== this.lastReportedFocus || vp.zoomTier !== this.lastZoomTier) {
      this.lastReportedFocus = focusKey
      this.lastZoomTier = vp.zoomTier
      this.callbacks.onCameraChange?.(vp)
    }
  }

  private stepAmbientAnimation(nowMs: number, dtSec: number) {
    if (this.reducedMotion) return
    const t = (nowMs - this.animStartMs) * 0.001
    this.atmosphere.stepOceanShimmer(t)

    // 1. Rhythmic shoreline surf foam pulsing gently along golden beaches.
    if (this.shoreFoam) {
      const pulse = Math.sin(t * 1.65)
      this.shoreFoam.position.y = pulse * 0.025
      const mat = this.shoreFoam.material as THREE.MeshBasicMaterial
      mat.opacity = 0.42 + (pulse * 0.5 + 0.5) * 0.28
    }

    // 2. Soft coastal wind swaying multi-tier pine crowns.
    for (let i = 0; i < this.forestCrowns.length; i++) {
      const swayScale = i === 0 ? 0.032 : 0.056
      this.forestCrowns[i].position.x = Math.sin(t * 1.7 + i * 0.4) * swayScale
      this.forestCrowns[i].position.z = Math.cos(t * 1.3 + i * 0.3) * (swayScale * 0.6)
    }

    // 3. Drifting low-poly clouds across the sky dome.
    for (const c of this.cloudItems) {
      c.mesh.position.x += c.speed * 0.024
      c.mesh.position.z += c.speed * 0.01
      c.mesh.position.y = c.baseY + Math.sin(t * 0.45 + c.phase) * 0.25
      if (c.mesh.position.x > 110) c.mesh.position.x = -110
      if (c.mesh.position.z > 100) c.mesh.position.z = -100
    }

    // 4. Gently bobbing boats & waterfront vessels riding the coastal waves (never above sea level -0.46),
    // plus subtle rotation on upgraded comms tower beacon rings.
    for (const [id, entry] of this.buildingNodes.entries()) {
      if (entry.modelId === COMMS_TOWER_MODEL_ID && entry.tier >= 2) {
        const beacon = entry.group.getObjectByName('comms-tier-beacon')
        if (beacon) {
          beacon.rotation.y = t * (entry.tier >= 3 ? 1.1 : 0.65)
        }
        continue
      }
      if (!entry.modelId.startsWith('beira_rio/barco') && !entry.modelId.startsWith('beira_rio/navio')) continue
      const phase = id.charCodeAt(id.length - 1) * 0.7
      entry.group.position.y = -0.46 + Math.sin(t * 1.85 + phase) * 0.035
      entry.group.rotation.z = Math.sin(t * 1.45 + phase) * 0.04
      entry.group.rotation.x = Math.cos(t * 1.15 + phase) * 0.025
    }

    // 5. Living citizens (24h work/stroll/sleep schedule), road traffic, and low-altitude eVTOL shuttles.
    this.livingWorld.step(dtSec)
    this.airTransit.step(dtSec)
    this.updateCitizenSelectionRing()
  }

  private startLoop() {
    if (this.rafId !== null || this.disposed) return
    const tick = (nowMs: number) => {
      if (this.disposed || this.contextLost || document.hidden) {
        this.rafId = null
        return
      }
      this.rafId = window.requestAnimationFrame(tick)
      // Cap steady idle rendering to ~30 FPS (60 FPS while orbiting/flying/following/animating) to keep CPU & GPU cool.
      const feelActive = this.gameFeel.isActive()
      const minInterval = this.interacting || feelActive ? 16 : 33
      if (nowMs - this.lastRenderMs < minInterval) return
      this.lastRenderMs = nowMs

      const dtSec = Math.min(0.08, Math.max(0.001, (nowMs - this.lastFrameMs) * 0.001))
      this.lastFrameMs = nowMs

      this.stepAmbientAnimation(nowMs, dtSec)
      if (this.gameFeel.isActive()) {
        this.gameFeel.step(dtSec)
      }
      this.controls.update()
      this.clampTarget()
      this.syncCameraTelemetry()
      if (this.shadowDirty && nowMs - this.lastShadowMs >= 400) {
        this.renderer.shadowMap.needsUpdate = true
        this.shadowDirty = false
        this.lastShadowMs = nowMs
      }
      this.renderer.render(this.scene, this.camera)
      this.callbacks.onFrame?.()
    }
    this.rafId = window.requestAnimationFrame(tick)
  }

  private stopLoop() {
    if (this.rafId !== null) {
      window.cancelAnimationFrame(this.rafId)
      this.rafId = null
    }
  }

  private clearGroup(group: THREE.Group) {
    while (group.children.length > 0) {
      const child = group.children[0]
      group.remove(child)
      this.modelLoader.disposeInstance(child, this.protectedGeometries, this.protectedMaterials)
    }
  }
}
