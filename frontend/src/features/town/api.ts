import { api } from '../../api'
import { nodeApi } from '../../components/cluster/node-url'
import { buildPreviewState, buildPreviewTerrainChunk, FALLBACK_CATALOG } from './catalog'
import {
  STARTER_CHUNK_X,
  STARTER_CHUNK_Z,
  type BuyBuildingRequest,
  type CatalogData,
  type PlaceFromInventoryRequest,
  type SettleResult,
  type TerrainChunk,
  type TownState,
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
  return nodeApi(`/town/assets/${safePath}.glb`)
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
    return unwrap<TerrainChunk>(res)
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

export async function settleTown(signal?: AbortSignal): Promise<SettleResult> {
  try {
    const res = await api('POST', '/town/settle', {}, signal ? { signal } : undefined)
    return unwrap<SettleResult>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function buyBuilding(req: BuyBuildingRequest): Promise<TownState> {
  try {
    const res = await api('POST', '/town/buy', req)
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function updatePlacement(id: string, req: UpdatePlacementRequest): Promise<TownState> {
  try {
    const res = await api('PATCH', `/town/placements/${encodeURIComponent(id)}`, req)
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function stashPlacement(id: string, version: number): Promise<TownState> {
  try {
    const res = await api('POST', `/town/placements/${encodeURIComponent(id)}/stash`, { version })
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function placeFromInventory(id: string, req: PlaceFromInventoryRequest): Promise<TownState> {
  try {
    const res = await api('POST', `/town/inventory/${encodeURIComponent(id)}/place`, req)
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function demolishPlacement(id: string, version: number): Promise<TownState> {
  try {
    const res = await api('DELETE', `/town/placements/${encodeURIComponent(id)}?version=${encodeURIComponent(String(version))}`, { version })
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function updateRoads(req: UpdateRoadsRequest): Promise<TownState> {
  try {
    const res = await api('PUT', '/town/roads', req)
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}

export async function undoTown(version: number): Promise<TownState> {
  try {
    const res = await api('POST', '/town/undo', { version })
    return unwrap<TownState>(res)
  } catch (err) {
    throw toTownError(err)
  }
}
