import { fetchTerrainChunk } from './api'
import { buildPreviewTerrainChunk } from './catalog'
import {
  CHUNK_SIZE,
  CHUNKS_PER_AXIS,
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  TILE_UNIT,
  WORLD_SIZE,
  type DistrictBiome,
  type DistrictStatus,
  type TerrainCell,
  type TerrainChunk,
} from './types'

/**
 * Anchor tile aligned with world origin (0, 0) so starter chunk_3_3 stays centered at (0, 0)
 * while the full 128x128 world maps seamlessly across [-112, +144] world units.
 */
export const WORLD_ANCHOR_TILE_X = STARTER_CHUNK_X * CHUNK_SIZE + CHUNK_SIZE / 2
export const WORLD_ANCHOR_TILE_Z = STARTER_CHUNK_Z * CHUNK_SIZE + CHUNK_SIZE / 2

export const BIOME_SKIRT_COLORS: Record<DistrictBiome, { unlocked: number; locked: number; css: string }> = {
  lake: { unlocked: 0x6fd0e8, locked: 0x52b6cf, css: '#6fd0e8' },
  coast: { unlocked: 0x6fd0e8, locked: 0x52b6cf, css: '#6fd0e8' },
  mountain: { unlocked: 0x8fc97e, locked: 0x7ab86c, css: '#8fc97e' },
  forest: { unlocked: 0x88c87a, locked: 0x73b667, css: '#88c87a' },
  plain: { unlocked: 0x9bd688, locked: 0x89c678, css: '#9bd688' },
}

export function districtId(cx: number, cz: number): string {
  return `chunk_${cx}_${cz}`
}

export function parseDistrictId(id: string): { cx: number; cz: number } | null {
  if (!id.startsWith('chunk_')) return null
  const parts = id.slice(6).split('_')
  if (parts.length !== 2) return null
  const cx = Number(parts[0])
  const cz = Number(parts[1])
  if (!Number.isInteger(cx) || !Number.isInteger(cz)) return null
  if (cx < 0 || cx >= CHUNKS_PER_AXIS || cz < 0 || cz >= CHUNKS_PER_AXIS) return null
  return { cx, cz }
}

/** Exponential land price matching Go backend: round(100 * 1.15^(n - 2)) for nth district (n >= 2). */
export function districtUnlockCost(nthDistrict: number): number {
  if (nthDistrict <= 1) return 0
  return Math.round(100 * Math.pow(1.15, nthDistrict - 2))
}

export function isDistrictAdjacent(cx: number, cz: number, unlocked: ReadonlySet<string>): boolean {
  const dirs = [
    [0, -1],
    [1, 0],
    [0, 1],
    [-1, 0],
  ] as const
  for (const [dx, dz] of dirs) {
    const nx = cx + dx
    const nz = cz + dz
    if (nx >= 0 && nx < CHUNKS_PER_AXIS && nz >= 0 && nz < CHUNKS_PER_AXIS) {
      if (unlocked.has(districtId(nx, nz))) return true
    }
  }
  return false
}

export function getDistrictStatus(cx: number, cz: number, unlocked: ReadonlySet<string>): DistrictStatus {
  if (unlocked.has(districtId(cx, cz))) return 'unlocked'
  return isDistrictAdjacent(cx, cz, unlocked) ? 'purchasable' : 'locked'
}

/** Deterministic mountain-sea geography classification for the 8x8 = 64 districts. */
export function getDistrictBiome(cx: number, cz: number): DistrictBiome {
  if ((cx === 3 && cz === 3) || (cx === 4 && cz === 3)) return 'lake'
  if (cx >= 6) return 'coast'
  if (cz <= 1) return 'mountain'
  if (cx <= 1 && cz >= 2 && cz <= 5) return 'forest'
  if ((cx + cz * 2) % 5 === 0 && cz >= 5) return 'forest'
  return 'plain'
}

export function tileToWorldCenterGlobal(gx: number, gz: number): { x: number; z: number } {
  return {
    x: (gx - WORLD_ANCHOR_TILE_X) * TILE_UNIT + TILE_UNIT / 2,
    z: (gz - WORLD_ANCHOR_TILE_Z) * TILE_UNIT + TILE_UNIT / 2,
  }
}

export function worldToTileGlobal(wx: number, wz: number): { gx: number; gz: number } | null {
  const gx = Math.floor(wx / TILE_UNIT + WORLD_ANCHOR_TILE_X)
  const gz = Math.floor(wz / TILE_UNIT + WORLD_ANCHOR_TILE_Z)
  if (gx < 0 || gz < 0 || gx >= WORLD_SIZE || gz >= WORLD_SIZE) return null
  return { gx, gz }
}

export function worldToChunkCoord(wx: number, wz: number): { cx: number; cz: number } {
  const gx = Math.floor(wx / TILE_UNIT + WORLD_ANCHOR_TILE_X)
  const gz = Math.floor(wz / TILE_UNIT + WORLD_ANCHOR_TILE_Z)
  const cx = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, Math.floor(gx / CHUNK_SIZE)))
  const cz = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, Math.floor(gz / CHUNK_SIZE)))
  return { cx, cz }
}

export function chunkWorldCenter(cx: number, cz: number): { x: number; z: number } {
  const centerTileX = cx * CHUNK_SIZE + CHUNK_SIZE / 2
  const centerTileZ = cz * CHUNK_SIZE + CHUNK_SIZE / 2
  return {
    x: (centerTileX - WORLD_ANCHOR_TILE_X) * TILE_UNIT,
    z: (centerTileZ - WORLD_ANCHOR_TILE_Z) * TILE_UNIT,
  }
}

export function getWorldBounds(): { minX: number; maxX: number; minZ: number; maxZ: number } {
  return {
    minX: -WORLD_ANCHOR_TILE_X * TILE_UNIT,
    maxX: (WORLD_SIZE - WORLD_ANCHOR_TILE_X) * TILE_UNIT,
    minZ: -WORLD_ANCHOR_TILE_Z * TILE_UNIT,
    maxZ: (WORLD_SIZE - WORLD_ANCHOR_TILE_Z) * TILE_UNIT,
  }
}

export interface ChunkCoord {
  cx: number
  cz: number
  key: string
}

/** Returns up to 9 chunk coordinates forming the 3x3 active window around (focusCx, focusCz). */
export function getActiveChunkCoords(focusCx: number, focusCz: number): ChunkCoord[] {
  const clampedCx = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, focusCx))
  const clampedCz = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, focusCz))
  const coords: ChunkCoord[] = []
  for (let dz = -1; dz <= 1; dz++) {
    for (let dx = -1; dx <= 1; dx++) {
      const cx = clampedCx + dx
      const cz = clampedCz + dz
      if (cx >= 0 && cx < CHUNKS_PER_AXIS && cz >= 0 && cz < CHUNKS_PER_AXIS) {
        coords.push({ cx, cz, key: districtId(cx, cz) })
      }
    }
  }
  return coords
}

/** Returns all chunks outside the 3x3 active window for lightweight outer-ring LOD skirt rendering. */
export function getOuterRingCoords(focusCx: number, focusCz: number): ChunkCoord[] {
  const activeSet = new Set(getActiveChunkCoords(focusCx, focusCz).map((c) => c.key))
  const outer: ChunkCoord[] = []
  for (let cz = 0; cz < CHUNKS_PER_AXIS; cz++) {
    for (let cx = 0; cx < CHUNKS_PER_AXIS; cx++) {
      const key = districtId(cx, cz)
      if (!activeSet.has(key)) {
        outer.push({ cx, cz, key })
      }
    }
  }
  return outer
}

export type ChunkFetcher = (cx: number, cz: number, signal?: AbortSignal) => Promise<TerrainChunk>

export interface ChunkStreamerOptions {
  fetcher?: ChunkFetcher
  previewMode?: boolean
  initialChunks?: TerrainChunk[]
  onChunkLoaded?: (chunk: TerrainChunk) => void
}

export interface FocusUpdateResult {
  focusCx: number
  focusCz: number
  activeKeys: string[]
  added: string[]
  removed: string[]
  loadedActiveChunks: TerrainChunk[]
}

/**
 * Streams and caches 16x16 terrain chunks around the camera's 3x3 active focus window (48x48 tiles).
 * Deduplicates in-flight network requests and falls back to deterministic preview chunks when offline.
 */
export class ChunkStreamer {
  private cache = new Map<string, TerrainChunk>()
  private inFlight = new Map<string, Promise<TerrainChunk | null>>()
  private activeKeys = new Set<string>()
  private focusCx = STARTER_CHUNK_X
  private focusCz = STARTER_CHUNK_Z
  private fetcher: ChunkFetcher
  private previewMode: boolean
  private onChunkLoaded?: (chunk: TerrainChunk) => void
  private abortController = new AbortController()
  private disposed = false

  constructor(opts: ChunkStreamerOptions = {}) {
    this.fetcher = opts.fetcher ?? fetchTerrainChunk
    this.previewMode = Boolean(opts.previewMode)
    this.onChunkLoaded = opts.onChunkLoaded
    if (opts.initialChunks) {
      for (const chunk of opts.initialChunks) {
        this.seedChunk(chunk)
      }
    }
  }

  public setPreviewMode(previewMode: boolean) {
    this.previewMode = previewMode
  }

  public seedChunk(chunk: TerrainChunk) {
    this.cache.set(districtId(chunk.cx, chunk.cz), chunk)
  }

  public getFocus(): { cx: number; cz: number } {
    return { cx: this.focusCx, cz: this.focusCz }
  }

  public getChunk(cx: number, cz: number): TerrainChunk | undefined {
    return this.cache.get(districtId(cx, cz))
  }

  public getActiveKeys(): string[] {
    return Array.from(this.activeKeys)
  }

  public getActiveChunks(): TerrainChunk[] {
    const out: TerrainChunk[] = []
    for (const key of this.activeKeys) {
      const chunk = this.cache.get(key)
      if (chunk) out.push(chunk)
    }
    return out
  }

  public getAllCachedChunks(): TerrainChunk[] {
    return Array.from(this.cache.values())
  }

  public getTerrainMap(activeOnly = false): Map<string, TerrainCell> {
    const map = new Map<string, TerrainCell>()
    const list = activeOnly ? this.getActiveChunks() : this.getAllCachedChunks()
    for (const chunk of list) {
      for (const cell of chunk.cells) {
        map.set(`${cell.x},${cell.z}`, cell)
      }
    }
    return map
  }

  public updateFocus(cx: number, cz: number): FocusUpdateResult {
    const clampedCx = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, cx))
    const clampedCz = Math.max(0, Math.min(CHUNKS_PER_AXIS - 1, cz))
    this.focusCx = clampedCx
    this.focusCz = clampedCz

    const nextCoords = getActiveChunkCoords(clampedCx, clampedCz)
    const nextKeySet = new Set(nextCoords.map((c) => c.key))

    const added: string[] = []
    const removed: string[] = []

    for (const key of nextKeySet) {
      if (!this.activeKeys.has(key)) added.push(key)
    }
    for (const key of this.activeKeys) {
      if (!nextKeySet.has(key)) removed.push(key)
    }

    this.activeKeys = nextKeySet

    for (const coord of nextCoords) {
      if (!this.cache.has(coord.key)) {
        void this.ensureChunkLoaded(coord.cx, coord.cz)
      }
    }

    return {
      focusCx: clampedCx,
      focusCz: clampedCz,
      activeKeys: nextCoords.map((c) => c.key),
      added,
      removed,
      loadedActiveChunks: this.getActiveChunks(),
    }
  }

  public async ensureChunkLoaded(cx: number, cz: number): Promise<TerrainChunk | null> {
    if (this.disposed) return null
    if (cx < 0 || cx >= CHUNKS_PER_AXIS || cz < 0 || cz >= CHUNKS_PER_AXIS) return null

    const key = districtId(cx, cz)
    const cached = this.cache.get(key)
    if (cached) return cached

    const pending = this.inFlight.get(key)
    if (pending) return pending

    const task = (async (): Promise<TerrainChunk | null> => {
      try {
        const chunk = this.previewMode
          ? buildPreviewTerrainChunk(cx, cz)
          : await this.fetcher(cx, cz, this.abortController.signal)
        if (this.disposed) return null
        this.cache.set(key, chunk)
        this.onChunkLoaded?.(chunk)
        return chunk
      } catch {
        if (this.disposed || this.abortController.signal.aborted) return null
        // Offline / preview fallback keeps 3x3 terrain intact without crashing camera panning.
        if (this.previewMode) {
          const fallback = buildPreviewTerrainChunk(cx, cz)
          this.cache.set(key, fallback)
          this.onChunkLoaded?.(fallback)
          return fallback
        }
        return null
      } finally {
        this.inFlight.delete(key)
      }
    })()

    this.inFlight.set(key, task)
    return task
  }

  public dispose() {
    if (this.disposed) return
    this.disposed = true
    this.abortController.abort()
    this.inFlight.clear()
    this.cache.clear()
    this.activeKeys.clear()
  }
}
