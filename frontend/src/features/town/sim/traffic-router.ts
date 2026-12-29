import {
  MAX_ACTIVE_VEHICLES,
  SIM_CHUNK_SIZE,
  SIM_WORLD_SIZE,
  TRAFFIC_STRIDE,
  VEHICLE_KINDS,
  createSeededRng,
  type ChunkCoord,
  type MacroTrafficStats,
  type SimRoadInput,
  type SimWorldSnapshot,
} from './sim-protocol'

const DX = [1, -1, 0, 0]
const DZ = [0, 0, 1, -1]
const MAX_PATH_CACHE = 512

export interface ActiveChunkBounds {
  minCx: number
  maxCx: number
  minCz: number
  maxCz: number
  minX: number
  maxX: number
  minZ: number
  maxZ: number
}

interface ActiveVehicle {
  id: number
  kindIdx: number
  path: Int32Array
  segIndex: number
  progress: number
  speedTilesPerSec: number
  /** Continuous grid-space X in [0, worldSize). Center of tile gx is gx + 0.5. */
  x: number
  /** Continuous grid-space Z in [0, worldSize). Center of tile gz is gz + 0.5. */
  z: number
  /** Heading in radians (Math.atan2(dz, dx)). */
  heading: number
}

interface HeapNode {
  idx: number
  f: number
}

class MinHeap {
  private items: HeapNode[] = []

  get size(): number {
    return this.items.length
  }

  push(node: HeapNode): void {
    this.items.push(node)
    let i = this.items.length - 1
    while (i > 0) {
      const p = (i - 1) >> 1
      if (this.items[p].f <= this.items[i].f) break
      const tmp = this.items[p]
      this.items[p] = this.items[i]
      this.items[i] = tmp
      i = p
    }
  }

  pop(): HeapNode | undefined {
    const n = this.items.length
    if (n === 0) return undefined
    const top = this.items[0]
    const last = this.items.pop()!
    if (n > 1) {
      this.items[0] = last
      let i = 0
      const len = this.items.length
      while (true) {
        const l = i * 2 + 1
        const r = l + 1
        let smallest = i
        if (l < len && this.items[l].f < this.items[smallest].f) smallest = l
        if (r < len && this.items[r].f < this.items[smallest].f) smallest = r
        if (smallest === i) break
        const tmp = this.items[i]
        this.items[i] = this.items[smallest]
        this.items[smallest] = tmp
        i = smallest
      }
    }
    return top
  }
}

export function getActiveChunkBounds(
  focus: ChunkCoord,
  worldSize = SIM_WORLD_SIZE,
  chunkSize = SIM_CHUNK_SIZE,
): ActiveChunkBounds {
  const chunksPerAxis = Math.max(1, Math.floor(worldSize / chunkSize))
  const clampedCx = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(focus.cx)))
  const clampedCz = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(focus.cz)))
  const minCx = Math.max(0, clampedCx - 1)
  const maxCx = Math.min(chunksPerAxis - 1, clampedCx + 1)
  const minCz = Math.max(0, clampedCz - 1)
  const maxCz = Math.min(chunksPerAxis - 1, clampedCz + 1)
  return {
    minCx,
    maxCx,
    minCz,
    maxCz,
    minX: minCx * chunkSize,
    maxX: (maxCx + 1) * chunkSize - 1,
    minZ: minCz * chunkSize,
    maxZ: (maxCz + 1) * chunkSize - 1,
  }
}

function roadTraversalCost(kind?: SimRoadInput['kind']): number {
  if (kind === 'dirt') return 1.35
  if (kind === 'bridge') return 1.05
  return 1.0
}

/**
 * Hierarchical traffic router:
 * - Runs A* pathfinding (with path cache) strictly inside the camera's 3x3 active chunk window.
 * - Hard-caps active visual vehicles at MAX_ACTIVE_VEHICLES (32).
 * - Computes pure-math macro OD & congestion statistics for all 64 chunks (< 1ms/tick).
 */
export class TrafficRouter {
  private worldSize: number
  private chunkSize: number
  private focusChunk: ChunkCoord
  private rng: () => number

  /** 0 = not road, 1 = asphalt, 2 = bridge, 3 = dirt */
  private roadCodeGrid: Uint8Array
  private activeRoadIndices: number[] = []
  private pathCache = new Map<string, Int32Array | null>()
  private vehicles: ActiveVehicle[] = []
  private nextVehicleId = 1

  private trafficGrid: Uint8Array
  private macroStats: MacroTrafficStats = {
    activeVehicles: 0,
    activeChunkTrips: 0,
    distantChunkTrips: 0,
    totalDailyCommuters: 0,
    avgCongestion: 0,
    activeDistricts: 0,
  }

  constructor(opts: { seed: number; worldSize?: number; chunkSize?: number; focusChunk?: ChunkCoord }) {
    this.worldSize = opts.worldSize || SIM_WORLD_SIZE
    this.chunkSize = opts.chunkSize || SIM_CHUNK_SIZE
    this.focusChunk = opts.focusChunk ?? { cx: 3, cz: 3 }
    this.rng = createSeededRng((opts.seed ^ 0x9e3779b9) >>> 0)
    this.roadCodeGrid = new Uint8Array(this.worldSize * this.worldSize)
    this.trafficGrid = new Uint8Array(this.worldSize * this.worldSize)
  }

  getFocusChunk(): ChunkCoord {
    return { ...this.focusChunk }
  }

  getActiveVehicleCount(): number {
    return this.vehicles.length
  }

  getPathCacheSize(): number {
    return this.pathCache.size
  }

  getMacroStats(): MacroTrafficStats {
    return { ...this.macroStats }
  }

  getTrafficGrid(): Uint8Array {
    return this.trafficGrid
  }

  setFocusChunk(cx: number, cz: number, snapshot?: SimWorldSnapshot): void {
    if (this.focusChunk.cx === cx && this.focusChunk.cz === cz) return
    this.focusChunk = { cx, cz }
    this.pathCache.clear()
    if (snapshot) {
      this.syncWorld(snapshot)
    } else {
      this.rebuildActiveRoads()
      this.pruneOutOfBoundsVehicles()
    }
  }

  /** Rebuild road index, active 3x3 window roads, macro OD stats, and adjust vehicle count. */
  syncWorld(snapshot: SimWorldSnapshot): MacroTrafficStats {
    const size = snapshot.mapSize || SIM_WORLD_SIZE
    if (size !== this.worldSize) {
      this.worldSize = size
      this.roadCodeGrid = new Uint8Array(size * size)
      this.trafficGrid = new Uint8Array(size * size)
    }
    this.chunkSize = snapshot.chunkSize || SIM_CHUNK_SIZE

    this.roadCodeGrid.fill(0)
    for (const r of snapshot.roads) {
      if (r.x < 0 || r.z < 0 || r.x >= size || r.z >= size) continue
      const code = r.kind === 'dirt' ? 3 : r.kind === 'bridge' ? 2 : 1
      this.roadCodeGrid[r.z * size + r.x] = code
    }

    this.pathCache.clear()
    this.rebuildActiveRoads()
    this.pruneOutOfBoundsVehicles()

    // Pure-math macro OD & congestion across all 64 chunks
    this.computeMacroStats(snapshot)

    // Adjust active vehicle pool (strictly <= 32)
    const targetCount = this.computeTargetVehicleCount(snapshot)
    while (this.vehicles.length > targetCount) {
      this.vehicles.pop()
    }
    let spawnAttempts = 0
    while (this.vehicles.length < targetCount && spawnAttempts < targetCount * 3) {
      spawnAttempts++
      const spawned = this.spawnVehicle()
      if (!spawned) break
    }
    this.macroStats.activeVehicles = this.vehicles.length
    return this.getMacroStats()
  }

  private rebuildActiveRoads(): void {
    const bounds = getActiveChunkBounds(this.focusChunk, this.worldSize, this.chunkSize)
    const list: number[] = []
    for (let z = bounds.minZ; z <= bounds.maxZ; z++) {
      const row = z * this.worldSize
      for (let x = bounds.minX; x <= bounds.maxX; x++) {
        const idx = row + x
        if (this.roadCodeGrid[idx] !== 0) {
          list.push(idx)
        }
      }
    }
    this.activeRoadIndices = list
  }

  private pruneOutOfBoundsVehicles(): void {
    const bounds = getActiveChunkBounds(this.focusChunk, this.worldSize, this.chunkSize)
    this.vehicles = this.vehicles.filter((v) => {
      const gx = Math.floor(v.x)
      const gz = Math.floor(v.z)
      if (
        gx < bounds.minX ||
        gx > bounds.maxX ||
        gz < bounds.minZ ||
        gz > bounds.maxZ ||
        this.roadCodeGrid[gz * this.worldSize + gx] === 0
      ) {
        return false
      }
      // Invalidate stale path if any remaining segment leaves active bounds or was erased.
      for (let i = v.segIndex; i < v.path.length; i++) {
        const idx = v.path[i]
        const px = idx % this.worldSize
        const pz = Math.floor(idx / this.worldSize)
        if (
          px < bounds.minX ||
          px > bounds.maxX ||
          pz < bounds.minZ ||
          pz > bounds.maxZ ||
          this.roadCodeGrid[idx] === 0
        ) {
          v.path = new Int32Array(0)
          v.segIndex = 0
          v.progress = 0
          break
        }
      }
      return true
    })
  }

  private computeTargetVehicleCount(snapshot: SimWorldSnapshot): number {
    if (this.activeRoadIndices.length < 2) return 0
    const bounds = getActiveChunkBounds(this.focusChunk, this.worldSize, this.chunkSize)
    let activeBuildings = 0
    for (const b of snapshot.placements) {
      if (b.x >= bounds.minX && b.x <= bounds.maxX && b.z >= bounds.minZ && b.z <= bounds.maxZ) {
        activeBuildings++
      }
    }
    const byRoads = Math.floor(this.activeRoadIndices.length / 4)
    const byBuildings = Math.max(2, Math.floor(activeBuildings * 1.25))
    return Math.max(0, Math.min(MAX_ACTIVE_VEHICLES, Math.min(byRoads, byBuildings)))
  }

  /**
   * Pure-math macro OD & congestion estimator for all 64 chunks.
   * Distant chunks never run A* — only O(N) bucket math.
   */
  private computeMacroStats(snapshot: SimWorldSnapshot): void {
    const size = this.worldSize
    const chunkSize = this.chunkSize
    const chunksPerAxis = Math.max(1, Math.floor(size / chunkSize))
    const totalChunks = chunksPerAxis * chunksPerAxis
    const bounds = getActiveChunkBounds(this.focusChunk, size, chunkSize)

    const chunkBuildings = new Uint16Array(totalChunks)
    const chunkRoads = new Uint16Array(totalChunks)

    for (const b of snapshot.placements) {
      const cx = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(b.x / chunkSize)))
      const cz = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(b.z / chunkSize)))
      chunkBuildings[cz * chunksPerAxis + cx]++
    }
    for (const r of snapshot.roads) {
      const cx = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(r.x / chunkSize)))
      const cz = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(r.z / chunkSize)))
      chunkRoads[cz * chunksPerAxis + cx]++
    }

    let activeChunkTrips = 0
    let distantChunkTrips = 0
    let congestionWeightedSum = 0
    let buildingTotal = 0
    let activeDistricts = 0

    const chunkCongestion = new Float32Array(totalChunks)

    for (let cz = 0; cz < chunksPerAxis; cz++) {
      for (let cx = 0; cx < chunksPerAxis; cx++) {
        const cIdx = cz * chunksPerAxis + cx
        const bCount = chunkBuildings[cIdx]
        const rCount = chunkRoads[cIdx]
        if (bCount === 0 && rCount === 0) continue
        activeDistricts++

        // Macro trip generation per chunk
        const trips = bCount * 12
        const inActive =
          cx >= bounds.minCx && cx <= bounds.maxCx && cz >= bounds.minCz && cz <= bounds.maxCz
        if (inActive) activeChunkTrips += trips
        else distantChunkTrips += trips

        // Congestion grows smoothly when buildings per road tile exceed comfortable capacity (1.5)
        const demandLoad = rCount === 0 ? (bCount > 0 ? 0.85 : 0) : bCount / (rCount * 1.8)
        const localCongestion = Math.max(0, Math.min(1, demandLoad > 0.35 ? (demandLoad - 0.35) / 1.15 : 0))
        chunkCongestion[cIdx] = localCongestion
        congestionWeightedSum += localCongestion * bCount
        buildingTotal += bCount
      }
    }

    // Paint traffic heatmap grid on road tiles
    this.trafficGrid.fill(0)
    for (const r of snapshot.roads) {
      if (r.x < 0 || r.z < 0 || r.x >= size || r.z >= size) continue
      const cx = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(r.x / chunkSize)))
      const cz = Math.max(0, Math.min(chunksPerAxis - 1, Math.floor(r.z / chunkSize)))
      const c = chunkCongestion[cz * chunksPerAxis + cx]
      // Baseline 12 on active roads so the traffic layer highlights the road network
      this.trafficGrid[r.z * size + r.x] = Math.min(100, Math.round(12 + c * 88))
    }

    const avgCongestion =
      buildingTotal === 0 ? 0 : Number((congestionWeightedSum / buildingTotal).toFixed(3))

    this.macroStats = {
      activeVehicles: this.vehicles.length,
      activeChunkTrips,
      distantChunkTrips,
      totalDailyCommuters: activeChunkTrips + distantChunkTrips,
      avgCongestion,
      activeDistricts,
    }
  }

  /**
   * A* pathfinding restricted strictly to road+bridge tiles inside the 3x3 active chunk window.
   * Uses Manhattan heuristic and bounded path cache.
   */
  findPath(startX: number, startZ: number, goalX: number, goalZ: number): Int32Array | null {
    const size = this.worldSize
    const bounds = getActiveChunkBounds(this.focusChunk, size, this.chunkSize)

    if (
      startX < bounds.minX ||
      startX > bounds.maxX ||
      startZ < bounds.minZ ||
      startZ > bounds.maxZ ||
      goalX < bounds.minX ||
      goalX > bounds.maxX ||
      goalZ < bounds.minZ ||
      goalZ > bounds.maxZ
    ) {
      return null
    }

    const startIdx = startZ * size + startX
    const goalIdx = goalZ * size + goalX
    if (this.roadCodeGrid[startIdx] === 0 || this.roadCodeGrid[goalIdx] === 0) return null
    if (startIdx === goalIdx) return Int32Array.of(startIdx)

    const cacheKey = `${startIdx}->${goalIdx}`
    const cached = this.pathCache.get(cacheKey)
    if (cached !== undefined) return cached

    const open = new MinHeap()
    const gScore = new Map<number, number>()
    const cameFrom = new Map<number, number>()
    const closed = new Set<number>()

    gScore.set(startIdx, 0)
    open.push({ idx: startIdx, f: Math.abs(goalX - startX) + Math.abs(goalZ - startZ) })

    let found = false
    while (open.size > 0) {
      const current = open.pop()!
      if (current.idx === goalIdx) {
        found = true
        break
      }
      if (closed.has(current.idx)) continue
      closed.add(current.idx)

      const cx = current.idx % size
      const cz = (current.idx - cx) / size
      const currentG = gScore.get(current.idx) ?? Infinity

      for (let d = 0; d < 4; d++) {
        const nx = cx + DX[d]
        const nz = cz + DZ[d]
        if (nx < bounds.minX || nx > bounds.maxX || nz < bounds.minZ || nz > bounds.maxZ) continue
        const nIdx = nz * size + nx
        const code = this.roadCodeGrid[nIdx]
        if (code === 0 || closed.has(nIdx)) continue

        const stepCost = roadTraversalCost(code === 3 ? 'dirt' : code === 2 ? 'bridge' : 'asphalt')
        const tentativeG = currentG + stepCost
        if (tentativeG < (gScore.get(nIdx) ?? Infinity)) {
          cameFrom.set(nIdx, current.idx)
          gScore.set(nIdx, tentativeG)
          const h = Math.abs(goalX - nx) + Math.abs(goalZ - nz)
          open.push({ idx: nIdx, f: tentativeG + h })
        }
      }
    }

    let result: Int32Array | null = null
    if (found) {
      const rev: number[] = []
      let cur: number | undefined = goalIdx
      while (cur !== undefined) {
        rev.push(cur)
        cur = cameFrom.get(cur)
      }
      rev.reverse()
      result = Int32Array.from(rev)
    }

    if (this.pathCache.size >= MAX_PATH_CACHE) {
      // Evict oldest entry (Map preserves insertion order)
      const oldest = this.pathCache.keys().next().value
      if (oldest !== undefined) this.pathCache.delete(oldest)
    }
    this.pathCache.set(cacheKey, result)
    return result
  }

  private pickRandomPath(fromIdx?: number): Int32Array | null {
    const n = this.activeRoadIndices.length
    if (n < 2) return null

    const startIdx = fromIdx ?? this.activeRoadIndices[Math.floor(this.rng() * n)]
    const startX = startIdx % this.worldSize
    const startZ = (startIdx - startX) / this.worldSize

    for (let attempt = 0; attempt < 6; attempt++) {
      const goalIdx = this.activeRoadIndices[Math.floor(this.rng() * n)]
      if (goalIdx === startIdx) continue
      const goalX = goalIdx % this.worldSize
      const goalZ = (goalIdx - goalX) / this.worldSize
      const path = this.findPath(startX, startZ, goalX, goalZ)
      if (path && path.length >= 2) return path
    }
    return null
  }

  private spawnVehicle(): boolean {
    if (this.vehicles.length >= MAX_ACTIVE_VEHICLES) return false
    const path = this.pickRandomPath()
    if (!path || path.length < 2) return false

    const startIdx = path[0]
    const nextIdx = path[1]
    const sx = startIdx % this.worldSize
    const sz = (startIdx - sx) / this.worldSize
    const nx = nextIdx % this.worldSize
    const nz = (nextIdx - nx) / this.worldSize

    const kindIdx = Math.floor(this.rng() * VEHICLE_KINDS.length)
    const speedTilesPerSec = 1.6 + this.rng() * 1.4

    this.vehicles.push({
      id: this.nextVehicleId++,
      kindIdx,
      path,
      segIndex: 0,
      progress: 0,
      speedTilesPerSec,
      x: sx + 0.5,
      z: sz + 0.5,
      heading: Math.atan2(nz - sz, nx - sx),
    })
    return true
  }

  /** Advance all active vehicles by dtSec (scaled by game speed). */
  stepVehicles(dtSec: number): void {
    if (dtSec <= 0 || this.vehicles.length === 0) return

    for (const v of this.vehicles) {
      let remaining = dtSec * v.speedTilesPerSec
      while (remaining > 0) {
        if (v.segIndex >= v.path.length - 1) {
          const curTile = v.path[v.path.length - 1]
          const nextPath = this.pickRandomPath(curTile)
          if (!nextPath || nextPath.length < 2) break
          v.path = nextPath
          v.segIndex = 0
          v.progress = 0
        }

        const step = Math.min(remaining, 1 - v.progress)
        v.progress += step
        remaining -= step

        const aIdx = v.path[v.segIndex]
        const bIdx = v.path[v.segIndex + 1]
        const ax = aIdx % this.worldSize
        const az = (aIdx - ax) / this.worldSize
        const bx = bIdx % this.worldSize
        const bz = (bIdx - bx) / this.worldSize

        v.x = ax + 0.5 + (bx - ax) * v.progress
        v.z = az + 0.5 + (bz - az) * v.progress
        v.heading = Math.atan2(bz - az, bx - ax)

        if (v.progress >= 1 - 1e-6) {
          v.segIndex++
          v.progress = 0
        }
      }
    }
  }

  /**
   * Pack all active vehicles into a compact Float32Array [x, z, heading, kindIdx] * count
   * suitable for zero-copy Transferable postMessage.
   */
  buildTrafficFrame(): { count: number; buffer: Float32Array } {
    const count = Math.min(this.vehicles.length, MAX_ACTIVE_VEHICLES)
    const buffer = new Float32Array(count * TRAFFIC_STRIDE)
    for (let i = 0; i < count; i++) {
      const v = this.vehicles[i]
      const base = i * TRAFFIC_STRIDE
      buffer[base] = v.x
      buffer[base + 1] = v.z
      buffer[base + 2] = v.heading
      buffer[base + 3] = v.kindIdx
    }
    return { count, buffer }
  }
}
