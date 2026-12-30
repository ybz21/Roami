import * as THREE from 'three'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { townAssetUrl } from './api'
import { tileToWorldCenterGlobal, worldToTileGlobal } from './chunk-streamer'
import {
  buildCitizenProfile,
  classifyLocalCalendarDay,
  computeNearbyAvailability,
  createTripSnapshot,
  findActiveRoutineSlot,
  isIndoorAction,
  rollRoutineDestination,
  type CalendarDayKind,
  type CitizenProfileJSON,
  type CitizenTripSnapshot,
  type ResolvedRoutineDestination,
  type TilePoint,
} from './citizen-routine-dsl'
import {
  CITIZEN_THOUGHT_COPY,
  DEFAULT_CITY_SIGNALS,
  UTILITY_SHORTAGE_THRESHOLD,
  normalizeCitySignals,
  type CitizenThoughtKey,
  type CitizenUtilityIntent,
  type CitySignals,
  type LocalizedThought,
  type NearbyAvailability,
} from './sim/citizen-utility-ai'
import { getLocalRealHour } from './sim/world-clock'
import type { BuildingInstance, RoadCell } from './types'

const MAX_CITIZENS = 90
const MAX_VEHICLES = 24
const ROAD_SURFACE_Y = 0.085
const SIDEWALK_Y = 0.075
const LANE_OFFSET = 0.21
export const SIDEWALK_OFFSET = 0.43
const ROUTINE_EVAL_INTERVAL_SEC = 2.0
const CITIZEN_PICK_RADIUS = 0.44
export const ROAD_PATH_CACHE_LIMIT = 512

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

export interface RoadGraphNode {
  x: number
  z: number
  wx: number
  wz: number
  neighbors: number[]
}

export interface Point2D {
  x: number
  z: number
}

/** Lightweight binary min-heap for A* open-set priority queue (zero object allocation per push). */
class MinScoreHeap {
  private nodes: number[] = []
  private scores: number[] = []

  public get size(): number {
    return this.nodes.length
  }

  public push(node: number, score: number) {
    let idx = this.nodes.length
    this.nodes.push(node)
    this.scores.push(score)
    while (idx > 0) {
      const parent = (idx - 1) >> 1
      if (this.scores[parent] <= score) break
      this.nodes[idx] = this.nodes[parent]
      this.scores[idx] = this.scores[parent]
      idx = parent
    }
    this.nodes[idx] = node
    this.scores[idx] = score
  }

  public pop(): number {
    const top = this.nodes[0]
    const lastNode = this.nodes.pop()!
    const lastScore = this.scores.pop()!
    const len = this.nodes.length
    if (len > 0) {
      let idx = 0
      while (true) {
        const left = (idx << 1) + 1
        const right = left + 1
        let smallest = idx
        let smallestScore = lastScore

        if (left < len && this.scores[left] < smallestScore) {
          smallest = left
          smallestScore = this.scores[left]
        }
        if (right < len && this.scores[right] < smallestScore) {
          smallest = right
        }
        if (smallest === idx) break
        this.nodes[idx] = this.nodes[smallest]
        this.scores[idx] = this.scores[smallest]
        idx = smallest
      }
      this.nodes[idx] = lastNode
      this.scores[idx] = lastScore
    }
    return top
  }
}

/** Builds a 4-neighbor road adjacency graph from RoadCell tiles. */
export function buildRoadGraphNodes(roads: readonly RoadCell[]): RoadGraphNode[] {
  const byKey = new Map<string, number>()
  const nodes: RoadGraphNode[] = []

  for (const r of roads) {
    const key = `${r.x},${r.z}`
    if (byKey.has(key)) continue
    const wp = tileToWorldCenterGlobal(r.x, r.z)
    byKey.set(key, nodes.length)
    nodes.push({ x: r.x, z: r.z, wx: wp.x, wz: wp.z, neighbors: [] })
  }

  const dirs = [
    [1, 0],
    [-1, 0],
    [0, 1],
    [0, -1],
  ] as const
  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i]
    for (const [dx, dz] of dirs) {
      const nb = byKey.get(`${n.x + dx},${n.z + dz}`)
      if (nb !== undefined) n.neighbors.push(nb)
    }
  }
  return nodes
}

/**
 * Pure Manhattan-heuristic A* shortest path on the road adjacency graph.
 * Returns ordered road-node indices [startIdx, ..., endIdx], or null when disconnected.
 */
export function computeRoadPathAStar(
  nodes: readonly RoadGraphNode[],
  startIdx: number,
  endIdx: number,
): number[] | null {
  const count = nodes.length
  if (startIdx < 0 || endIdx < 0 || startIdx >= count || endIdx >= count) return null
  if (startIdx === endIdx) return [startIdx]

  const INF = 0x3fffffff
  const gScore = new Int32Array(count)
  gScore.fill(INF)
  const cameFrom = new Int32Array(count)
  cameFrom.fill(-1)
  const closed = new Uint8Array(count)

  const goal = nodes[endIdx]
  const start = nodes[startIdx]
  const heap = new MinScoreHeap()

  gScore[startIdx] = 0
  heap.push(startIdx, Math.abs(start.x - goal.x) + Math.abs(start.z - goal.z))

  while (heap.size > 0) {
    const current = heap.pop()
    if (closed[current]) continue
    if (current === endIdx) {
      const path: number[] = []
      let cur = endIdx
      while (cur !== -1) {
        path.push(cur)
        cur = cameFrom[cur]
      }
      path.reverse()
      return path
    }
    closed[current] = 1
    const nextG = gScore[current] + 1
    const neighbors = nodes[current].neighbors

    for (let i = 0; i < neighbors.length; i++) {
      const nb = neighbors[i]
      if (closed[nb]) continue
      if (nextG < gScore[nb]) {
        gScore[nb] = nextG
        cameFrom[nb] = current
        const nbNode = nodes[nb]
        const h = Math.abs(nbNode.x - goal.x) + Math.abs(nbNode.z - goal.z)
        heap.push(nb, nextG + h)
      }
    }
  }

  return null
}

/** Converts an A* road-node sequence into sidewalk waypoints with ±0.43 lateral curb offset and clean 90° turns. */
export function buildSidewalkWaypointsFromNodes(
  nodes: readonly RoadGraphNode[],
  nodePath: readonly number[],
  sideSign: 1 | -1,
  destDoor?: Point2D,
): Point2D[] {
  if (nodePath.length === 0) return destDoor ? [destDoor] : []
  const waypoints: Point2D[] = []

  if (nodePath.length === 1) {
    const n = nodes[nodePath[0]]
    waypoints.push({
      x: n.wx + sideSign * SIDEWALK_OFFSET,
      z: n.wz + sideSign * SIDEWALK_OFFSET,
    })
  } else {
    const last = nodePath.length - 1
    for (let i = 0; i <= last; i++) {
      const cur = nodes[nodePath[i]]
      let ox = 0
      let oz = 0
      if (i === 0) {
        const next = nodes[nodePath[1]]
        const dx = Math.sign(next.x - cur.x)
        const dz = Math.sign(next.z - cur.z)
        ox = -dz * sideSign * SIDEWALK_OFFSET
        oz = dx * sideSign * SIDEWALK_OFFSET
      } else if (i === last) {
        const prev = nodes[nodePath[last - 1]]
        const dx = Math.sign(cur.x - prev.x)
        const dz = Math.sign(cur.z - prev.z)
        ox = -dz * sideSign * SIDEWALK_OFFSET
        oz = dx * sideSign * SIDEWALK_OFFSET
      } else {
        const prev = nodes[nodePath[i - 1]]
        const next = nodes[nodePath[i + 1]]
        const inX = Math.sign(cur.x - prev.x)
        const inZ = Math.sign(cur.z - prev.z)
        const outX = Math.sign(next.x - cur.x)
        const outZ = Math.sign(next.z - cur.z)
        if (inX === outX && inZ === outZ) {
          ox = -inZ * sideSign * SIDEWALK_OFFSET
          oz = inX * sideSign * SIDEWALK_OFFSET
        } else if (inX * outX + inZ * outZ === 0) {
          // Exact sidewalk curb corner intersection inside the road tile.
          ox = (-inZ - outZ) * sideSign * SIDEWALK_OFFSET
          oz = (inX + outX) * sideSign * SIDEWALK_OFFSET
        } else {
          ox = -outZ * sideSign * SIDEWALK_OFFSET
          oz = outX * sideSign * SIDEWALK_OFFSET
        }
      }
      waypoints.push({ x: cur.wx + ox, z: cur.wz + oz })
    }
  }

  if (destDoor) {
    const endNode = nodes[nodePath[nodePath.length - 1]]
    const doorDist = Math.hypot(destDoor.x - endNode.wx, destDoor.z - endNode.wz)
    // Only step off the sidewalk onto the building entrance when the building actually fronts this road tile.
    if (doorDist > 0.2 && doorDist <= 3.6) {
      waypoints.push(destDoor)
    }
  }

  return waypoints
}

/**
 * Road-network A* pathfinder with nearest-road snapping and a bounded LRU cache (default 512 entries).
 * Cache is cleared automatically whenever the road graph changes.
 */
export class RoadPathfinder {
  private nodes: RoadGraphNode[] = []
  private cache = new Map<string, number[] | null>()
  private readonly maxCacheSize: number

  constructor(maxCacheSize = ROAD_PATH_CACHE_LIMIT) {
    this.maxCacheSize = Math.max(1, maxCacheSize)
  }

  public setGraph(nodes: RoadGraphNode[]) {
    this.nodes = nodes
    this.cache.clear()
  }

  public getCacheSize(): number {
    return this.cache.size
  }

  public findNearestNodeIndex(wx: number, wz: number): number {
    let bestIdx = -1
    let bestDistSq = Infinity
    for (let i = 0; i < this.nodes.length; i++) {
      const n = this.nodes[i]
      const dx = n.wx - wx
      const dz = n.wz - wz
      const dSq = dx * dx + dz * dz
      if (dSq < bestDistSq) {
        bestDistSq = dSq
        bestIdx = i
      }
    }
    return bestIdx
  }

  public findNodePath(startIdx: number, endIdx: number): number[] | null {
    if (this.nodes.length === 0 || startIdx < 0 || endIdx < 0) return null
    const key = `${startIdx}_${endIdx}`
    if (this.cache.has(key)) {
      const cached = this.cache.get(key) ?? null
      // Refresh LRU recency.
      this.cache.delete(key)
      this.cache.set(key, cached)
      return cached
    }

    const computed = computeRoadPathAStar(this.nodes, startIdx, endIdx)
    if (this.cache.size >= this.maxCacheSize) {
      const oldestKey = this.cache.keys().next().value
      if (oldestKey !== undefined) this.cache.delete(oldestKey)
    }
    this.cache.set(key, computed)
    return computed
  }

  public planSidewalkRoute(
    fromX: number,
    fromZ: number,
    destDoor: Point2D,
    sideSign: 1 | -1,
  ): { waypoints: Point2D[]; nodePath: number[] | null } {
    if (this.nodes.length === 0) {
      return { waypoints: [destDoor], nodePath: null }
    }
    const startIdx = this.findNearestNodeIndex(fromX, fromZ)
    const endIdx = this.findNearestNodeIndex(destDoor.x, destDoor.z)
    const nodePath = this.findNodePath(startIdx, endIdx)
    if (!nodePath) {
      // Graceful fallback when start and destination lie on disconnected road components.
      return { waypoints: [destDoor], nodePath: null }
    }
    return {
      waypoints: buildSidewalkWaypointsFromNodes(this.nodes, nodePath, sideSign, destDoor),
      nodePath,
    }
  }
}

export interface CitizenSelection {
  profile: CitizenProfileJSON
  trip: CitizenTripSnapshot
  worldPos: { x: number; y: number; z: number }
  indoors: boolean
  intent: CitizenUtilityIntent
  thoughtKey: CitizenThoughtKey
  thought: LocalizedThought
  intentScore: number
  cityReactive: boolean
}

export interface CitizenRayHit {
  selection: CitizenSelection
  distance: number
}

interface CitizenAgent {
  profile: CitizenProfileJSON
  trip: CitizenTripSnapshot
  slotKey: string
  signalVersion: number
  intent: CitizenUtilityIntent
  thoughtKey: CitizenThoughtKey
  thought: LocalizedThought
  intentScore: number
  cityReactive: boolean
  drawCounter: number
  sideSign: 1 | -1
  x: number
  z: number
  waypoints: Point2D[]
  waypointIdx: number
  heading: number
  speed: number
  stridePhase: number
  dwellTimer: number
  indoors: boolean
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
 * - Population-scaled low-poly citizens driven by CitizenProfileJSON + CalendarDayKind + worldHour (<=90, 4 InstancedMeshes, 0 castShadow),
 *   walking strictly along A* road-network sidewalk sequences with 512-entry LRU path caching.
 * - Real 3D GLB vehicles following a right-hand dual-lane road graph with intersection turns, traffic light pauses, IDM car-following, and night headlights.
 */
export class LivingWorldController {
  public readonly group = new THREE.Group()

  private citizenGroup = new THREE.Group()
  private vehicleGroup = new THREE.Group()
  private loader = new GLTFLoader()
  private vehicleTemplates = new Map<string, THREE.Group>()
  private templatesLoading = false

  private roadNodes: RoadGraphNode[] = []
  private roadTilePoints: TilePoint[] = []
  private sidewalkPoints: Point2D[] = []
  private roadPathfinder = new RoadPathfinder(ROAD_PATH_CACHE_LIMIT)
  private placements: BuildingInstance[] = []

  private citizens: CitizenAgent[] = []
  private vehicles: VehicleAgent[] = []
  private population = 0
  private worldHour = getLocalRealHour()
  private calendarKind: CalendarDayKind = classifyLocalCalendarDay()
  private dayOfWeek = new Date().getDay()
  private citySignals: CitySignals = { ...DEFAULT_CITY_SIGNALS }
  private citySignalVersion = 0
  private nearbyAvailability: NearbyAvailability = {
    waterfront: false,
    cafe: false,
    plaza: false,
    backupHub: false,
  }
  private routineEvalAccum = 0
  private lightTimer = 0
  private disposed = false

  // Shared citizen InstancedMeshes (4 draw calls for up to 90 animated citizens, castShadow disabled).
  private headInst: THREE.InstancedMesh | null = null
  private torsoInst: THREE.InstancedMesh | null = null
  private leftLegInst: THREE.InstancedMesh | null = null
  private rightLegInst: THREE.InstancedMesh | null = null
  private citizenGeos: THREE.BufferGeometry[] = []
  private citizenMats: THREE.Material[] = []

  private headlightGeo = new THREE.BoxGeometry(0.24, 0.05, 0.06)
  private headlightMat = new THREE.MeshBasicMaterial({ color: 0xfff3b0 })
  private dummy = new THREE.Object3D()
  private pickPoint = new THREE.Vector3()
  private pickClosest = new THREE.Vector3()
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
    if (!Number.isFinite(hour)) return
    this.worldHour = ((hour % 24) + 24) % 24
  }

  public setCalendarKind(kind: CalendarDayKind) {
    if (this.calendarKind === kind) return
    this.calendarKind = kind
    // Trigger re-evaluation on the next routine tick.
    this.routineEvalAccum = ROUTINE_EVAL_INTERVAL_SEC
  }

  public getCalendarKind(): CalendarDayKind {
    return this.calendarKind
  }

  public setDayOfWeek(dayOfWeek: number) {
    if (!Number.isFinite(dayOfWeek)) return
    const next = ((Math.trunc(dayOfWeek) % 7) + 7) % 7
    if (this.dayOfWeek === next) return
    this.dayOfWeek = next
    this.routineEvalAccum = ROUTINE_EVAL_INTERVAL_SEC
  }

  /** Feeds live city utility supply/demand ratios and livability into citizen Utility AI without UI coupling. */
  public setCitySignals(signals: Partial<CitySignals>) {
    const prev = this.citySignals
    const next = normalizeCitySignals({ ...prev, ...signals })

    const crossedThreshold = (a: number, b: number) =>
      (a < UTILITY_SHORTAGE_THRESHOLD) !== (b < UTILITY_SHORTAGE_THRESHOLD)

    const significantShift =
      crossedThreshold(prev.powerRatio, next.powerRatio)
      || crossedThreshold(prev.computeRatio, next.computeRatio)
      || crossedThreshold(prev.commsRatio, next.commsRatio)
      || crossedThreshold(prev.waterRatio, next.waterRatio)
      || Math.abs(prev.powerRatio - next.powerRatio) >= 0.08
      || Math.abs(prev.computeRatio - next.computeRatio) >= 0.08
      || Math.abs(prev.commsRatio - next.commsRatio) >= 0.08
      || Math.abs(prev.waterRatio - next.waterRatio) >= 0.08
      || Math.abs(prev.livability - next.livability) >= 10

    this.citySignals = next
    if (significantShift) {
      this.citySignalVersion += 1
      this.routineEvalAccum = ROUTINE_EVAL_INTERVAL_SEC
    }
  }

  public getCitySignals(): CitySignals {
    return { ...this.citySignals }
  }

  public getRoadPathCacheSize(): number {
    return this.roadPathfinder.getCacheSize()
  }

  public setPopulation(population: number) {
    const next = Math.max(0, Math.round(population))
    if (Math.abs(next - this.population) < 8 && this.citizens.length > 0) return
    this.population = next
    this.rebuildCitizens()
  }

  public syncWorld(roads: RoadCell[], placements: BuildingInstance[]) {
    this.placements = placements
    this.nearbyAvailability = computeNearbyAvailability(placements)
    this.buildRoadGraph(roads)
    this.rebuildVehicles()
    this.rebuildCitizens()
  }

  private buildRoadGraph(roads: RoadCell[]) {
    const nodes = buildRoadGraphNodes(roads)
    const tilePoints: TilePoint[] = []
    const sidewalks: Point2D[] = []

    for (const n of nodes) {
      tilePoints.push({ x: n.x, z: n.z })
      sidewalks.push({ x: n.wx + SIDEWALK_OFFSET, z: n.wz + SIDEWALK_OFFSET })
      sidewalks.push({ x: n.wx - SIDEWALK_OFFSET, z: n.wz - SIDEWALK_OFFSET })
    }

    this.roadNodes = nodes
    this.roadTilePoints = tilePoints
    this.sidewalkPoints = sidewalks
    // Road graph changed: update pathfinder graph and flush cached A* paths.
    this.roadPathfinder.setGraph(nodes)
  }

  private computeTargetCitizenCount(): number {
    if (this.sidewalkPoints.length === 0 && this.placements.length === 0) {
      return 0
    }
    if (this.population <= 0) {
      const base = Math.max(8, this.placements.length * 3)
      return Math.min(36, base)
    }
    // Smooth sub-linear scaling so small towns feel lively and metropolises stay 60 FPS.
    return Math.min(MAX_CITIZENS, Math.max(12, Math.round(10 + Math.sqrt(this.population) * 1.45)))
  }

  private tileToDoorWorld(tileX: number, tileZ: number, hasBuilding: boolean): Point2D {
    const wp = tileToWorldCenterGlobal(tileX, tileZ)
    const offset = hasBuilding ? 0.38 : SIDEWALK_OFFSET
    return { x: wp.x + offset, z: wp.z + offset }
  }

  private assignTripFromResolved(
    agent: CitizenAgent,
    resolved: ResolvedRoutineDestination,
    originTile: TilePoint,
  ) {
    const destWorld = this.tileToDoorWorld(resolved.x, resolved.z, Boolean(resolved.buildingId))
    agent.trip = createTripSnapshot({
      fromX: originTile.x,
      fromZ: originTile.z,
      resolved,
      calendarKind: this.calendarKind,
      startedAtHour: this.worldHour,
    })
    agent.slotKey = `${this.calendarKind}:${resolved.slotIndex}`
    agent.signalVersion = this.citySignalVersion
    agent.intent = resolved.intent ?? 'plaza_gather'
    agent.thoughtKey = resolved.thoughtKey ?? 'town.citizen.thought.plazaGather'
    agent.thought = resolved.thought ?? CITIZEN_THOUGHT_COPY[agent.thoughtKey]
    agent.intentScore = resolved.intentScore ?? 0.5
    agent.cityReactive = Boolean(resolved.cityReactive)
    // Compute A* road-network path once on trip transition (zero per-frame pathfinding cost).
    const planned = this.roadPathfinder.planSidewalkRoute(agent.x, agent.z, destWorld, agent.sideSign)
    agent.waypoints = planned.waypoints
    agent.waypointIdx = 0
    agent.indoors = false
    agent.visible = true
    const first = agent.waypoints[0]
    if (first && Math.hypot(first.x - agent.x, first.z - agent.z) > 0.05) {
      agent.heading = Math.atan2(first.x - agent.x, first.z - agent.z)
    }
  }

  private currentTileFor(x: number, z: number, fallback: TilePoint): TilePoint {
    const tile = worldToTileGlobal(x, z)
    return tile ? { x: tile.gx, z: tile.gz } : fallback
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
    this.routineEvalAccum = 0

    const count = this.computeTargetCitizenCount()
    if (count <= 0) return

    this.rand = seededRandom(20261230 + count * 17)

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

    for (const inst of [this.headInst, this.torsoInst, this.leftLegInst, this.rightLegInst]) {
      inst.castShadow = false
      inst.receiveShadow = false
    }

    const col = new THREE.Color()

    for (let i = 0; i < count; i++) {
      const profile = buildCitizenProfile({
        index: i,
        placements: this.placements,
        sidewalkFallbackTiles: this.roadTilePoints,
        seed: 20261230,
      })

      const sideSign: 1 | -1 = i % 2 === 0 ? 1 : -1
      const homeWorld = this.tileToDoorWorld(profile.home.x, profile.home.z, Boolean(profile.home.buildingId))
      const resolved = rollRoutineDestination({
        profile,
        calendarKind: this.calendarKind,
        worldHour: this.worldHour,
        placements: this.placements,
        sidewalkFallbackTiles: this.roadTilePoints,
        originTile: { x: profile.home.x, z: profile.home.z },
        drawSeed: 0,
        citySignals: this.citySignals,
        nearbyAvailability: this.nearbyAvailability,
        dayOfWeek: this.dayOfWeek,
      })

      const destWorld = this.tileToDoorWorld(resolved.x, resolved.z, Boolean(resolved.buildingId))
      const isSleepingNow = resolved.action === 'sleep' && Boolean(profile.home.buildingId)

      let startX = homeWorld.x
      let startZ = homeWorld.z
      let indoors = false
      let dwellTimer = 2 + this.rand() * 5
      let waypoints: Point2D[] = [destWorld]
      let waypointIdx = 0

      if (isSleepingNow) {
        indoors = true
        dwellTimer = 10 + this.rand() * 12
      } else if (resolved.action === 'work' && Boolean(resolved.buildingId) && this.rand() < 0.45) {
        // Part of the workforce is already inside offices; the rest are actively walking streets.
        startX = destWorld.x
        startZ = destWorld.z
        indoors = true
        dwellTimer = 6 + this.rand() * 10
      } else {
        // Plan an A* sidewalk route from home (or a road node) to the rolled destination and spawn along it.
        const seedOrigin = this.sidewalkPoints.length > 0 && this.rand() < 0.55
          ? this.sidewalkPoints[Math.floor(this.rand() * this.sidewalkPoints.length)]
          : homeWorld
        const planned = this.roadPathfinder.planSidewalkRoute(seedOrigin.x, seedOrigin.z, destWorld, sideSign)
        waypoints = planned.waypoints
        if (waypoints.length >= 2) {
          const spawnIdx = Math.floor(this.rand() * Math.max(1, waypoints.length - 1))
          startX = waypoints[spawnIdx].x
          startZ = waypoints[spawnIdx].z
          waypointIdx = Math.min(waypoints.length - 1, spawnIdx + 1)
        } else {
          startX = seedOrigin.x
          startZ = seedOrigin.z
          waypointIdx = 0
        }
      }

      const startTile = this.currentTileFor(startX, startZ, { x: profile.home.x, z: profile.home.z })
      const firstWp = waypoints[waypointIdx] ?? destWorld
      const trip = createTripSnapshot({
        fromX: startTile.x,
        fromZ: startTile.z,
        resolved,
        calendarKind: this.calendarKind,
        startedAtHour: this.worldHour,
      })

      const resolvedThoughtKey: CitizenThoughtKey = resolved.thoughtKey ?? 'town.citizen.thought.plazaGather'
      this.citizens.push({
        profile,
        trip,
        slotKey: `${this.calendarKind}:${resolved.slotIndex}`,
        signalVersion: this.citySignalVersion,
        intent: resolved.intent ?? 'plaza_gather',
        thoughtKey: resolvedThoughtKey,
        thought: resolved.thought ?? CITIZEN_THOUGHT_COPY[resolvedThoughtKey],
        intentScore: resolved.intentScore ?? 0.5,
        cityReactive: Boolean(resolved.cityReactive),
        drawCounter: 0,
        sideSign,
        x: startX,
        z: startZ,
        waypoints,
        waypointIdx,
        heading: Math.atan2(firstWp.x - startX, firstWp.z - startZ),
        speed: 0.30 + this.rand() * 0.18,
        stridePhase: this.rand() * Math.PI * 2,
        dwellTimer,
        indoors,
        visible: !indoors,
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

    this.routineEvalAccum += dt
    const evaluateRoutine = this.routineEvalAccum >= ROUTINE_EVAL_INTERVAL_SEC
    if (evaluateRoutine) {
      this.routineEvalAccum -= ROUTINE_EVAL_INTERVAL_SEC
      if (this.routineEvalAccum > ROUTINE_EVAL_INTERVAL_SEC) {
        this.routineEvalAccum = 0
      }
    }

    for (let i = 0; i < this.citizens.length; i++) {
      const c = this.citizens[i]

      // 1. Low-frequency (every 2s) routine + Utility AI evaluation against CitizenProfileJSON & live city signals.
      if (evaluateRoutine) {
        const { slotIndex } = findActiveRoutineSlot(c.profile, this.calendarKind, this.worldHour)
        const nextSlotKey = `${this.calendarKind}:${slotIndex}`
        const slotChanged = nextSlotKey !== c.slotKey
        const signalChanged = c.signalVersion !== this.citySignalVersion

        if (slotChanged || signalChanged) {
          c.drawCounter += 1
          const originTile = this.currentTileFor(c.x, c.z, { x: c.profile.home.x, z: c.profile.home.z })
          const resolved = rollRoutineDestination({
            profile: c.profile,
            calendarKind: this.calendarKind,
            worldHour: this.worldHour,
            placements: this.placements,
            sidewalkFallbackTiles: this.roadTilePoints,
            originTile,
            drawSeed: c.drawCounter,
            citySignals: this.citySignals,
            nearbyAvailability: this.nearbyAvailability,
            currentIntent: c.intent,
            dayOfWeek: this.dayOfWeek,
          })
          c.signalVersion = this.citySignalVersion
          if (slotChanged || resolved.intent !== c.intent || Boolean(resolved.cityReactive) !== c.cityReactive) {
            this.assignTripFromResolved(c, resolved, originTile)
            c.dwellTimer = 4 + this.rand() * 8
          }
        }
      }

      // 2. Indoors dwell (sleeping at home, working in office, dining/shopping inside building).
      if (c.indoors) {
        c.visible = false
        // Sleeping citizens remain indoors until the routine slot transitions out of sleep.
        if (c.trip.action === 'sleep') continue

        c.dwellTimer -= dt
        if (c.dwellTimer <= 0 && evaluateRoutine) {
          c.drawCounter += 1
          const originTile = this.currentTileFor(c.x, c.z, { x: c.trip.toX, z: c.trip.toZ })
          const resolved = rollRoutineDestination({
            profile: c.profile,
            calendarKind: this.calendarKind,
            worldHour: this.worldHour,
            placements: this.placements,
            sidewalkFallbackTiles: this.roadTilePoints,
            originTile,
            drawSeed: c.drawCounter,
            citySignals: this.citySignals,
            nearbyAvailability: this.nearbyAvailability,
            currentIntent: c.intent,
            dayOfWeek: this.dayOfWeek,
          })
          this.assignTripFromResolved(c, resolved, originTile)
          c.dwellTimer = 4 + this.rand() * 7
        }
        continue
      }

      // 3. Outdoor movement strictly along precomputed A* road-network sidewalk waypoints.
      c.visible = true
      const target = c.waypoints[c.waypointIdx]
      if (!target) {
        c.dwellTimer -= dt
        if (c.dwellTimer <= 0 && evaluateRoutine) {
          c.drawCounter += 1
          const originTile = this.currentTileFor(c.x, c.z, { x: c.trip.toX, z: c.trip.toZ })
          const resolved = rollRoutineDestination({
            profile: c.profile,
            calendarKind: this.calendarKind,
            worldHour: this.worldHour,
            placements: this.placements,
            sidewalkFallbackTiles: this.roadTilePoints,
            originTile,
            drawSeed: c.drawCounter,
            citySignals: this.citySignals,
            nearbyAvailability: this.nearbyAvailability,
            currentIntent: c.intent,
            dayOfWeek: this.dayOfWeek,
          })
          this.assignTripFromResolved(c, resolved, originTile)
          c.dwellTimer = 3 + this.rand() * 6
        }
        continue
      }

      const dx = target.x - c.x
      const dz = target.z - c.z
      const dist = Math.hypot(dx, dz)

      if (dist < 0.22) {
        if (c.waypointIdx < c.waypoints.length - 1) {
          c.waypointIdx += 1
          continue
        }
        // Reached final destination!
        if (isIndoorAction(c.trip.action) && Boolean(c.trip.destBuildingId)) {
          c.indoors = true
          c.visible = false
          c.dwellTimer = c.trip.action === 'work' ? 8 + this.rand() * 10 : 5 + this.rand() * 7
        } else {
          // Outdoor destination (plaza/waterfront/park/stroll): linger briefly then re-roll on next 2s check.
          c.waypointIdx = c.waypoints.length
          c.dwellTimer = 3 + this.rand() * 5
        }
        continue
      }

      const stepDist = Math.min(dist, c.speed * dt)
      c.x += (dx / dist) * stepDist
      c.z += (dz / dist) * stepDist
      c.heading = lerpAngle(c.heading, Math.atan2(dx, dz), dt * 6.0)
      c.stridePhase += dt * c.speed * 7.5
    }

    this.flushCitizenMatrices()
  }

  private toSelection(c: CitizenAgent): CitizenSelection {
    return {
      profile: c.profile,
      trip: { ...c.trip },
      worldPos: { x: c.x, y: SIDEWALK_Y + 0.24, z: c.z },
      indoors: c.indoors,
      intent: c.intent,
      thoughtKey: c.thoughtKey,
      thought: c.thought,
      intentScore: c.intentScore,
      cityReactive: c.cityReactive,
    }
  }

  /** Lightweight ray-sphere picking across visible citizens (<= 90 pure-math point checks, zero allocation). */
  public pickCitizenHitAtRay(ray: THREE.Ray, radius = CITIZEN_PICK_RADIUS): CitizenRayHit | null {
    const radiusSq = radius * radius
    let bestIdx = -1
    let bestOriginDistSq = Infinity

    for (let i = 0; i < this.citizens.length; i++) {
      const c = this.citizens[i]
      if (!c.visible) continue
      this.pickPoint.set(c.x, SIDEWALK_Y + 0.24, c.z)
      const distSq = ray.distanceSqToPoint(this.pickPoint)
      if (distSq > radiusSq) continue

      // Ignore citizens behind the ray origin.
      ray.closestPointToPoint(this.pickPoint, this.pickClosest)
      const forwardDot =
        (this.pickClosest.x - ray.origin.x) * ray.direction.x
        + (this.pickClosest.y - ray.origin.y) * ray.direction.y
        + (this.pickClosest.z - ray.origin.z) * ray.direction.z
      if (forwardDot < 0) continue

      const originDistSq = ray.origin.distanceToSquared(this.pickPoint)
      if (originDistSq < bestOriginDistSq) {
        bestOriginDistSq = originDistSq
        bestIdx = i
      }
    }

    if (bestIdx < 0) return null
    return {
      selection: this.toSelection(this.citizens[bestIdx]),
      distance: Math.sqrt(bestOriginDistSq),
    }
  }

  public pickCitizenAtRay(ray: THREE.Ray, radius = CITIZEN_PICK_RADIUS): CitizenSelection | null {
    return this.pickCitizenHitAtRay(ray, radius)?.selection ?? null
  }

  public getCitizenById(id: string): CitizenSelection | null {
    for (let i = 0; i < this.citizens.length; i++) {
      if (this.citizens[i].profile.id === id) {
        return this.toSelection(this.citizens[i])
      }
    }
    return null
  }

  public getCitizenCount(): number {
    return this.citizens.length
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
