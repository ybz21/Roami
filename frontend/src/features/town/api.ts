import { api } from '../../api'
import { nodeApi } from '../../components/cluster/node-url'
import { buildPreviewState, buildPreviewTerrainChunk, FALLBACK_CATALOG } from './catalog'
import {
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  type BuyBuildingRequest,
  type CatalogData,
  type LayoutApplyRequest,
  type PlaceFromInventoryRequest,
  type SettleResult,
  type TerrainChunk,
  type TownState,
  type UnlockDistrictRequest,
  type UpdatePlacementRequest,
  type UpdateRoadsRequest,
} from './types'

export class TownApiError extends Error {
  status?: number
  code?: string
  constructor(message: string, status?: number, code?: string) {
    super(message)
    this.name = 'TownApiError'
    this.status = status
    this.code = code
  }
}

function unwrap<T>(res: unknown): T {
  if (res && typeof res === 'object' && 'data' in res) {
    return (res as { data: T }).data
  }
  return res as T
}

function unwrapState(res: unknown): TownState {
  const payload = unwrap<TownState | { state: TownState }>(res)
  if (payload && typeof payload === 'object' && 'state' in payload && payload.state) {
    return payload.state
  }
  return payload as TownState
}

function normalizeTerrainChunk(raw: unknown, fallbackCx: number, fallbackCz: number): TerrainChunk {
  const data = raw as {
    cx?: number
    cz?: number
    seed?: number
    size?: number
    chunkSize?: number
    originX?: number
    originZ?: number
    cells?: Array<{ x?: number; z?: number; terrain: TerrainChunk['cells'][number]['terrain']; elevation: number; rampDir?: number }>
  }
  const cx = typeof data.cx === 'number' ? data.cx : fallbackCx
  const cz = typeof data.cz === 'number' ? data.cz : fallbackCz
  const size = typeof data.size === 'number' ? data.size : (typeof data.chunkSize === 'number' ? data.chunkSize : 16)
  const originX = typeof data.originX === 'number' ? data.originX : cx * size
  const originZ = typeof data.originZ === 'number' ? data.originZ : cz * size
  const cells = (data.cells ?? []).map((cell, idx) => ({
    x: typeof cell.x === 'number' ? cell.x : originX + (idx % size),
    z: typeof cell.z === 'number' ? cell.z : originZ + Math.floor(idx / size),
    terrain: cell.terrain,
    elevation: cell.elevation,
    rampDir: cell.rampDir,
  }))
  return {
    cx,
    cz,
    seed: typeof data.seed === 'number' ? data.seed : 0,
    size,
    originX,
    originZ,
    cells,
  }
}

function normalizeSettleResult(raw: unknown): SettleResult {
  const data = raw as {
    settled?: boolean
    deltaCredits?: number
    deltaCompute?: number
    creditsAdded?: number
    computeAdded?: number
    events?: Array<{
      source?: string
      kind?: string
      credits?: number
      compute?: number
      buildingId?: string
      modelId?: string
      label?: string
      detail?: string
    }>
    state?: TownState
  }
  const deltaCredits = typeof data.deltaCredits === 'number' ? data.deltaCredits : (data.creditsAdded ?? 0)
  const deltaCompute = typeof data.deltaCompute === 'number' ? data.deltaCompute : (data.computeAdded ?? 0)
  const events = (data.events ?? []).map((ev) => ({
    source: ev.source || (ev.kind === 'todo_clear' ? 'todo' : ev.kind === 'ai_dialogue' ? 'dialogue' : (ev.kind || 'commit')),
    credits: ev.credits ?? 0,
    compute: ev.compute,
    buildingId: ev.buildingId,
    modelId: ev.modelId,
    label: ev.label || ev.detail,
  }))
  return {
    settled: typeof data.settled === 'boolean' ? data.settled : (deltaCredits > 0 || deltaCompute > 0),
    version: typeof (data as { version?: number }).version === 'number' ? (data as { version?: number }).version : undefined,
    deltaCredits,
    deltaCompute,
    events,
    state: data.state,
  }
}

function toTownError(err: unknown): TownApiError {
  if (err instanceof TownApiError) return err
  const e = err as Error & { status?: number; apiError?: { code?: string; message?: string } }
  const status = e?.status
  const code = e?.apiError?.code || (status === 409 ? 'CONFLICT' : status === 403 ? 'LOCKED' : undefined)
  return new TownApiError(e?.message || 'TOWN_API_ERROR', status, code)
}

export function isBackendUnavailableError(err: unknown): boolean {
  const e = err as { status?: number; name?: string; message?: string }
  if (e?.status === 404 || e?.status === 502 || e?.status === 503) return true
  if (e instanceof TypeError) return true
  if (e?.message && /failed to fetch|networkerror|load failed|404/i.test(e.message)) return true
  return false
}

export function makeOperationId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `op-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`
}

export function townAssetUrl(modelId: string): string {
  const safePath = modelId
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/')
  return nodeApi(`/town/assets/models/${safePath}.glb`)
}

export interface LoadTownBootstrapResult {
  state: TownState
  catalog: CatalogData
  terrain: TerrainChunk
  previewMode: boolean
}

export async function fetchTownState(signal?: AbortSignal): Promise<TownState> {
  try {
    const res = await api('GET', '/town/state', undefined, signal ? { signal } : undefined)
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function fetchTownCatalog(signal?: AbortSignal): Promise<CatalogData> {
  try {
    const res = await api('GET', '/town/catalog', undefined, signal ? { signal } : undefined)
    const data = unwrap<CatalogData>(res)
    if (data && Array.isArray(data.items) && data.items.length > 0) return data
    return FALLBACK_CATALOG
  } catch {
    return FALLBACK_CATALOG
  }
}

export async function fetchTerrainChunk(
  cx = STARTER_CHUNK_X,
  cz = STARTER_CHUNK_Z,
  signal?: AbortSignal,
): Promise<TerrainChunk> {
  try {
    const res = await api('GET', `/town/chunks/${cx}/${cz}/terrain`, undefined, signal ? { signal } : undefined)
    return normalizeTerrainChunk(unwrap(res), cx, cz)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function loadTownBootstrap(signal?: AbortSignal): Promise<LoadTownBootstrapResult> {
  try {
    const [state, catalog, terrain] = await Promise.all([
      fetchTownState(signal),
      fetchTownCatalog(signal),
      fetchTerrainChunk(STARTER_CHUNK_X, STARTER_CHUNK_Z, signal),
    ])
    return { state, catalog, terrain, previewMode: false }
  } catch (err) {
    if (signal?.aborted) throw err
    if (isBackendUnavailableError(err)) {
      return {
        state: buildPreviewState(),
        catalog: FALLBACK_CATALOG,
        terrain: buildPreviewTerrainChunk(),
        previewMode: true,
      }
    }
    throw toTownError(err)
  }
}

export async function settleTown(signal?: AbortSignal, knownVersion?: number): Promise<SettleResult> {
  try {
    const res = await api('POST', '/town/settle', {}, signal ? { signal } : undefined)
    const normalized = normalizeSettleResult(unwrap(res))
    const versionChanged = typeof knownVersion === 'number' && typeof normalized.version === 'number' && normalized.version !== knownVersion
    if (!normalized.state && (normalized.deltaCredits > 0 || normalized.deltaCompute > 0 || versionChanged)) {
      normalized.state = await fetchTownState(signal)
    }
    return normalized
  } catch (err) {
    throw toTownError(err)
  }
}

export async function buyBuilding(req: BuyBuildingRequest): Promise<TownState> {
  try {
    const res = await api('POST', '/town/buy', req)
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function updatePlacement(id: string, req: UpdatePlacementRequest): Promise<TownState> {
  try {
    const res = await api('PATCH', `/town/placements/${encodeURIComponent(id)}`, req)
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function stashPlacement(id: string, version: number): Promise<TownState> {
  try {
    const res = await api('POST', `/town/placements/${encodeURIComponent(id)}/stash`, { version })
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function placeFromInventory(id: string, req: PlaceFromInventoryRequest): Promise<TownState> {
  try {
    const res = await api('POST', `/town/inventory/${encodeURIComponent(id)}/place`, req)
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function demolishPlacement(id: string, version: number): Promise<TownState> {
  try {
    const res = await api('DELETE', `/town/placements/${encodeURIComponent(id)}?version=${encodeURIComponent(String(version))}`, { version })
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function updateRoads(req: UpdateRoadsRequest): Promise<TownState> {
  try {
    const cells: Array<{ x: number; z: number; kind: 'road' | 'dirt' | 'bridge' | 'clear' }> = []
    for (const cell of req.add ?? []) {
      cells.push({
        x: cell.x,
        z: cell.z,
        kind: cell.kind === 'bridge' ? 'bridge' : cell.kind === 'dirt' ? 'dirt' : 'road',
      })
    }
    for (const cell of req.remove ?? []) {
      cells.push({ x: cell.x, z: cell.z, kind: 'clear' })
    }
    const res = await api('PUT', '/town/roads', { version: req.version, cells })
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function undoTown(version: number): Promise<TownState> {
  try {
    const res = await api('POST', '/town/undo', { version })
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function unlockDistrict(req: UnlockDistrictRequest): Promise<TownState> {
  try {
    const res = await api('POST', '/town/districts/unlock', req)
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function applyTownLayout(req: LayoutApplyRequest): Promise<TownState> {
  try {
    const res = await api('POST', '/town/layout/apply', req)
    return unwrapState(res)
  } catch (err) {
    throw toTownError(err)
  }
}
