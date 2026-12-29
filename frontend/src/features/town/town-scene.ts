import * as THREE from 'three'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { townAssetUrl } from './api'
import { rotatedFootprint } from './catalog'
import {
  BIOME_SKIRT_COLORS,
  chunkWorldCenter,
  getDistrictBiome,
  getDistrictStatus,
  getOuterRingCoords,
  getWorldBounds,
  tileToWorldCenterGlobal,
  worldToChunkCoord,
  worldToTileGlobal,
} from './chunk-streamer'
import { computeRoadAutoTiles, ROAD_MASK_E, ROAD_MASK_N, ROAD_MASK_S, ROAD_MASK_W } from './road-autotile'
import {
  CHUNK_SIZE,
  CHUNKS_PER_AXIS,
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  TILE_UNIT,
  WORLD_SIZE,
  type BuildingInstance,
  type CameraSnapshot,
  type CameraViewportBounds,
  type CatalogItem,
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
}

export interface TownSceneCallbacks {
  onSelectBuilding: (buildingId: string | null) => void
  onClickTile: (gx: number, gz: number) => void
  onHoverTile: (gx: number | null, gz: number | null) => void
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

export function tileToWorldCenter(gx: number, gz: number, _chunk?: TerrainChunk): { x: number; z: number } {
  return tileToWorldCenterGlobal(gx, gz)
}

export function worldToTile(wx: number, wz: number, _chunk?: TerrainChunk): { gx: number; gz: number } | null {
  return worldToTileGlobal(wx, wz)
}

function disposeObject3D(root: THREE.Object3D, protectedMaterials?: Set<THREE.Material>, protectedGeometries?: Set<THREE.BufferGeometry>) {
  root.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (mesh.geometry && !protectedGeometries?.has(mesh.geometry)) {
      mesh.geometry.dispose()
    }
    if (mesh.material) {
      const mats = Array.isArray(mesh.material) ? mesh.material : [mesh.material]
      for (const m of mats) {
        if (!protectedMaterials?.has(m)) {
          disposeMaterialTextures(m)
          m.dispose()
        }
      }
    }
  })
}

function disposeMaterialTextures(mat: THREE.Material) {
  const m = mat as unknown as Record<string, unknown>
  for (const key of ['map', 'normalMap', 'roughnessMap', 'metalnessMap', 'aoMap', 'emissiveMap']) {
    const tex = m[key]
    if (tex && typeof (tex as THREE.Texture).dispose === 'function') {
      ;(tex as THREE.Texture).dispose()
    }
  }
}

export class TownSceneController {
  private container: HTMLElement
  private callbacks: TownSceneCallbacks
  private renderer: THREE.WebGLRenderer
  private scene: THREE.Scene
  private camera: THREE.PerspectiveCamera
  private controls: OrbitControls
  private sunLight: THREE.DirectionalLight
  private fillLight: THREE.DirectionalLight
  private hemiLight: THREE.HemisphereLight
  private ambientLight: THREE.AmbientLight
  private oceanMesh: THREE.Mesh
  private loader = new GLTFLoader()

  private terrainGroup = new THREE.Group()
  private outerSkirtGroup = new THREE.Group()
  private districtBorderGroup = new THREE.Group()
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
  private buildingNodes = new Map<string, { group: THREE.Group; isProd: boolean; modelId: string }>()
  private glbCache = new Map<string, THREE.Object3D | null>()
  private glbPending = new Map<string, Promise<THREE.Object3D | null>>()

  // Shared translucent material for production-building highlight mode (never mutates original materials).
  private dimmedMaterial: THREE.MeshStandardMaterial
  private prodRingGeo: THREE.RingGeometry
  private prodRingMat: THREE.MeshBasicMaterial
  private selectionGeo: THREE.EdgesGeometry
  private selectionMat: THREE.LineBasicMaterial
  private selectionBox: THREE.LineSegments | null = null
  private ghostMesh: THREE.Mesh
  private ghostValidMat: THREE.MeshBasicMaterial
  private ghostInvalidMat: THREE.MeshBasicMaterial
  private originalMaterials = new WeakMap<THREE.Mesh, THREE.Material | THREE.Material[]>()
  private protectedMaterials = new Set<THREE.Material>()
  private protectedGeometries = new Set<THREE.BufferGeometry>()

  private highlightProduction = false
  private selectedBuildingId: string | null = null
  private pickBuildings = true
  private reducedMotion = false
  private flyGoal: { target: THREE.Vector3; cameraPos: THREE.Vector3 } | null = null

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
  private boundVisibilityChange: () => void
  private boundContextLost: (e: Event) => void
  private boundContextRestored: () => void

  constructor(container: HTMLElement, callbacks: TownSceneCallbacks, theme: 'dark' | 'light' = 'dark', initialCamera?: CameraSnapshot) {
    this.container = container
    this.callbacks = callbacks

    this.renderer = new THREE.WebGLRenderer({ antialias: true, powerPreference: 'high-performance' })
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
    this.renderer.shadowMap.enabled = true
    this.renderer.shadowMap.type = THREE.PCFSoftShadowMap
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
      this.camera.position.set(28, 25, 30)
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
      this.controls.target.set(0, 0, 0)
    }

    this.ambientLight = new THREE.AmbientLight(0xffffff, 0.32)
    this.hemiLight = new THREE.HemisphereLight(0xffffff, 0x5c7a62, 0.95)
    this.sunLight = new THREE.DirectionalLight(0xfff5e4, 2.0)
    this.sunLight.position.set(24, 38, 18)
    this.sunLight.castShadow = true
    this.sunLight.shadow.mapSize.set(1024, 1024)
    this.sunLight.shadow.camera.near = 4
    this.sunLight.shadow.camera.far = 110
    this.sunLight.shadow.camera.left = -26
    this.sunLight.shadow.camera.right = 26
    this.sunLight.shadow.camera.top = 26
    this.sunLight.shadow.camera.bottom = -26
    this.sunLight.shadow.bias = -0.0005

    this.fillLight = new THREE.DirectionalLight(0x9ec5ff, 0.48)
    this.fillLight.position.set(-24, 20, -20)

    // Infinite bright coastal ocean horizon matching the airy pastel prototype aesthetic.
    const oceanGeo = new THREE.PlaneGeometry(900, 900)
    oceanGeo.rotateX(-Math.PI / 2)
    const oceanMat = new THREE.MeshStandardMaterial({
      color: 0x52b6cf,
      emissive: 0x165e78,
      emissiveIntensity: 0.14,
      roughness: 0.24,
      metalness: 0.12,
    })
    this.oceanMesh = new THREE.Mesh(oceanGeo, oceanMat)
    this.oceanMesh.position.set(0, -0.34, 0)
    this.oceanMesh.receiveShadow = true
    this.oceanMesh.name = 'infinite-ocean-plane'
    this.protectedGeometries.add(oceanGeo)
    this.protectedMaterials.add(oceanMat)

    this.scene.add(this.ambientLight, this.hemiLight, this.sunLight, this.sunLight.target, this.fillLight, this.oceanMesh)
    this.scene.add(
      this.outerSkirtGroup,
      this.terrainGroup,
      this.districtBorderGroup,
      this.roadGroup,
      this.buildingGroup,
      this.overlayGroup,
    )
    this.districtBorderGroup.visible = false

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

    const tmpSelBox = new THREE.BoxGeometry(1, 1, 1)
    this.selectionGeo = new THREE.EdgesGeometry(tmpSelBox)
    tmpSelBox.dispose()
    this.selectionMat = new THREE.LineBasicMaterial({ color: 0x58a6ff })

    const ghostGeo = new THREE.BoxGeometry(1, 0.24, 1)
    this.ghostValidMat = new THREE.MeshBasicMaterial({ color: 0x3fb950, transparent: true, opacity: 0.45, depthWrite: false })
    this.ghostInvalidMat = new THREE.MeshBasicMaterial({ color: 0xf85149, transparent: true, opacity: 0.5, depthWrite: false })
    this.ghostMesh = new THREE.Mesh(ghostGeo, this.ghostValidMat)
    this.ghostMesh.visible = false
    this.overlayGroup.add(this.ghostMesh)

    for (const m of [this.dimmedMaterial, this.prodRingMat, this.selectionMat, this.ghostValidMat, this.ghostInvalidMat, pickMat]) {
      this.protectedMaterials.add(m)
    }
    for (const g of [this.prodRingGeo, this.selectionGeo, ghostGeo, pickGeo]) {
      this.protectedGeometries.add(g)
    }

    this.setThemeMode(theme)
    this.handleResize()

    this.boundPointerDown = (e) => {
      this.flyGoal = null
      if (e.button !== 0) return
      this.pointerDownPos = { x: e.clientX, y: e.clientY }
    }
    this.boundPointerUp = (e) => {
      if (e.button !== 0 || !this.pointerDownPos) return
      const dist = Math.hypot(e.clientX - this.pointerDownPos.x, e.clientY - this.pointerDownPos.y)
      this.pointerDownPos = null
      if (dist > 6) return
      this.handleClick(e)
    }
    this.boundPointerMove = (e) => this.handlePointerMove(e)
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
    dom.addEventListener('webglcontextlost', this.boundContextLost)
    dom.addEventListener('webglcontextrestored', this.boundContextRestored)
    document.addEventListener('visibilitychange', this.boundVisibilityChange)

    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver(() => this.handleResize())
      this.resizeObserver.observe(this.container)
    }

    if (!document.hidden) this.startLoop()
  }

  public setThemeMode(theme: 'dark' | 'light') {
    // 3D outdoor world canvas keeps bright airy coastal daylight sky in both UI themes.
    const bg = 0xdbeafe
    this.scene.background = new THREE.Color(bg)
    this.scene.fog = new THREE.FogExp2(bg, 0.0058)
    this.ambientLight.intensity = theme === 'light' ? 0.38 : 0.35
    this.hemiLight.intensity = 1.05
    this.sunLight.intensity = 2.05
  }

  public setReducedMotion(reduced: boolean) {
    this.reducedMotion = reduced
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

    const buckets = new Map<TerrainKind, TerrainCell[]>()
    for (const chunk of chunks) {
      for (const cell of chunk.cells) {
        this.terrainMap.set(`${cell.x},${cell.z}`, cell)
        const list = buckets.get(cell.terrain) || []
        list.push(cell)
        buckets.set(cell.terrain, list)
      }
    }

    this.clearGroup(this.terrainGroup)
    const dummy = new THREE.Object3D()
    for (const [kind, cells] of buckets.entries()) {
      const isWater = kind === 'water'
      const isHill = kind === 'hill'
      const height = isWater ? 0.22 : isHill ? 1.8 : kind === 'ramp' ? 0.9 : 0.85
      // Seamless tiles (no dark checkerboard gaps) with water recessed 0.32 units below land for crisp 3D shoreline banks.
      const span = isWater ? TILE_UNIT + 0.04 : TILE_UNIT + 0.01
      const geo = new THREE.BoxGeometry(span, height, span)
      const mat = new THREE.MeshStandardMaterial({
        color: TERRAIN_COLORS[kind],
        emissive: isWater ? 0x1a7294 : 0x000000,
        emissiveIntensity: isWater ? 0.16 : 0,
        roughness: isWater ? 0.2 : isHill ? 0.88 : 0.82,
        metalness: isWater ? 0.14 : 0.02,
        transparent: isWater,
        opacity: isWater ? 0.9 : 1,
      })
      const inst = new THREE.InstancedMesh(geo, mat, cells.length)
      inst.receiveShadow = true
      inst.castShadow = isHill
      inst.name = `terrain-${kind}`

      cells.forEach((cell, idx) => {
        const pos = tileToWorldCenterGlobal(cell.x, cell.z)
        const baseY = isWater ? -0.43 : cell.elevation - height / 2
        dummy.position.set(pos.x, baseY, pos.z)
        dummy.rotation.set(0, 0, 0)
        if (kind === 'ramp') {
          const dir = cell.rampDir || 0
          dummy.rotation.set(dir === 2 ? -0.22 : 0, 0, dir === 1 ? 0.22 : 0)
        }
        dummy.scale.set(1, 1, 1)
        dummy.updateMatrix()
        inst.setMatrixAt(idx, dummy.matrix)
      })
      inst.instanceMatrix.needsUpdate = true
      this.terrainGroup.add(inst)

      // Add low-poly pine trees on forest cells for lush prototype-style woodland borders (2 draw calls).
      if (kind === 'forest' && cells.length > 0) {
        const trunkGeo = new THREE.CylinderGeometry(0.11, 0.15, 0.55, 5)
        const trunkMat = new THREE.MeshStandardMaterial({ color: 0x8b6748, roughness: 0.92, flatShading: true })
        const crownGeo = new THREE.ConeGeometry(0.55, 1.45, 6)
        const crownMat = new THREE.MeshStandardMaterial({ color: 0x4ca45a, roughness: 0.84, flatShading: true })
        const trunkInst = new THREE.InstancedMesh(trunkGeo, trunkMat, cells.length)
        const crownInst = new THREE.InstancedMesh(crownGeo, crownMat, cells.length)
        crownInst.castShadow = true
        crownInst.receiveShadow = true
        trunkInst.name = 'terrain-forest-trunks'
        crownInst.name = 'terrain-forest-crowns'

        const treeColor = new THREE.Color()
        cells.forEach((cell, idx) => {
          const pos = tileToWorldCenterGlobal(cell.x, cell.z)
          const hash = ((cell.x * 2654435761) ^ (cell.z * 2246822519)) >>> 0
          const ox = ((hash % 40) - 20) / 100
          const oz = (((hash >> 6) % 40) - 20) / 100
          const s = 0.8 + ((hash >> 12) % 45) / 100

          dummy.position.set(pos.x + ox, cell.elevation + 0.27 * s, pos.z + oz)
          dummy.rotation.set(0, 0, 0)
          dummy.scale.set(s, s, s)
          dummy.updateMatrix()
          trunkInst.setMatrixAt(idx, dummy.matrix)

          dummy.position.set(pos.x + ox, cell.elevation + 1.05 * s, pos.z + oz)
          dummy.rotation.set(0, ((hash % 6) * Math.PI) / 3, 0)
          dummy.scale.set(s, s, s)
          dummy.updateMatrix()
          crownInst.setMatrixAt(idx, dummy.matrix)

          treeColor.setHex(hash % 3 === 0 ? 0x5bb865 : hash % 3 === 1 ? 0x459d54 : 0x67c26c)
          crownInst.setColorAt(idx, treeColor)
        })
        trunkInst.instanceMatrix.needsUpdate = true
        crownInst.instanceMatrix.needsUpdate = true
        if (crownInst.instanceColor) crownInst.instanceColor.needsUpdate = true
        this.terrainGroup.add(trunkInst, crownInst)
      }

      // Add low-poly 3D faceted mountain peaks on hill cells for genuine sculpted mountain silhouettes (1 draw call).
      if (isHill && cells.length > 0) {
        const peakGeo = new THREE.ConeGeometry(TILE_UNIT * 0.78, 2.4, 6)
        const peakMat = new THREE.MeshStandardMaterial({
          color: 0x6f9860,
          roughness: 0.88,
          metalness: 0.03,
          flatShading: true,
        })
        const peakInst = new THREE.InstancedMesh(peakGeo, peakMat, cells.length)
        peakInst.castShadow = true
        peakInst.receiveShadow = true
        peakInst.name = 'terrain-hill-peaks'

        const peakColor = new THREE.Color()
        cells.forEach((cell, idx) => {
          const pos = tileToWorldCenterGlobal(cell.x, cell.z)
          const hash = ((cell.x * 73856093) ^ (cell.z * 19349663)) >>> 0
          const scaleXZ = 0.82 + (hash % 45) / 100
          const scaleY = 0.75 + Math.max(0, cell.elevation - 0.6) * 0.85 + ((hash >> 8) % 55) / 100
          const peakH = 2.4 * scaleY
          dummy.position.set(pos.x, cell.elevation + peakH * 0.42, pos.z)
          dummy.rotation.set(0, ((hash % 6) * Math.PI) / 3, 0)
          dummy.scale.set(scaleXZ, scaleY, scaleXZ)
          dummy.updateMatrix()
          peakInst.setMatrixAt(idx, dummy.matrix)

          // Taller peaks transition from lush hillside green to alpine slate-grey rock.
          if (scaleY > 1.45) peakColor.setHex(0x8a9aa0)
          else if (scaleY > 1.15) peakColor.setHex(0x6d8e62)
          else peakColor.setHex(0x5d8a55)
          peakInst.setColorAt(idx, peakColor)
        })
        peakInst.instanceMatrix.needsUpdate = true
        if (peakInst.instanceColor) peakInst.instanceColor.needsUpdate = true
        this.terrainGroup.add(peakInst)
      }
    }

    this.rebuildOuterRingSkirt(focusCx, focusCz)
    this.rebuildDistrictBorders()
  }

  private rebuildOuterRingSkirt(focusCx: number, focusCz: number) {
    this.clearGroup(this.outerSkirtGroup)
    // Only render land skirts for non-ocean outer chunks so the bright infinite ocean plane stretches cleanly to the horizon.
    const outer = getOuterRingCoords(focusCx, focusCz).filter((coord) => getDistrictBiome(coord.cx, coord.cz) !== 'coast')
    if (!outer.length) return

    const chunkSpan = CHUNK_SIZE * TILE_UNIT
    const geo = new THREE.BoxGeometry(chunkSpan - 0.2, 0.42, chunkSpan - 0.2)
    const mat = new THREE.MeshStandardMaterial({
      color: 0xffffff,
      roughness: 0.94,
      metalness: 0.02,
    })
    const inst = new THREE.InstancedMesh(geo, mat, outer.length)
    inst.receiveShadow = false
    inst.castShadow = false
    inst.name = 'outer-ring-lod-skirt'

    const dummy = new THREE.Object3D()
    const color = new THREE.Color()
    outer.forEach((coord, idx) => {
      const center = chunkWorldCenter(coord.cx, coord.cz)
      const biome = getDistrictBiome(coord.cx, coord.cz)
      const unlocked = this.unlockedDistricts.has(coord.key)
      const elev = biome === 'mountain' ? 0.28 : biome === 'coast' ? -0.18 : -0.06
      dummy.position.set(center.x, elev - 0.21, center.z)
      dummy.rotation.set(0, 0, 0)
      dummy.scale.set(1, 1, 1)
      dummy.updateMatrix()
      inst.setMatrixAt(idx, dummy.matrix)

      color.setHex(unlocked ? BIOME_SKIRT_COLORS[biome].unlocked : BIOME_SKIRT_COLORS[biome].locked)
      inst.setColorAt(idx, color)
    })
    inst.instanceMatrix.needsUpdate = true
    if (inst.instanceColor) inst.instanceColor.needsUpdate = true
    this.outerSkirtGroup.add(inst)
  }

  private rebuildDistrictBorders() {
    this.clearGroup(this.districtBorderGroup)
    const chunkSpan = CHUNK_SIZE * TILE_UNIT
    const half = chunkSpan / 2 - 0.15
    const y = 0.22

    const unlockedVerts: number[] = []
    const purchasableVerts: number[] = []
    const lockedVerts: number[] = []

    const pushRect = (arr: number[], cx: number, cz: number) => {
      const c = chunkWorldCenter(cx, cz)
      const x0 = c.x - half
      const x1 = c.x + half
      const z0 = c.z - half
      const z1 = c.z + half
      arr.push(
        x0, y, z0, x1, y, z0,
        x1, y, z0, x1, y, z1,
        x1, y, z1, x0, y, z1,
        x0, y, z1, x0, y, z0,
      )
    }

    for (let cz = 0; cz < CHUNKS_PER_AXIS; cz++) {
      for (let cx = 0; cx < CHUNKS_PER_AXIS; cx++) {
        const status = getDistrictStatus(cx, cz, this.unlockedDistricts)
        if (status === 'unlocked') pushRect(unlockedVerts, cx, cz)
        else if (status === 'purchasable') pushRect(purchasableVerts, cx, cz)
        else pushRect(lockedVerts, cx, cz)
      }
    }

    const addLines = (verts: number[], color: number, opacity: number, name: string) => {
      if (!verts.length) return
      const geo = new THREE.BufferGeometry()
      geo.setAttribute('position', new THREE.Float32BufferAttribute(verts, 3))
      const mat = new THREE.LineBasicMaterial({ color, transparent: true, opacity })
      const lines = new THREE.LineSegments(geo, mat)
      lines.name = name
      this.districtBorderGroup.add(lines)
    }

    addLines(unlockedVerts, 0x3fb950, 0.85, 'district-borders-unlocked')
    addLines(purchasableVerts, 0xd29922, 0.8, 'district-borders-purchasable')
    addLines(lockedVerts, 0x6e7681, 0.28, 'district-borders-locked')
  }

  /** Batched InstancedMesh road rendering with 4-neighbor autotile lane markings and bridge rails. */
  public setRoads(roads: RoadCell[]) {
    this.clearGroup(this.roadGroup)
    if (!roads.length) return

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
  }

  public setPlacements(placements: BuildingInstance[]) {
    this.placements = placements
    const nextIds = new Set(placements.map((p) => p.id))

    for (const [id, entry] of this.buildingNodes.entries()) {
      if (!nextIds.has(id)) {
        this.buildingGroup.remove(entry.group)
        disposeObject3D(entry.group, this.protectedMaterials, this.protectedGeometries)
        this.buildingNodes.delete(id)
      }
    }

    for (const b of placements) {
      const item = this.catalogMap.get(b.modelId)
      const isProd = Boolean(item?.prod)
      const existing = this.buildingNodes.get(b.id)
      if (!existing || existing.modelId !== b.modelId) {
        if (existing) {
          this.buildingGroup.remove(existing.group)
          disposeObject3D(existing.group, this.protectedMaterials, this.protectedGeometries)
        }
        const group = this.createBuildingGroup(b, item, isProd)
        this.buildingGroup.add(group)
        this.buildingNodes.set(b.id, { group, isProd, modelId: b.modelId })
        void this.tryUpgradeWithGlb(b, group, item, isProd)
      } else {
        this.positionBuildingGroup(existing.group, b)
      }
    }

    this.applyHighlightProduction()
    this.updateSelectionVisual()
  }

  public setSelectedBuilding(buildingId: string | null) {
    this.selectedBuildingId = buildingId
    this.updateSelectionVisual()
  }

  public setPickBuildings(enabled: boolean) {
    this.pickBuildings = enabled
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
    const { w, h } = rotatedFootprint(spec.w, spec.h, spec.rot)
    const start = tileToWorldCenterGlobal(spec.x, spec.z)
    const cx = start.x + ((w - 1) * TILE_UNIT) / 2
    const cz = start.z + ((h - 1) * TILE_UNIT) / 2
    const cell = this.terrainMap.get(`${spec.x},${spec.z}`)
    const elev = cell ? Math.max(0, cell.elevation) : 0

    this.ghostMesh.visible = true
    this.ghostMesh.material = spec.valid ? this.ghostValidMat : this.ghostInvalidMat
    this.ghostMesh.scale.set(w * TILE_UNIT - 0.12, 1, h * TILE_UNIT - 0.12)
    this.ghostMesh.position.set(cx, elev + 0.16, cz)
  }

  /** Smoothly glides the camera to the center of district (cx, cz). */
  public flyToDistrict(cx: number, cz: number) {
    const center = chunkWorldCenter(cx, cz)
    const offset = this.camera.position.clone().sub(this.controls.target)
    const desiredLen = THREE.MathUtils.clamp(offset.length(), 22, 48)
    if (offset.lengthSq() < 1) offset.set(22, 24, 24)
    offset.setLength(desiredLen)
    const goalTarget = new THREE.Vector3(center.x, 0, center.z)
    const goalCam = goalTarget.clone().add(offset)

    if (this.reducedMotion) {
      this.flyGoal = null
      this.controls.target.copy(goalTarget)
      this.camera.position.copy(goalCam)
      this.controls.update()
      this.clampTarget()
      return
    }
    this.flyGoal = { target: goalTarget, cameraPos: goalCam }
  }

  /** Smoothly glides the camera to a specific tile coordinate. */
  public flyToTile(gx: number, gz: number) {
    const pos = tileToWorldCenterGlobal(gx, gz)
    const offset = this.camera.position.clone().sub(this.controls.target)
    if (offset.lengthSq() < 1) offset.set(18, 20, 20)
    const goalTarget = new THREE.Vector3(pos.x, 0, pos.z)
    const goalCam = goalTarget.clone().add(offset)

    if (this.reducedMotion) {
      this.flyGoal = null
      this.controls.target.copy(goalTarget)
      this.camera.position.copy(goalCam)
      this.controls.update()
      this.clampTarget()
      return
    }
    this.flyGoal = { target: goalTarget, cameraPos: goalCam }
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

  public getMemoryStats(): { geometries: number; textures: number; drawCalls: number } {
    return {
      geometries: this.renderer.info.memory.geometries,
      textures: this.renderer.info.memory.textures,
      drawCalls: this.renderer.info.render.calls,
    }
  }

  public dispose() {
    if (this.disposed) return
    this.disposed = true
    this.stopLoop()

    const dom = this.renderer.domElement
    dom.removeEventListener('pointerdown', this.boundPointerDown)
    dom.removeEventListener('pointerup', this.boundPointerUp)
    dom.removeEventListener('pointermove', this.boundPointerMove)
    dom.removeEventListener('webglcontextlost', this.boundContextLost)
    dom.removeEventListener('webglcontextrestored', this.boundContextRestored)
    document.removeEventListener('visibilitychange', this.boundVisibilityChange)
    this.resizeObserver?.disconnect()
    this.resizeObserver = null

    this.clearGroup(this.outerSkirtGroup)
    this.clearGroup(this.terrainGroup)
    this.clearGroup(this.districtBorderGroup)
    this.clearGroup(this.roadGroup)
    this.clearGroup(this.buildingGroup)
    this.clearGroup(this.overlayGroup)
    this.buildingNodes.clear()

    for (const cached of this.glbCache.values()) {
      if (cached) disposeObject3D(cached)
    }
    this.glbCache.clear()
    this.glbPending.clear()

    for (const geo of this.protectedGeometries) geo.dispose()
    for (const mat of this.protectedMaterials) {
      disposeMaterialTextures(mat)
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

  private createBuildingGroup(b: BuildingInstance, item: CatalogItem | undefined, isProd: boolean): THREE.Group {
    const group = new THREE.Group()
    group.userData.buildingId = b.id
    group.userData.isProd = isProd

    const color = CATEGORY_COLORS[item?.category || ''] ?? 0x7d8590
    const height = isProd ? 2.4 : item?.water ? 0.55 : item && item.w * item.h >= 4 ? 2.0 : 1.15 + Math.min(0.8, (b.tier - 1) * 0.35)
    const bodyGeo = new THREE.BoxGeometry(b.w * TILE_UNIT * 0.78, height, b.h * TILE_UNIT * 0.78)
    const bodyMat = new THREE.MeshStandardMaterial({ color, roughness: 0.72, metalness: 0.08 })
    const body = new THREE.Mesh(bodyGeo, bodyMat)
    body.position.y = height / 2
    body.castShadow = true
    body.receiveShadow = true
    body.userData.buildingId = b.id
    this.originalMaterials.set(body, bodyMat)
    group.add(body)

    const roofGeo = new THREE.BoxGeometry(b.w * TILE_UNIT * 0.84, 0.16, b.h * TILE_UNIT * 0.84)
    const roofMat = new THREE.MeshStandardMaterial({ color: 0xe6edf3, roughness: 0.65, metalness: 0.05 })
    const roof = new THREE.Mesh(roofGeo, roofMat)
    roof.position.y = height + 0.08
    roof.castShadow = true
    roof.userData.buildingId = b.id
    this.originalMaterials.set(roof, roofMat)
    group.add(roof)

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

  private positionBuildingGroup(group: THREE.Group, b: BuildingInstance) {
    const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const cx = start.x + ((w - 1) * TILE_UNIT) / 2
    const cz = start.z + ((h - 1) * TILE_UNIT) / 2
    const cell = this.terrainMap.get(`${b.x},${b.z}`)
    const elev = cell ? (cell.terrain === 'water' ? -0.3 : cell.elevation) : 0
    group.position.set(cx, elev, cz)
    group.rotation.y = -(b.rot * Math.PI) / 2
  }

  private async tryUpgradeWithGlb(b: BuildingInstance, group: THREE.Group, item: CatalogItem | undefined, isProd: boolean) {
    const template = await this.loadGlbTemplate(b.modelId)
    if (!template || this.disposed) return
    const current = this.buildingNodes.get(b.id)
    if (!current || current.group !== group) return

    const toRemove = group.children.filter((c) => c.name !== 'prod-ring')
    for (const child of toRemove) {
      group.remove(child)
      disposeObject3D(child, this.protectedMaterials, this.protectedGeometries)
    }

    const clone = template.clone(true)
    const box = new THREE.Box3().setFromObject(clone)
    const size = new THREE.Vector3()
    box.getSize(size)
    const targetSpan = Math.max(b.w, b.h) * TILE_UNIT * 0.88
    const maxXZ = Math.max(size.x, size.z, 0.01)
    const scale = targetSpan / maxXZ
    clone.scale.setScalar(scale)
    box.setFromObject(clone)
    const center = new THREE.Vector3()
    box.getCenter(center)
    clone.position.set(-center.x, -box.min.y, -center.z)

    clone.traverse((obj) => {
      const mesh = obj as THREE.Mesh
      if (mesh.isMesh) {
        mesh.castShadow = true
        mesh.receiveShadow = true
        mesh.userData.buildingId = b.id
        this.originalMaterials.set(mesh, mesh.material)
      }
    })
    group.add(clone)

    if (isProd && !group.getObjectByName('prod-ring')) {
      const ring = new THREE.Mesh(this.prodRingGeo, this.prodRingMat)
      ring.position.y = 0.06
      ring.scale.setScalar(Math.max(item?.w || b.w, item?.h || b.h))
      ring.visible = this.highlightProduction
      ring.name = 'prod-ring'
      group.add(ring)
    }
    this.applyHighlightProduction()
  }

  private loadGlbTemplate(modelId: string): Promise<THREE.Object3D | null> {
    if (this.glbCache.has(modelId)) return Promise.resolve(this.glbCache.get(modelId) || null)
    const existing = this.glbPending.get(modelId)
    if (existing) return existing

    const url = townAssetUrl(modelId)
    const promise = new Promise<THREE.Object3D | null>((resolve) => {
      this.loader.load(
        url,
        (gltf) => {
          this.glbPending.delete(modelId)
          if (this.disposed) {
            disposeObject3D(gltf.scene)
            resolve(null)
            return
          }
          // Protect shared GLB geometries and materials so demolishing one instance never destroys cached GPU assets.
          gltf.scene.traverse((obj) => {
            const mesh = obj as THREE.Mesh
            if (!mesh.isMesh) return
            if (mesh.geometry) this.protectedGeometries.add(mesh.geometry)
            if (Array.isArray(mesh.material)) {
              for (const mat of mesh.material) this.protectedMaterials.add(mat)
            } else if (mesh.material) {
              this.protectedMaterials.add(mesh.material)
            }
          })
          this.glbCache.set(modelId, gltf.scene)
          resolve(gltf.scene)
        },
        undefined,
        () => {
          this.glbPending.delete(modelId)
          if (!this.disposed) {
            this.glbCache.set(modelId, null)
          }
          resolve(null)
        },
      )
    })
    this.glbPending.set(modelId, promise)
    return promise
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
    const { w, h } = rotatedFootprint(b.w, b.h, b.rot)
    const start = tileToWorldCenterGlobal(b.x, b.z)
    const cx = start.x + ((w - 1) * TILE_UNIT) / 2
    const cz = start.z + ((h - 1) * TILE_UNIT) / 2
    const cell = this.terrainMap.get(`${b.x},${b.z}`)
    const elev = cell ? cell.elevation : 0

    const box = new THREE.LineSegments(this.selectionGeo, this.selectionMat)
    box.scale.set(w * TILE_UNIT, 2.6, h * TILE_UNIT)
    box.position.set(cx, elev + 1.3, cz)
    this.selectionBox = box
    this.overlayGroup.add(box)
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
      this.callbacks.onHoverTile(null, null)
      return
    }
    const tile = worldToTileGlobal(hits[0].point.x, hits[0].point.z)
    if (tile) this.callbacks.onHoverTile(tile.gx, tile.gz)
    else this.callbacks.onHoverTile(null, null)
  }

  /** Bidirectional raycast: hit building mesh first in inspect mode, otherwise pick ground tile directly. */
  private handleClick(e: PointerEvent) {
    this.updatePointer(e)
    this.raycaster.setFromCamera(this.pointer, this.camera)

    if (this.pickBuildings) {
      const buildingHits = this.raycaster.intersectObjects(this.buildingGroup.children, true)
      if (buildingHits.length > 0) {
        let node: THREE.Object3D | null = buildingHits[0].object
        while (node && !node.userData.buildingId) node = node.parent
        if (node?.userData.buildingId) {
          this.callbacks.onSelectBuilding(String(node.userData.buildingId))
          return
        }
      }
    }

    const groundHits = this.raycaster.intersectObject(this.groundPickPlane, false)
    if (groundHits.length > 0) {
      const tile = worldToTileGlobal(groundHits[0].point.x, groundHits[0].point.z)
      if (tile) {
        this.callbacks.onClickTile(tile.gx, tile.gz)
        return
      }
    }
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

    // Keep directional light shadow box (±26 world units) anchored to controls.target.
    this.sunLight.target.position.copy(this.controls.target)
    this.sunLight.position.set(
      this.controls.target.x + 24,
      38,
      this.controls.target.z + 18,
    )
  }

  private stepFlyTo() {
    if (!this.flyGoal) return
    this.controls.target.lerp(this.flyGoal.target, 0.14)
    this.camera.position.lerp(this.flyGoal.cameraPos, 0.14)
    if (
      this.controls.target.distanceTo(this.flyGoal.target) < 0.25
      && this.camera.position.distanceTo(this.flyGoal.cameraPos) < 0.35
    ) {
      this.controls.target.copy(this.flyGoal.target)
      this.camera.position.copy(this.flyGoal.cameraPos)
      this.flyGoal = null
    }
  }

  private syncCameraTelemetry() {
    const vp = this.getViewportBounds()
    this.districtBorderGroup.visible = vp.zoomTier === 'district'
    const focusKey = `${vp.focusCx}_${vp.focusCz}_${vp.zoomTier}`
    if (focusKey !== this.lastReportedFocus || vp.zoomTier !== this.lastZoomTier) {
      this.lastReportedFocus = focusKey
      this.lastZoomTier = vp.zoomTier
      this.callbacks.onCameraChange?.(vp)
    }
  }

  private startLoop() {
    if (this.rafId !== null || this.disposed) return
    const tick = () => {
      if (this.disposed || this.contextLost || document.hidden) {
        this.rafId = null
        return
      }
      this.rafId = window.requestAnimationFrame(tick)
      this.stepFlyTo()
      this.controls.update()
      this.clampTarget()
      this.syncCameraTelemetry()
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
      disposeObject3D(child, this.protectedMaterials, this.protectedGeometries)
    }
  }
}
