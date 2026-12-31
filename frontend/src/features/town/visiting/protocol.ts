import { sanitizePostcardCityName } from '../extras/postcard-export'
import {
  CHUNK_SIZE,
  STARTER_DISTRICT_ID,
  WORLD_SIZE,
  type BuildingInstance,
  type PropSlot,
  type RoadCell,
  type RoadKind,
  type RotationQuarter,
  type TownState,
} from '../types'

export type VisitingMode = 'off' | 'invite' | 'public'

export type VisitingHostStatus = 'offline' | 'connecting' | 'online' | 'error'

export type VisitConnectionState =
  | 'idle'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'closed'
  | 'error'

export type VisitReactKind = 'applause' | 'sparkle' | 'heart' | 'firework'

export interface VisitingConfig {
  version?: number
  mode: VisitingMode
  cityName: string
  handle: string
  relayUrl: string
  inviteCode: string
  maxVisitors: number
  cityId?: string
  online?: boolean
  status?: VisitingHostStatus
  visitorCount?: number
  lastError?: string
  updatedAt?: number
}

export interface PublicCitySummary {
  cityId: string
  cityName: string
  handle: string
  level: number
  livability: number
  unlockedDistrictCount?: number
  buildingCount?: number
  visitorCount: number
  maxVisitors?: number
  accessMode?: 'public' | 'invite'
  online?: boolean
  updatedAt?: number
}

/**
 * Strictly sanitized building placement safe for public visiting broadcasts.
 * Excludes private host metadata: label, investedCredits, locked, buildingBindings.
 */
export interface PublicBuildingPlacement {
  id: string
  x: number
  z: number
  w: number
  h: number
  modelId: string
  tier: number
  rot: RotationQuarter
  slot?: PropSlot
}

export interface PublicWorldClock {
  hour?: number
  minute?: number
  day?: number
  season?: string
  speed?: number
  paused?: boolean
}

export interface PublicCitySnapshot {
  cityId: string
  cityName: string
  handle: string
  seed: number
  version: number
  mapSize?: number
  chunkSize?: number
  level: number
  livability: number
  unlockedDistricts: string[]
  roads: RoadCell[]
  placements: PublicBuildingPlacement[]
  worldClock?: PublicWorldClock
  visitorCount?: number
  updatedAt?: number
}

export type CityDeltaOpKind =
  | 'place'
  | 'move'
  | 'remove'
  | 'upgrade'
  | 'road'
  | 'unlock_district'
  | 'meta'

export interface CityDeltaEvent {
  type?: 'city.delta'
  cityId?: string
  version: number
  op: CityDeltaOpKind
  placement?: PublicBuildingPlacement
  buildingId?: string
  modelId?: string
  x?: number
  z?: number
  rot?: RotationQuarter
  slot?: PropSlot
  tier?: number
  roadsAdd?: RoadCell[]
  roadsRemove?: Array<{ x: number; z: number }>
  roads?: RoadCell[]
  districtId?: string
  unlockedDistricts?: string[]
  addedPlacements?: PublicBuildingPlacement[]
  updatedPlacements?: PublicBuildingPlacement[]
  removedPlacementIds?: string[]
  level?: number
  livability?: number
  cityName?: string
  visitorCount?: number
  ts: number
}

export interface VisitReactEvent {
  type?: 'visit.react'
  cityId?: string
  kind: VisitReactKind
  from?: string
  count?: number
  ts: number
}

export interface VisitPresenceEvent {
  type?: 'visit.presence'
  cityId?: string
  visitorCount: number
  maxVisitors?: number
}

export type VisitOutboundMessage =
  | { type: 'visit.join'; cityId: string; inviteCode?: string; invite?: string }
  | { type: 'visit.react'; cityId: string; kind: VisitReactKind; ts: number }
  | { type: 'visit.ping'; ts: number }

export type VisitInboundMessage =
  | { type: 'city.snapshot'; version?: number; data?: unknown; snapshot?: unknown; payload?: unknown }
  | { type: 'city.delta'; version?: number; data?: unknown; delta?: unknown; payload?: unknown }
  | { type: 'visit.react'; data?: unknown; kind?: string; from?: string; count?: number; ts?: number }
  | { type: 'visit.presence'; data?: unknown; visitorCount?: number; maxVisitors?: number }
  | { type: 'relay.joined'; cityId?: string; cityName?: string; handle?: string; visitorCount?: number }
  | { type: 'relay.visitor_count'; visitorCount?: number }
  | { type: 'relay.city_offline'; cityId?: string; reason?: string }
  | { type: 'relay.error'; code?: string; message?: string }
  | { type: 'host.offline'; reason?: string; code?: string }
  | { type: 'visit.error'; code?: string; message?: string; error?: string }
  | { type: 'visit.pong'; ts?: number }

/**
 * Private host keys that must NEVER survive sanitization into a public visiting snapshot or placement.
 */
export const FORBIDDEN_PRIVATE_FIELDS = [
  'districtBindings',
  'buildingBindings',
  'settledDays',
  'balance',
  'inventory',
  'pendingBlueprints',
  'canUndo',
  'baselineDay',
  'investedCredits',
  'locked',
  'label',
  'builtAt',
  'projectId',
  'projectName',
  'projects',
  'sessionId',
  'sessionName',
  'sessions',
  'swarmId',
  'swarmName',
  'swarms',
  'commits',
  'prs',
  'prTitle',
  'localPath',
  'dir',
] as const

const FORBIDDEN_FIELD_SET = new Set<string>(FORBIDDEN_PRIVATE_FIELDS)

export const DEFAULT_VISITING_CONFIG: VisitingConfig = {
  mode: 'off',
  cityName: 'Roami City',
  handle: 'mayor',
  relayUrl: '',
  inviteCode: '',
  maxVisitors: 20,
  online: false,
  status: 'offline',
  visitorCount: 0,
}

function clampRotation(value: unknown): RotationQuarter {
  const n = Math.round(Number(value) || 0)
  const mod = ((n % 4) + 4) % 4
  return mod as RotationQuarter
}

function clampRoadKind(value: unknown): RoadKind {
  if (value === 'dirt' || value === 'bridge') return value
  return 'asphalt'
}

export function sanitizePublicHandle(raw: unknown, fallback = 'mayor'): string {
  if (typeof raw !== 'string') return fallback
  const cleaned = raw
    .replace(/[\r\n\t\u0000-\u001f\u007f]+/g, ' ')
    .replace(/^@+/, '')
    .replace(/[^\p{L}\p{N}_.-]/gu, '')
    .slice(0, 24)
    .trim()
  return cleaned || fallback
}

export function sanitizePublicPlacement(raw: unknown): PublicBuildingPlacement | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as Record<string, unknown>
  const id = typeof rec.id === 'string' ? rec.id.trim() : ''
  const modelId = typeof rec.modelId === 'string' ? rec.modelId.trim() : ''
  if (!id || !modelId) return null

  const x = Math.max(0, Math.min(WORLD_SIZE - 1, Math.floor(Number(rec.x) || 0)))
  const z = Math.max(0, Math.min(WORLD_SIZE - 1, Math.floor(Number(rec.z) || 0)))
  const w = Math.max(1, Math.min(8, Math.floor(Number(rec.w) || 1)))
  const h = Math.max(1, Math.min(8, Math.floor(Number(rec.h) || 1)))
  const tier = Math.max(1, Math.min(3, Math.floor(Number(rec.tier) || 1)))
  const rot = clampRotation(rec.rot)

  const out: PublicBuildingPlacement = { id, x, z, w, h, modelId, tier, rot }
  if (rec.slot !== undefined && rec.slot !== null && Number.isFinite(Number(rec.slot))) {
    const rawSlot = Math.floor(Number(rec.slot))
    if (rawSlot >= 0 && rawSlot <= 3) {
      out.slot = rawSlot as PropSlot
    }
  }
  return out
}

export function sanitizeRoadCell(raw: unknown): RoadCell | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as Record<string, unknown>
  const x = Math.floor(Number(rec.x))
  const z = Math.floor(Number(rec.z))
  if (!Number.isFinite(x) || !Number.isFinite(z)) return null
  if (x < 0 || z < 0 || x >= WORLD_SIZE || z >= WORLD_SIZE) return null
  return { x, z, kind: clampRoadKind(rec.kind) }
}

/**
 * Strictly allowlists and sanitizes an incoming public city snapshot,
 * stripping all private bindings, ledgers, inventory, balances, and sensitive labels.
 */
export function sanitizePublicSnapshot(raw: unknown, fallbackCityId = ''): PublicCitySnapshot {
  const rec = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  const cityId = typeof rec.cityId === 'string' && rec.cityId.trim()
    ? rec.cityId.trim()
    : fallbackCityId
  const cityName = sanitizePostcardCityName(
    typeof rec.cityName === 'string' ? rec.cityName : undefined,
    [],
    'Roami City',
  )
  const handle = sanitizePublicHandle(rec.handle, 'mayor')
  const seed = typeof rec.seed === 'number' && Number.isFinite(rec.seed) ? Math.floor(rec.seed) : 20261226
  const version = typeof rec.version === 'number' && Number.isFinite(rec.version) ? Math.max(0, Math.floor(rec.version)) : 1
  const level = Math.max(
    1,
    Math.min(99, Math.round(Number(rec.level ?? rec.cityLevel) || 1)),
  )
  const livability = Math.max(0, Math.min(100, Math.round(Number(rec.livability) || 68)))

  const rawDistricts = Array.isArray(rec.unlockedDistricts) ? rec.unlockedDistricts : [STARTER_DISTRICT_ID]
  const unlockedSet = new Set<string>()
  for (const item of rawDistricts) {
    if (typeof item === 'string' && /^chunk_\d+_\d+$/.test(item.trim())) {
      unlockedSet.add(item.trim())
    }
  }
  if (unlockedSet.size === 0) unlockedSet.add(STARTER_DISTRICT_ID)

  const roads: RoadCell[] = []
  if (Array.isArray(rec.roads)) {
    for (const item of rec.roads) {
      const road = sanitizeRoadCell(item)
      if (road) roads.push(road)
    }
  }

  const placements: PublicBuildingPlacement[] = []
  if (Array.isArray(rec.placements)) {
    for (const item of rec.placements) {
      const p = sanitizePublicPlacement(item)
      if (p) placements.push(p)
    }
  }

  let worldClock: PublicWorldClock | undefined
  if (rec.worldClock && typeof rec.worldClock === 'object') {
    const wc = rec.worldClock as Record<string, unknown>
    worldClock = {
      hour: typeof wc.hour === 'number' ? wc.hour : undefined,
      minute: typeof wc.minute === 'number' ? wc.minute : undefined,
      day: typeof wc.day === 'number' ? wc.day : undefined,
      season: typeof wc.season === 'string' ? wc.season.slice(0, 16) : undefined,
      speed: typeof wc.speed === 'number' ? wc.speed : undefined,
      paused: typeof wc.paused === 'boolean' ? wc.paused : undefined,
    }
  }

  const out: PublicCitySnapshot = {
    cityId,
    cityName,
    handle,
    seed,
    version,
    mapSize: typeof rec.mapSize === 'number' && rec.mapSize > 0 ? rec.mapSize : WORLD_SIZE,
    chunkSize: typeof rec.chunkSize === 'number' && rec.chunkSize > 0 ? rec.chunkSize : CHUNK_SIZE,
    level,
    livability,
    unlockedDistricts: Array.from(unlockedSet),
    roads,
    placements,
  }
  if (worldClock) out.worldClock = worldClock
  if (typeof rec.visitorCount === 'number' && Number.isFinite(rec.visitorCount)) {
    out.visitorCount = Math.max(0, Math.floor(rec.visitorCount))
  }
  if (typeof rec.updatedAt === 'number' && Number.isFinite(rec.updatedAt)) {
    out.updatedAt = rec.updatedAt
  }
  return out
}

export function sanitizePublicCitySummary(raw: unknown): PublicCitySummary | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as Record<string, unknown>
  const cityId = typeof rec.cityId === 'string' ? rec.cityId.trim() : typeof rec.id === 'string' ? rec.id.trim() : ''
  if (!cityId) return null

  return {
    cityId,
    cityName: sanitizePostcardCityName(typeof rec.cityName === 'string' ? rec.cityName : undefined, [], 'Roami City'),
    handle: sanitizePublicHandle(rec.handle, 'mayor'),
    level: Math.max(1, Math.min(99, Math.round(Number(rec.level ?? rec.cityLevel) || 1))),
    livability: Math.max(0, Math.min(100, Math.round(Number(rec.livability) || 68))),
    unlockedDistrictCount:
      typeof rec.unlockedDistrictCount === 'number' ? Math.max(1, Math.floor(rec.unlockedDistrictCount)) : undefined,
    buildingCount: typeof rec.buildingCount === 'number' ? Math.max(0, Math.floor(rec.buildingCount)) : undefined,
    visitorCount: Math.max(0, Math.floor(Number(rec.visitorCount) || 0)),
    maxVisitors: typeof rec.maxVisitors === 'number' ? Math.max(1, Math.floor(rec.maxVisitors)) : undefined,
    accessMode: rec.accessMode === 'invite' ? 'invite' : 'public',
    online: typeof rec.online === 'boolean' ? rec.online : true,
    updatedAt: typeof rec.updatedAt === 'number' ? rec.updatedAt : undefined,
  }
}

export function normalizeVisitingConfig(raw: unknown): VisitingConfig {
  const outer = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>
  // Support both backend envelope { version, config: {...}, status: { connected, visitorCount, lastError } } and flat shape.
  const cfgRec = (outer.config && typeof outer.config === 'object' ? outer.config : outer) as Record<string, unknown>
  const statusRec = (outer.status && typeof outer.status === 'object' ? outer.status : null) as Record<string, unknown> | null

  const mode: VisitingMode =
    cfgRec.mode === 'public' || cfgRec.mode === 'invite' || cfgRec.mode === 'off' ? cfgRec.mode : 'off'

  let status: VisitingHostStatus = 'offline'
  if (
    outer.status === 'online' ||
    outer.status === 'connecting' ||
    outer.status === 'error' ||
    outer.status === 'offline'
  ) {
    status = outer.status
  } else if (statusRec) {
    if (statusRec.connected === true) status = 'online'
    else if (typeof statusRec.lastError === 'string' && statusRec.lastError.trim()) status = 'error'
    else if (mode !== 'off') status = 'connecting'
  } else if (outer.online === true) {
    status = 'online'
  }

  const maxVisitors = Math.max(
    1,
    Math.min(100, Math.round(Number(cfgRec.maxVisitors) || DEFAULT_VISITING_CONFIG.maxVisitors)),
  )
  const rawCityId = cfgRec.cityId ?? statusRec?.cityId ?? outer.cityId
  const rawVisitorCount = statusRec?.visitorCount ?? outer.visitorCount
  const rawLastError = statusRec?.lastError ?? outer.lastError
  const rawVersion = outer.version ?? cfgRec.version

  return {
    version: typeof rawVersion === 'number' && Number.isFinite(rawVersion) ? Math.floor(rawVersion) : undefined,
    mode,
    cityName: typeof cfgRec.cityName === 'string' && cfgRec.cityName.trim() ? cfgRec.cityName.slice(0, 32) : DEFAULT_VISITING_CONFIG.cityName,
    handle: typeof cfgRec.handle === 'string' && cfgRec.handle.trim() ? cfgRec.handle.slice(0, 24) : DEFAULT_VISITING_CONFIG.handle,
    relayUrl: typeof cfgRec.relayUrl === 'string' ? cfgRec.relayUrl.trim() : '',
    inviteCode: typeof cfgRec.inviteCode === 'string' ? cfgRec.inviteCode.trim() : '',
    maxVisitors,
    cityId: typeof rawCityId === 'string' && rawCityId.trim() ? rawCityId.trim() : undefined,
    online: statusRec ? statusRec.connected === true : typeof outer.online === 'boolean' ? outer.online : status === 'online',
    status,
    visitorCount: typeof rawVisitorCount === 'number' ? Math.max(0, Math.floor(rawVisitorCount)) : 0,
    lastError: typeof rawLastError === 'string' && rawLastError.trim() ? rawLastError.trim() : undefined,
    updatedAt: typeof outer.updatedAt === 'number' ? outer.updatedAt : undefined,
  }
}

function normalizeDeltaOp(raw: unknown): CityDeltaOpKind {
  switch (String(raw || '').toLowerCase()) {
    case 'place':
    case 'buy':
    case 'add':
    case 'place_inventory':
      return 'place'
    case 'move':
    case 'relocate':
    case 'rotate':
      return 'move'
    case 'remove':
    case 'demolish':
    case 'stash':
    case 'delete':
      return 'remove'
    case 'upgrade':
    case 'tier':
      return 'upgrade'
    case 'road':
    case 'roads':
      return 'road'
    case 'unlock_district':
    case 'district_unlock':
    case 'unlock':
      return 'unlock_district'
    default:
      return 'meta'
  }
}

export function normalizeCityDelta(raw: unknown): CityDeltaEvent | null {
  if (!raw || typeof raw !== 'object') return null
  const rec = raw as Record<string, unknown>
  const addedPlacements = Array.isArray(rec.addedPlacements)
    ? rec.addedPlacements.map(sanitizePublicPlacement).filter((p): p is PublicBuildingPlacement => Boolean(p))
    : undefined
  const updatedPlacements = Array.isArray(rec.updatedPlacements)
    ? rec.updatedPlacements.map(sanitizePublicPlacement).filter((p): p is PublicBuildingPlacement => Boolean(p))
    : undefined
  const removedPlacementIds = Array.isArray(rec.removedPlacementIds)
    ? rec.removedPlacementIds.filter((id): id is string => typeof id === 'string' && id.trim().length > 0)
    : undefined
  const unlockedDistricts = Array.isArray(rec.unlockedDistricts)
    ? rec.unlockedDistricts.filter((d): d is string => typeof d === 'string' && /^chunk_\d+_\d+$/.test(d))
    : undefined

  let op = normalizeDeltaOp(rec.op ?? rec.action ?? rec.kind)
  if (!rec.op && !rec.action && !rec.kind) {
    if (addedPlacements && addedPlacements.length > 0) op = 'place'
    else if (updatedPlacements && updatedPlacements.length > 0) op = 'move'
    else if (removedPlacementIds && removedPlacementIds.length > 0) op = 'remove'
    else if (Array.isArray(rec.addedRoads) || Array.isArray(rec.removedRoads)) op = 'road'
    else if (unlockedDistricts && unlockedDistricts.length > 0) op = 'unlock_district'
  }

  const placement = sanitizePublicPlacement(rec.placement ?? rec.building) ?? addedPlacements?.[0] ?? updatedPlacements?.[0]
  const rawRoadsAdd = Array.isArray(rec.roadsAdd) ? rec.roadsAdd : Array.isArray(rec.addedRoads) ? rec.addedRoads : undefined
  const roadsAdd = rawRoadsAdd
    ? rawRoadsAdd.map(sanitizeRoadCell).filter((r): r is RoadCell => Boolean(r))
    : undefined
  const roads = Array.isArray(rec.roads)
    ? rec.roads.map(sanitizeRoadCell).filter((r): r is RoadCell => Boolean(r))
    : undefined
  const rawRoadsRemove = Array.isArray(rec.roadsRemove) ? rec.roadsRemove : Array.isArray(rec.removedRoads) ? rec.removedRoads : undefined
  const roadsRemove = rawRoadsRemove
    ? rawRoadsRemove
        .map((r) => {
          if (!r || typeof r !== 'object') return null
          const rr = r as Record<string, unknown>
          const x = Math.floor(Number(rr.x))
          const z = Math.floor(Number(rr.z))
          return Number.isFinite(x) && Number.isFinite(z) ? { x, z } : null
        })
        .filter((r): r is { x: number; z: number } => Boolean(r))
    : undefined

  const rawLevel = rec.level ?? rec.cityLevel

  return {
    type: 'city.delta',
    cityId: typeof rec.cityId === 'string' ? rec.cityId : undefined,
    version: typeof rec.version === 'number' && Number.isFinite(rec.version) ? Math.max(0, Math.floor(rec.version)) : 0,
    op,
    placement,
    buildingId: typeof rec.buildingId === 'string' ? rec.buildingId : placement?.id ?? removedPlacementIds?.[0],
    modelId: typeof rec.modelId === 'string' ? rec.modelId : placement?.modelId,
    x: typeof rec.x === 'number' ? Math.floor(rec.x) : placement?.x,
    z: typeof rec.z === 'number' ? Math.floor(rec.z) : placement?.z,
    rot: rec.rot !== undefined ? clampRotation(rec.rot) : placement?.rot,
    slot:
      rec.slot !== undefined && rec.slot !== null && Number.isFinite(Number(rec.slot)) && Math.floor(Number(rec.slot)) >= 0 && Math.floor(Number(rec.slot)) <= 3
        ? (Math.floor(Number(rec.slot)) as PropSlot)
        : placement?.slot,
    tier: typeof rec.tier === 'number' ? Math.max(1, Math.min(3, Math.floor(rec.tier))) : placement?.tier,
    roadsAdd,
    roadsRemove,
    roads,
    districtId: typeof rec.districtId === 'string' ? rec.districtId.trim() : unlockedDistricts?.[0],
    unlockedDistricts,
    addedPlacements,
    updatedPlacements,
    removedPlacementIds,
    level: typeof rawLevel === 'number' && rawLevel > 0 ? Math.max(1, Math.min(99, Math.round(rawLevel))) : undefined,
    livability: typeof rec.livability === 'number' && rec.livability > 0 ? Math.max(0, Math.min(100, Math.round(rec.livability))) : undefined,
    cityName: typeof rec.cityName === 'string' ? sanitizePostcardCityName(rec.cityName, [], 'Roami City') : undefined,
    visitorCount: typeof rec.visitorCount === 'number' ? Math.max(0, Math.floor(rec.visitorCount)) : undefined,
    ts: typeof rec.ts === 'number' && Number.isFinite(rec.ts) ? rec.ts : Date.now(),
  }
}

/**
 * Pure immutable merge of a real-time city.delta onto the visitor's PublicCitySnapshot.
 * Supports both backend batch diff payloads and legacy single-op delta events.
 */
export function applyCityDelta(snapshot: PublicCitySnapshot, delta: CityDeltaEvent): PublicCitySnapshot {
  const nextVersion = delta.version > snapshot.version ? delta.version : snapshot.version + 1
  const nextUpdatedAt = delta.ts || Date.now()

  const hasBatchFields = Boolean(
    (delta.addedPlacements && delta.addedPlacements.length > 0) ||
    (delta.updatedPlacements && delta.updatedPlacements.length > 0) ||
    (delta.removedPlacementIds && delta.removedPlacementIds.length > 0) ||
    (delta.unlockedDistricts && delta.unlockedDistricts.length > 0) ||
    (delta.roadsAdd && delta.roadsAdd.length > 0 && !delta.roads) ||
    (delta.roadsRemove && delta.roadsRemove.length > 0),
  )

  if (hasBatchFields) {
    let placements = snapshot.placements.slice()
    if (delta.removedPlacementIds && delta.removedPlacementIds.length > 0) {
      const removed = new Set(delta.removedPlacementIds)
      placements = placements.filter((item) => !removed.has(item.id))
    }
    if (delta.updatedPlacements && delta.updatedPlacements.length > 0) {
      const byId = new Map(delta.updatedPlacements.map((p) => [p.id, p]))
      placements = placements.map((item) => byId.get(item.id) ?? item)
    }
    if (delta.addedPlacements && delta.addedPlacements.length > 0) {
      const addIds = new Set(delta.addedPlacements.map((p) => p.id))
      placements = [...placements.filter((item) => !addIds.has(item.id)), ...delta.addedPlacements]
    }

    let roads = snapshot.roads
    if ((delta.roadsRemove && delta.roadsRemove.length > 0) || (delta.roadsAdd && delta.roadsAdd.length > 0)) {
      const roadMap = new Map<string, RoadCell>()
      for (const r of snapshot.roads) roadMap.set(`${r.x},${r.z}`, r)
      for (const rem of delta.roadsRemove ?? []) roadMap.delete(`${rem.x},${rem.z}`)
      for (const add of delta.roadsAdd ?? []) roadMap.set(`${add.x},${add.z}`, add)
      roads = Array.from(roadMap.values())
    }

    let unlockedDistricts = snapshot.unlockedDistricts
    if (delta.unlockedDistricts && delta.unlockedDistricts.length > 0) {
      const merged = new Set(snapshot.unlockedDistricts)
      for (const d of delta.unlockedDistricts) merged.add(d)
      unlockedDistricts = Array.from(merged)
    }

    return {
      ...snapshot,
      version: nextVersion,
      updatedAt: nextUpdatedAt,
      level: delta.level ?? snapshot.level,
      livability: delta.livability ?? snapshot.livability,
      cityName: delta.cityName ?? snapshot.cityName,
      visitorCount: delta.visitorCount ?? snapshot.visitorCount,
      placements,
      roads,
      unlockedDistricts,
    }
  }

  switch (delta.op) {
    case 'place': {
      const p = delta.placement
      if (!p) return { ...snapshot, version: nextVersion, updatedAt: nextUpdatedAt }
      const filtered = snapshot.placements.filter((item) => item.id !== p.id)
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        placements: [...filtered, p],
      }
    }
    case 'move': {
      const targetId = delta.buildingId || delta.placement?.id
      if (!targetId) return { ...snapshot, version: nextVersion, updatedAt: nextUpdatedAt }
      const exists = snapshot.placements.some((item) => item.id === targetId)
      if (!exists && delta.placement) {
        return {
          ...snapshot,
          version: nextVersion,
          updatedAt: nextUpdatedAt,
          placements: [...snapshot.placements, delta.placement],
        }
      }
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        placements: snapshot.placements.map((item) => {
          if (item.id !== targetId) return item
          return {
            ...item,
            x: delta.x ?? delta.placement?.x ?? item.x,
            z: delta.z ?? delta.placement?.z ?? item.z,
            rot: delta.rot ?? delta.placement?.rot ?? item.rot,
            slot: delta.slot ?? delta.placement?.slot ?? item.slot,
          }
        }),
      }
    }
    case 'upgrade': {
      const targetId = delta.buildingId || delta.placement?.id
      if (!targetId) return { ...snapshot, version: nextVersion, updatedAt: nextUpdatedAt }
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        placements: snapshot.placements.map((item) => {
          if (item.id !== targetId) return item
          return {
            ...item,
            tier: delta.tier ?? delta.placement?.tier ?? Math.min(3, item.tier + 1),
          }
        }),
      }
    }
    case 'remove': {
      const targetId = delta.buildingId || delta.placement?.id
      if (!targetId) return { ...snapshot, version: nextVersion, updatedAt: nextUpdatedAt }
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        placements: snapshot.placements.filter((item) => item.id !== targetId),
      }
    }
    case 'road': {
      if (delta.roads && !delta.roadsAdd && !delta.roadsRemove) {
        return {
          ...snapshot,
          version: nextVersion,
          updatedAt: nextUpdatedAt,
          roads: delta.roads,
        }
      }
      const roadMap = new Map<string, RoadCell>()
      for (const cell of snapshot.roads) {
        roadMap.set(`${cell.x},${cell.z}`, cell)
      }
      for (const rem of delta.roadsRemove ?? []) {
        roadMap.delete(`${rem.x},${rem.z}`)
      }
      for (const add of delta.roadsAdd ?? []) {
        roadMap.set(`${add.x},${add.z}`, add)
      }
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        roads: Array.from(roadMap.values()),
      }
    }
    case 'unlock_district': {
      const distId = delta.districtId
      if (!distId || !/^chunk_\d+_\d+$/.test(distId) || snapshot.unlockedDistricts.includes(distId)) {
        return { ...snapshot, version: nextVersion, updatedAt: nextUpdatedAt }
      }
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        unlockedDistricts: [...snapshot.unlockedDistricts, distId],
      }
    }
    case 'meta':
    default: {
      return {
        ...snapshot,
        version: nextVersion,
        updatedAt: nextUpdatedAt,
        level: delta.level ?? snapshot.level,
        livability: delta.livability ?? snapshot.livability,
        cityName: delta.cityName ?? snapshot.cityName,
        visitorCount: delta.visitorCount ?? snapshot.visitorCount,
      }
    }
  }
}

/**
 * Recursively inspects any payload to confirm zero forbidden private host keys are present.
 */
export function findPrivateFields(value: unknown, prefix = ''): string[] {
  const hits: string[] = []
  if (!value || typeof value !== 'object') return hits
  if (Array.isArray(value)) {
    value.forEach((item, idx) => {
      hits.push(...findPrivateFields(item, `${prefix}[${idx}]`))
    })
    return hits
  }
  for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
    const path = prefix ? `${prefix}.${k}` : k
    if (FORBIDDEN_FIELD_SET.has(k)) {
      hits.push(path)
    }
    if (v && typeof v === 'object') {
      hits.push(...findPrivateFields(v, path))
    }
  }
  return hits
}

export function hasPrivateFields(value: unknown): boolean {
  return findPrivateFields(value).length > 0
}

/**
 * Projects a sanitized PublicCitySnapshot into a read-only TownState for TownSceneController & TownMinimap.
 */
export function toReadonlyTownState(snapshot: PublicCitySnapshot): TownState {
  const placements: BuildingInstance[] = snapshot.placements.map((p) => ({
    id: p.id,
    x: p.x,
    z: p.z,
    w: p.w,
    h: p.h,
    modelId: p.modelId,
    tier: p.tier,
    rot: p.rot,
    ...(p.slot !== undefined ? { slot: p.slot } : {}),
    investedCredits: 0,
    builtAt: 0,
  }))

  return {
    schemaVersion: 1,
    version: snapshot.version,
    seed: snapshot.seed,
    mapSize: snapshot.mapSize ?? WORLD_SIZE,
    chunkSize: snapshot.chunkSize ?? CHUNK_SIZE,
    baselineDay: '',
    cityLevel: snapshot.level,
    cityXp: 0,
    unlockedDistricts: snapshot.unlockedDistricts,
    balance: { credits: 0, compute: 0, reputation: 0 },
    settledDays: {},
    roads: snapshot.roads,
    placements,
    inventory: [],
    canUndo: false,
    updatedAt: snapshot.updatedAt ?? 0,
  }
}
