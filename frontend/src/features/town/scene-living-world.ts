import * as THREE from 'three'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { townAssetUrl } from './api'
import { tileToWorldCenterGlobal } from './chunk-streamer'
import { getLocalRealHour } from './sim/world-clock'
import type { BuildingInstance, RoadCell } from './types'

const MAX_CITIZENS = 90
const MAX_VEHICLES = 24
const ROAD_SURFACE_Y = 0.085
const SIDEWALK_Y = 0.075
const LANE_OFFSET = 0.21
const SIDEWALK_OFFSET = 0.43

const VEHICLE_MODEL_IDS = [
  'veiculos/carro',
  'veiculos/taxi',
  'veiculos/carro_eletrico',
  'veiculos/onibus',
  'veiculos/caminhao',
  'veiculos/ambulancia',
] as const

const SHIRT_PALETTE = [
  0xe85d5d, 0x3b82f6, 0xf59e0b, 0x10b981, 0x8b5cf6,
  0xec4899, 0x06b6d4, 0xf97316, 0xf1f5f9, 0x334155,
  0x84cc16, 0xeab308,
]

const SKIN_PALETTE = [0xf7d7c4, 0xf1c29b, 0xd99b6c, 0xa86b42, 0xfde2d2]
const FALLBACK_CAR_PALETTE = [0xe85d5d, 0x3b82f6, 0xfacc15, 0xf8fafc, 0x22c55e, 0xf97316]

interface RoadNode {
  x: number
  z: number
  wx: number
  wz: number
  neighbors: number[]
}

interface Point2D {
  x: number
  z: number
}

type CitizenPhase = 'sleeping' | 'commute_work' | 'working' | 'stroll' | 'commute_home'

interface CitizenAgent {
  home: Point2D
  work: Point2D
  x: number
  z: number
  targetX: number
  targetZ: number
  heading: number
  speed: number
  stridePhase: number
  phase: CitizenPhase
  timer: number
  nightOwl: boolean
  isWorker: boolean
  visible: boolean
}

interface VehicleAgent {
  nodeIdx: number
  nextIdx: number
  prevIdx: number
  progress: number // 0..1 between nodeIdx and nextIdx
  speed: number
  maxSpeed: number
  heading: number
  wx: number
  wz: number
  dirX: number
  dirZ: number
  modelIndex: number
  nightActive: boolean
  mesh: THREE.Object3D
  headlightMesh: THREE.Mesh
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

function lerpAngle(current: number, target: number, t: number): number {
  let diff = ((target - current + Math.PI) % (Math.PI * 2)) - Math.PI
  if (diff < -Math.PI) diff += Math.PI * 2
  return current + diff * Math.min(1, t)
}

function createFallbackVehicleMesh(colorHex: number): THREE.Group {
  const g = new THREE.Group()
  const body = new THREE.Mesh(
    new THREE.BoxGeometry(0.32, 0.16, 0.56),
    new THREE.MeshStandardMaterial({ color: colorHex, roughness: 0.45, metalness: 0.15 }),
  )
  body.position.y = 0.1
  const cabin = new THREE.Mesh(
    new THREE.BoxGeometry(0.26, 0.12, 0.3),
    new THREE.MeshStandardMaterial({ color: 0xdbeafe, roughness: 0.25, metalness: 0.1 }),
  )
  cabin.position.set(0, 0.22, -0.03)
  g.add(body, cabin)
  return g
}

function normalizeVehicleTemplate(raw: THREE.Object3D, modelId: string): THREE.Group {
  const wrapper = new THREE.Group()
  const clone = raw.clone(true)
  clone.traverse((obj) => {
    const mesh = obj as THREE.Mesh
    if (mesh.isMesh) {
      mesh.castShadow = false
      mesh.receiveShadow = false
    }
  })
  const box = new THREE.Box3().setFromObject(clone)
  const size = new THREE.Vector3()
  const center = new THREE.Vector3()
  box.getSize(size)
  box.getCenter(center)

  // Scale cleanly to street lane width (~0.56 units long for cars, ~0.78 for buses/trucks).
  const isLarge = modelId.includes('onibus') || modelId.includes('caminhao')
  const targetLen = isLarge ? 0.76 : 0.54
  const maxHoriz = Math.max(size.x, size.z, 0.1)
  const scale = targetLen / maxHoriz
  clone.scale.setScalar(scale)

  // Align longer horizontal axis along +Z so atan2(dx, dz) points forward.
  if (size.x > size.z * 1.15) {
    clone.rotation.y = Math.PI / 2
  }

  const scaledBox = new THREE.Box3().setFromObject(clone)
  const scaledCenter = new THREE.Vector3()
  scaledBox.getCenter(scaledCenter)
  clone.position.x -= scaledCenter.x
  clone.position.z -= scaledCenter.z
  clone.position.y -= scaledBox.min.y

  wrapper.add(clone)
  return wrapper
}

/**
 * Self-contained living-world engine:
 * - Population-scaled low-poly citizens with a 24h daily schedule (morning commute, daytime office/strolling, night sleep).
 * - Real 3D GLB vehicles following a right-hand dual-lane road graph with intersection turns, traffic light pauses, IDM car-following, and night headlights.
 */
export class LivingWorldController {
  public readonly group = new THREE.Group()

  private citizenGroup = new THREE.Group()
  private vehicleGroup = new THREE.Group()
  private loader = new GLTFLoader()
  private vehicleTemplates = new Map<string, THREE.Group>()
  private templatesLoading = false

  private roadNodes: RoadNode[] = []
  private sidewalkPoints: Point2D[] = []
  private homes: Point2D[] = []
  private workplaces: Point2D[] = []

  private citizens: CitizenAgent[] = []
  private vehicles: VehicleAgent[] = []
  private population = 0
  private worldHour = getLocalRealHour()
  private lightTimer = 0
  private disposed = false

  // Shared citizen InstancedMeshes (4 draw calls for all 180 animated citizens).
  private headInst: THREE.InstancedMesh | null = null
  private torsoInst: THREE.InstancedMesh | null = null
  private leftLegInst: THREE.InstancedMesh | null = null
  private rightLegInst: THREE.InstancedMesh | null = null
  private citizenGeos: THREE.BufferGeometry[] = []
  private citizenMats: THREE.Material[] = []

  private headlightGeo = new THREE.BoxGeometry(0.24, 0.05, 0.06)
  private headlightMat = new THREE.MeshBasicMaterial({ color: 0xfff3b0 })
  private dummy = new THREE.Object3D()
  private rand = seededRandom(20261230)

  constructor() {
    this.group.name = 'living-world-root'
    this.citizenGroup.name = 'living-citizens'
    this.vehicleGroup.name = 'living-vehicles'
    this.group.add(this.citizenGroup, this.vehicleGroup)
    this.preloadVehicleTemplates()
  }

  private preloadVehicleTemplates() {
    if (this.templatesLoading || typeof window === 'undefined') return
    this.templatesLoading = true
    for (const modelId of VEHICLE_MODEL_IDS) {
      const url = townAssetUrl(modelId)
      this.loader.load(
        url,
        (gltf) => {
          if (this.disposed) return
          const normalized = normalizeVehicleTemplate(gltf.scene, modelId)
          this.vehicleTemplates.set(modelId, normalized)
          this.upgradeVehicleMeshes(modelId, normalized)
        },
        undefined,
        () => {
          // Keep crisp fallback mini-car mesh when GLB is unavailable.
        },
      )
    }
  }

  private upgradeVehicleMeshes(modelId: string, template: THREE.Group) {
    const targetIdx = VEHICLE_MODEL_IDS.indexOf(modelId as (typeof VEHICLE_MODEL_IDS)[number])
    if (targetIdx < 0) return
    for (const v of this.vehicles) {
      if (v.modelIndex !== targetIdx) continue
      const pos = v.mesh.position.clone()
      const rotY = v.mesh.rotation.y
      const visible = v.mesh.visible
      this.vehicleGroup.remove(v.mesh)

      const nextMesh = template.clone(true)
      nextMesh.position.copy(pos)
      nextMesh.rotation.y = rotY
      nextMesh.visible = visible
      nextMesh.add(v.headlightMesh)
      this.vehicleGroup.add(nextMesh)
      v.mesh = nextMesh
    }
  }

  public setWorldHour(hour: number) {
    this.worldHour = ((hour % 24) + 24) % 24
  }

  public setPopulation(population: number) {
    const next = Math.max(0, Math.round(population))
    if (Math.abs(next - this.population) < 8 && this.citizens.length > 0) return
    this.population = next
    this.rebuildCitizens()
  }

  public syncWorld(roads: RoadCell[], placements: BuildingInstance[]) {
    this.buildRoadGraph(roads)
    this.indexBuildings(placements)
    this.rebuildVehicles()
    this.rebuildCitizens()
  }

  private buildRoadGraph(roads: RoadCell[]) {
    const byKey = new Map<string, number>()
    const nodes: RoadNode[] = []
    const sidewalks: Point2D[] = []

    for (const r of roads) {
      const key = `${r.x},${r.z}`
      if (byKey.has(key)) continue
      const wp = tileToWorldCenterGlobal(r.x, r.z)
      byKey.set(key, nodes.length)
      nodes.push({ x: r.x, z: r.z, wx: wp.x, wz: wp.z, neighbors: [] })
      // Add sidewalk stroll anchors along both sides of each road tile.
      sidewalks.push({ x: wp.x + SIDEWALK_OFFSET, z: wp.z + SIDEWALK_OFFSET })
      sidewalks.push({ x: wp.x - SIDEWALK_OFFSET, z: wp.z - SIDEWALK_OFFSET })
    }

    const dirs = [
      [1, 0],
      [-1, 0],
      [0, 1],
      [0, -1],
    ]
    for (let i = 0; i < nodes.length; i++) {
      const n = nodes[i]
      for (const [dx, dz] of dirs) {
        const nb = byKey.get(`${n.x + dx},${n.z + dz}`)
        if (nb !== undefined) n.neighbors.push(nb)
      }
    }

    this.roadNodes = nodes
    this.sidewalkPoints = sidewalks
  }

  private indexBuildings(placements: BuildingInstance[]) {
    const homes: Point2D[] = []
    const workplaces: Point2D[] = []

    for (const b of placements) {
      const cx = b.x + (b.w - 1) / 2
      const cz = b.z + (b.h - 1) / 2
      const wp = tileToWorldCenterGlobal(cx, cz)
      // Doorstep point slightly offset so citizens emerge right outside the facade.
      const door: Point2D = { x: wp.x + 0.38, z: wp.z + 0.38 }

      if (b.modelId.startsWith('residencial/')) {
        homes.push(door)
      } else if (
        b.modelId.startsWith('comercial/')
        || b.modelId.startsWith('publicos/')
        || b.modelId.startsWith('industrial/')
        || b.modelId.startsWith('lazer/')
        || b.modelId.startsWith('transporte/')
      ) {
        workplaces.push(door)
      }
    }

    this.homes = homes
    this.workplaces = workplaces
  }

  private computeTargetCitizenCount(): number {
    if (this.sidewalkPoints.length === 0 && this.homes.length === 0 && this.workplaces.length === 0) {
      return 0
    }
    if (this.population <= 0) {
      const base = Math.max(8, (this.homes.length + this.workplaces.length) * 3)
      return Math.min(36, base)
    }
    // Smooth sub-linear scaling so small towns feel lively and metropolises stay 60 FPS.
    return Math.min(MAX_CITIZENS, Math.max(12, Math.round(10 + Math.sqrt(this.population) * 1.45)))
  }

  private pickPoint(list: Point2D[], fallback: Point2D): Point2D {
    if (list.length === 0) return fallback
    return list[Math.floor(this.rand() * list.length)]
  }

  private pickStrollTarget(nearX: number, nearZ: number): Point2D {
    const pool = this.sidewalkPoints.length > 0 ? this.sidewalkPoints : [...this.workplaces, ...this.homes]
    if (pool.length === 0) return { x: nearX, z: nearZ }

    // Prefer a point within 4..16 units so citizens walk naturally through their neighborhood.
    for (let attempt = 0; attempt < 10; attempt++) {
      const p = pool[Math.floor(this.rand() * pool.length)]
      const dist = Math.hypot(p.x - nearX, p.z - nearZ)
      if (dist >= 2.5 && dist <= 18) return p
    }
    return pool[Math.floor(this.rand() * pool.length)]
  }

  private clearCitizenMeshes() {
    while (this.citizenGroup.children.length > 0) {
      this.citizenGroup.remove(this.citizenGroup.children[0])
    }
    for (const g of this.citizenGeos) g.dispose()
    for (const m of this.citizenMats) m.dispose()
    this.citizenGeos = []
    this.citizenMats = []
    this.headInst = null
    this.torsoInst = null
    this.leftLegInst = null
    this.rightLegInst = null
  }

  private rebuildCitizens() {
    this.clearCitizenMeshes()
    this.citizens = []

    const count = this.computeTargetCitizenCount()
    if (count <= 0) return

    this.rand = seededRandom(20261230 + count * 17)
    const fallbackCenter: Point2D = this.sidewalkPoints[0] ?? this.homes[0] ?? this.workplaces[0] ?? { x: 0, z: 0 }

    const headGeo = new THREE.SphereGeometry(0.085, 7, 6)
    const torsoGeo = new THREE.BoxGeometry(0.16, 0.2, 0.11)
    const legGeo = new THREE.BoxGeometry(0.055, 0.15, 0.06)

    const headMat = new THREE.MeshStandardMaterial({ color: 0xffffff, roughness: 0.65 })
    const torsoMat = new THREE.MeshStandardMaterial({ color: 0xffffff, roughness: 0.72 })
    const legMat = new THREE.MeshStandardMaterial({ color: 0x2b3648, roughness: 0.8 })

    this.citizenGeos.push(headGeo, torsoGeo, legGeo)
    this.citizenMats.push(headMat, torsoMat, legMat)

    this.headInst = new THREE.InstancedMesh(headGeo, headMat, count)
    this.torsoInst = new THREE.InstancedMesh(torsoGeo, torsoMat, count)
    this.leftLegInst = new THREE.InstancedMesh(legGeo, legMat, count)
    this.rightLegInst = new THREE.InstancedMesh(legGeo, legMat, count)

    this.headInst.name = 'citizen-heads'
    this.torsoInst.name = 'citizen-torsos'
    this.leftLegInst.name = 'citizen-left-legs'
    this.rightLegInst.name = 'citizen-right-legs'

    const col = new THREE.Color()
    const isNight = this.worldHour >= 21.5 || this.worldHour < 6.0

    for (let i = 0; i < count; i++) {
      const home = this.pickPoint(this.homes, this.pickPoint(this.sidewalkPoints, fallbackCenter))
      const work = this.pickPoint(this.workplaces, this.pickPoint(this.sidewalkPoints, fallbackCenter))
      const nightOwl = i % 18 === 0
      const isWorker = this.workplaces.length > 0 && i % 3 !== 0

      // Start citizens in realistic positions matching current time of day.
      let startX = home.x
      let startZ = home.z
      let phase: CitizenPhase = 'stroll'
      if (isNight && !nightOwl) {
        phase = 'sleeping'
      } else if (this.sidewalkPoints.length > 0) {
        const sp = this.sidewalkPoints[Math.floor(this.rand() * this.sidewalkPoints.length)]
        startX = sp.x
        startZ = sp.z
        phase = isWorker && this.worldHour >= 9 && this.worldHour < 17.5 && this.rand() < 0.35
          ? 'commute_work'
          : 'stroll'
      }

      const target = phase === 'commute_work' ? work : this.pickStrollTarget(startX, startZ)
      this.citizens.push({
        home,
        work,
        x: startX,
        z: startZ,
        targetX: target.x,
        targetZ: target.z,
        heading: Math.atan2(target.x - startX, target.z - startZ),
        speed: 0.30 + this.rand() * 0.18,
        stridePhase: this.rand() * Math.PI * 2,
        phase,
        timer: 1 + this.rand() * 6,
        nightOwl,
        isWorker,
        visible: phase !== 'sleeping',
      })

      col.setHex(SKIN_PALETTE[i % SKIN_PALETTE.length])
      this.headInst.setColorAt(i, col)
      col.setHex(SHIRT_PALETTE[i % SHIRT_PALETTE.length])
      this.torsoInst.setColorAt(i, col)
    }

    if (this.headInst.instanceColor) this.headInst.instanceColor.needsUpdate = true
    if (this.torsoInst.instanceColor) this.torsoInst.instanceColor.needsUpdate = true
    this.citizenGroup.add(this.headInst, this.torsoInst, this.leftLegInst, this.rightLegInst)
    this.flushCitizenMatrices()
  }

  private clearVehicles() {
    while (this.vehicleGroup.children.length > 0) {
      this.vehicleGroup.remove(this.vehicleGroup.children[0])
    }
    this.vehicles = []
  }

  private rebuildVehicles() {
    this.clearVehicles()
    const validStarts = this.roadNodes
      .map((n, idx) => ({ n, idx }))
      .filter((entry) => entry.n.neighbors.length > 0)
    if (validStarts.length < 2) return

    const desired = Math.min(MAX_VEHICLES, Math.max(4, Math.floor(validStarts.length / 10)))
    const rand = seededRandom(88421 + validStarts.length)

    for (let i = 0; i < desired; i++) {
      const start = validStarts[Math.floor(rand() * validStarts.length)]
      const nextIdx = start.n.neighbors[Math.floor(rand() * start.n.neighbors.length)]
      const modelIndex = i % VEHICLE_MODEL_IDS.length
      const modelId = VEHICLE_MODEL_IDS[modelIndex]
      const template = this.vehicleTemplates.get(modelId)

      const mesh = template
        ? template.clone(true)
        : createFallbackVehicleMesh(FALLBACK_CAR_PALETTE[i % FALLBACK_CAR_PALETTE.length])

      const headlightMesh = new THREE.Mesh(this.headlightGeo, this.headlightMat)
      headlightMesh.position.set(0, 0.14, 0.3)
      headlightMesh.visible = false
      mesh.add(headlightMesh)

      const nextNode = this.roadNodes[nextIdx]
      const dx = nextNode.wx - start.n.wx
      const dz = nextNode.wz - start.n.wz
      const len = Math.hypot(dx, dz) || 1
      const dirX = dx / len
      const dirZ = dz / len

      const wx = start.n.wx - dirZ * LANE_OFFSET
      const wz = start.n.wz + dirX * LANE_OFFSET
      const heading = Math.atan2(dirX, dirZ)

      mesh.position.set(wx, ROAD_SURFACE_Y, wz)
      mesh.rotation.y = heading
      this.vehicleGroup.add(mesh)

      const maxSpeed = modelId.includes('onibus') || modelId.includes('caminhao')
        ? 0.75 + rand() * 0.30
        : 0.95 + rand() * 0.50

      this.vehicles.push({
        nodeIdx: start.idx,
        nextIdx,
        prevIdx: -1,
        progress: rand(),
        speed: maxSpeed * 0.65,
        maxSpeed,
        heading,
        wx,
        wz,
        dirX,
        dirZ,
        modelIndex,
        nightActive: i % 3 === 0,
        mesh,
        headlightMesh,
      })
    }
  }

  public step(dtSec: number) {
    if (this.disposed) return
    const dt = Math.min(0.08, Math.max(0.001, dtSec))
    this.lightTimer += dt
    this.stepCitizens(dt)
    this.stepVehicles(dt)
  }

  private stepCitizens(dt: number) {
    if (!this.citizens.length) return
    const h = this.worldHour
    const isNight = h >= 21.5 || h < 6.0
    const isMorningCommute = h >= 6.0 && h < 9.0
    const isWorkDay = h >= 9.0 && h < 17.5
    const isEveningCommute = h >= 17.5 && h < 21.5

    for (let i = 0; i < this.citizens.length; i++) {
      const c = this.citizens[i]

      // 1. Daily schedule transitions
      if (isNight && !c.nightOwl) {
        if (c.phase !== 'sleeping' && c.phase !== 'commute_home') {
          c.phase = 'commute_home'
          c.targetX = c.home.x
          c.targetZ = c.home.z
          c.visible = true
        }
      } else if (isMorningCommute) {
        if (c.phase === 'sleeping') {
          c.phase = c.isWorker ? 'commute_work' : 'stroll'
          c.x = c.home.x
          c.z = c.home.z
          const tgt = c.isWorker ? c.work : this.pickStrollTarget(c.x, c.z)
          c.targetX = tgt.x
          c.targetZ = tgt.z
          c.visible = true
        }
      } else if (isWorkDay) {
        if (c.phase === 'sleeping') {
          c.phase = c.isWorker ? 'commute_work' : 'stroll'
          c.x = c.home.x
          c.z = c.home.z
          const tgt = c.isWorker ? c.work : this.pickStrollTarget(c.x, c.z)
          c.targetX = tgt.x
          c.targetZ = tgt.z
          c.visible = true
        }
      } else if (isEveningCommute) {
        if (c.phase === 'working') {
          c.phase = 'commute_home'
          c.x = c.work.x
          c.z = c.work.z
          c.targetX = c.home.x
          c.targetZ = c.home.z
          c.visible = true
        }
      }

      // 2. Indoors states (sleeping at night or briefly working inside office)
      if (c.phase === 'sleeping') {
        c.visible = false
        continue
      }
      if (c.phase === 'working') {
        c.visible = false
        c.timer -= dt
        if (c.timer <= 0) {
          // Step out of the office for a daytime coffee/errand stroll!
          c.phase = 'stroll'
          c.x = c.work.x
          c.z = c.work.z
          const tgt = this.pickStrollTarget(c.x, c.z)
          c.targetX = tgt.x
          c.targetZ = tgt.z
          c.timer = 6 + this.rand() * 10
          c.visible = true
        }
        continue
      }

      // 3. Outdoor walking movement
      c.visible = true
      const dx = c.targetX - c.x
      const dz = c.targetZ - c.z
      const dist = Math.hypot(dx, dz)

      if (dist < 0.28) {
        if (c.phase === 'commute_home' && isNight && !c.nightOwl) {
          c.phase = 'sleeping'
          c.visible = false
          continue
        }
        if (c.phase === 'commute_work' && isWorkDay) {
          // Enter the office building for 6..15 seconds of work
          c.phase = 'working'
          c.timer = 6 + this.rand() * 9
          c.visible = false
          continue
        }
        // Pause briefly at shops/parks, then pick next destination
        c.timer -= dt
        if (c.timer <= 0) {
          if (c.isWorker && isWorkDay && this.rand() < 0.35) {
            c.phase = 'commute_work'
            c.targetX = c.work.x
            c.targetZ = c.work.z
          } else {
            c.phase = 'stroll'
            const next = this.pickStrollTarget(c.x, c.z)
            c.targetX = next.x
            c.targetZ = next.z
          }
          c.timer = 1.5 + this.rand() * 3.5
        }
        continue
      }

      const stepDist = Math.min(dist, c.speed * dt)
      c.x += (dx / dist) * stepDist
      c.z += (dz / dist) * stepDist
      c.heading = lerpAngle(c.heading, Math.atan2(dx, dz), dt * 5.5)
      c.stridePhase += dt * c.speed * 7.5
    }

    this.flushCitizenMatrices()
  }

  private flushCitizenMatrices() {
    if (!this.headInst || !this.torsoInst || !this.leftLegInst || !this.rightLegInst) return
    const d = this.dummy

    for (let i = 0; i < this.citizens.length; i++) {
      const c = this.citizens[i]
      if (!c.visible) {
        d.position.set(0, -50, 0)
        d.rotation.set(0, 0, 0)
        d.scale.set(0, 0, 0)
        d.updateMatrix()
        this.headInst.setMatrixAt(i, d.matrix)
        this.torsoInst.setMatrixAt(i, d.matrix)
        this.leftLegInst.setMatrixAt(i, d.matrix)
        this.rightLegInst.setMatrixAt(i, d.matrix)
        continue
      }

      const walkBob = Math.abs(Math.sin(c.stridePhase)) * 0.022
      const legSwing = Math.sin(c.stridePhase) * 0.36
      const cosH = Math.cos(c.heading)
      const sinH = Math.sin(c.heading)

      // Head
      d.position.set(c.x, SIDEWALK_Y + 0.37 + walkBob, c.z)
      d.rotation.set(0, c.heading, 0)
      d.scale.set(1, 1, 1)
      d.updateMatrix()
      this.headInst.setMatrixAt(i, d.matrix)

      // Torso
      d.position.set(c.x, SIDEWALK_Y + 0.22 + walkBob, c.z)
      d.rotation.set(0, c.heading, 0)
      d.updateMatrix()
      this.torsoInst.setMatrixAt(i, d.matrix)

      // Left leg
      const legSep = 0.042
      d.position.set(c.x - cosH * legSep, SIDEWALK_Y + 0.08 + walkBob * 0.4, c.z + sinH * legSep)
      d.rotation.set(legSwing, c.heading, 0)
      d.updateMatrix()
      this.leftLegInst.setMatrixAt(i, d.matrix)

      // Right leg
      d.position.set(c.x + cosH * legSep, SIDEWALK_Y + 0.08 + walkBob * 0.4, c.z - sinH * legSep)
      d.rotation.set(-legSwing, c.heading, 0)
      d.updateMatrix()
      this.rightLegInst.setMatrixAt(i, d.matrix)
    }

    this.headInst.instanceMatrix.needsUpdate = true
    this.torsoInst.instanceMatrix.needsUpdate = true
    this.leftLegInst.instanceMatrix.needsUpdate = true
    this.rightLegInst.instanceMatrix.needsUpdate = true
  }

  private stepVehicles(dt: number) {
    if (!this.vehicles.length || this.roadNodes.length < 2) return
    const isNight = this.worldHour >= 20.0 || this.worldHour < 5.5
    const isLateNight = this.worldHour >= 22.0 || this.worldHour < 5.5
    // Alternating 10-second traffic signal phase for 4-way intersections (true = N-S green, false = E-W green).
    const nsGreen = Math.floor(this.lightTimer / 10) % 2 === 0

    for (let i = 0; i < this.vehicles.length; i++) {
      const v = this.vehicles[i]
      if (isLateNight && !v.nightActive) {
        v.mesh.visible = false
        continue
      }
      v.mesh.visible = true
      v.headlightMesh.visible = isNight

      const fromNode = this.roadNodes[v.nodeIdx]
      const toNode = this.roadNodes[v.nextIdx]
      if (!fromNode || !toNode) continue

      // Check simple intersection traffic light when approaching a 4-way junction.
      let blocked = false
      if (toNode.neighbors.length >= 4 && v.progress > 0.55 && v.progress < 0.85) {
        const movingNS = Math.abs(v.dirZ) > Math.abs(v.dirX)
        if ((movingNS && !nsGreen) || (!movingNS && nsGreen)) {
          blocked = true
        }
      }

      // IDM-style car-following: slow down & stop if another vehicle is directly ahead in the same lane.
      if (!blocked) {
        for (let j = 0; j < this.vehicles.length; j++) {
          if (i === j) continue
          const other = this.vehicles[j]
          if (!other.mesh.visible) continue
          const sameDir = v.dirX * other.dirX + v.dirZ * other.dirZ
          if (sameDir < 0.65) continue
          const rx = other.wx - v.wx
          const rz = other.wz - v.wz
          if (rx * rx + rz * rz > 1.9) continue
          const forward = rx * v.dirX + rz * v.dirZ
          if (forward > 0.05 && forward < 1.35) {
            const lateral = Math.abs(rx * -v.dirZ + rz * v.dirX)
            if (lateral < 0.36) {
              blocked = true
              break
            }
          }
        }
      }

      const targetSpeed = blocked ? 0 : v.maxSpeed
      const accel = blocked ? 4.2 : 1.7
      v.speed += (targetSpeed - v.speed) * Math.min(1, dt * accel)
      if (v.speed < 0.015 && blocked) v.speed = 0

      const segLen = Math.hypot(toNode.wx - fromNode.wx, toNode.wz - fromNode.wz) || 1
      v.progress += (v.speed * dt) / segLen

      if (v.progress >= 1) {
        v.progress -= 1
        v.prevIdx = v.nodeIdx
        v.nodeIdx = v.nextIdx
        const cur = this.roadNodes[v.nodeIdx]
        const candidates = cur.neighbors.filter((nb) => nb !== v.prevIdx)
        const choices = candidates.length > 0 ? candidates : cur.neighbors
        if (choices.length > 0) {
          v.nextIdx = choices[Math.floor(this.rand() * choices.length)]
        }
      }

      const a = this.roadNodes[v.nodeIdx]
      const b = this.roadNodes[v.nextIdx]
      const dx = b.wx - a.wx
      const dz = b.wz - a.wz
      const len = Math.hypot(dx, dz) || 1
      v.dirX = dx / len
      v.dirZ = dz / len

      // Right-hand lane offset perpendicular to travel vector.
      const rightX = -v.dirZ
      const rightZ = v.dirX
      v.wx = a.wx + dx * v.progress + rightX * LANE_OFFSET
      v.wz = a.wz + dz * v.progress + rightZ * LANE_OFFSET
      v.heading = lerpAngle(v.heading, Math.atan2(v.dirX, v.dirZ), dt * 6.5)

      v.mesh.position.set(v.wx, ROAD_SURFACE_Y, v.wz)
      v.mesh.rotation.y = v.heading
    }
  }

  public dispose() {
    this.disposed = true
    this.clearCitizenMeshes()
    this.clearVehicles()
    this.headlightGeo.dispose()
    this.headlightMat.dispose()
    for (const tpl of this.vehicleTemplates.values()) {
      tpl.traverse((obj) => {
        const mesh = obj as THREE.Mesh
        if (mesh.geometry) mesh.geometry.dispose()
        if (mesh.material) {
          if (Array.isArray(mesh.material)) {
            for (const m of mesh.material) m.dispose()
          } else {
            mesh.material.dispose()
          }
        }
      })
    }
    this.vehicleTemplates.clear()
  }
}
