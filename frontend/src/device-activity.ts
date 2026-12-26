import { useEffect, useState, useSyncExternalStore } from 'react'
import { api } from './api'
import { nodePath } from './components/cluster/node-url'

export type DeviceKind = 'browser' | 'phone'

export interface DeviceHistoryItem {
  sessionId: string
  action: string
  at: number
}

export interface DeviceConflictInfo {
  sessionId: string
  activeAt: number
}

export interface DeviceActivityRecord {
  deviceKind: DeviceKind
  resourceId: string
  resourceName?: string
  alias?: string
  url?: string
  ownerSessionId?: string
  lastSessionId: string
  lastAction?: string
  lastActiveAt: number
  inFlight: boolean
  conflictWith?: DeviceConflictInfo
  history?: DeviceHistoryItem[]
}

export interface SessionDeviceSummary {
  sessionId: string
  lastActiveDevice?: DeviceKind
  activeBrowserTab?: string
  browserActiveAt?: number
  browserInFlight?: boolean
  activePhoneSerial?: string
  phoneAlias?: string
  phoneActiveAt?: number
  phoneInFlight?: boolean
}

export interface DeviceActivitySnapshot {
  records: DeviceActivityRecord[]
  bySession: Record<string, SessionDeviceSummary>
  updatedAt: number
  loaded?: boolean
}

export const DEVICE_LIVE_WINDOW_MS = 60_000
export const DEVICE_INFLIGHT_STALE_MS = 90_000
export const DEVICE_CONFLICT_WINDOW_MS = 30_000
export const DEVICE_AUTO_COLLAPSE_IDLE_MS = 120_000

const EMPTY: DeviceActivitySnapshot = { records: [], bySession: {}, updatedAt: 0, loaded: false }

let current: DeviceActivitySnapshot = EMPTY
let lastPayloadKey = ''
let source: EventSource | null = null
let reconnectTimer: ReturnType<typeof setTimeout> | undefined
let retryCount = 0
let visBound = false
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((fn) => fn())
}

function applySnapshot(next: DeviceActivitySnapshot | null | undefined, rawPayload?: string) {
  if (!next || typeof next !== 'object') return
  const records = Array.isArray(next.records) ? next.records : []
  const bySession = next.bySession && typeof next.bySession === 'object' ? next.bySession : {}
  const updatedAt = Number(next.updatedAt) || 0
  const key = rawPayload ?? JSON.stringify({ records, bySession, updatedAt })
  if (current.loaded && key === lastPayloadKey) return
  lastPayloadKey = key
  current = { records, bySession, updatedAt, loaded: true }
  emit()
}

function closeStream() {
  clearTimeout(reconnectTimer)
  reconnectTimer = undefined
  if (source) {
    source.close()
    source = null
  }
}

function openStream() {
  if (source || listeners.size === 0 || (typeof document !== 'undefined' && document.hidden)) return
  if (typeof EventSource === 'undefined') return
  try {
    const es = new EventSource(nodePath('/api/device-activity/events'))
    source = es
    es.addEventListener('snapshot', (ev) => {
      retryCount = 0
      try {
        const raw = String((ev as MessageEvent).data ?? '')
        applySnapshot(JSON.parse(raw), raw)
      } catch {
        // Ignore malformed frame.
      }
    })
    es.onerror = () => {
      if (source !== es) return
      closeStream()
      if (listeners.size === 0 || (typeof document !== 'undefined' && document.hidden)) return
      const delay = Math.min(1000 * 2 ** retryCount++, 15000)
      reconnectTimer = setTimeout(openStream, delay)
    }
  } catch {
    // Fallback to one-shot snapshot if EventSource fails.
    void refreshDeviceActivitySnapshot()
  }
}

export async function refreshDeviceActivitySnapshot(): Promise<void> {
  try {
    const res = await api('GET', '/device-activity')
    applySnapshot(res?.data)
  } catch {
    // Keep last known snapshot on transient failure.
  }
}

function onVisibilityChange() {
  if (typeof document === 'undefined') return
  if (document.hidden) {
    closeStream()
  } else if (listeners.size > 0) {
    retryCount = 0
    openStream()
  }
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  if (!visBound && typeof document !== 'undefined') {
    visBound = true
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  if (listeners.size === 1) {
    openStream()
  }
  return () => {
    listeners.delete(fn)
    if (listeners.size === 0) {
      closeStream()
    }
  }
}

export function useDeviceActivity(): DeviceActivitySnapshot {
  return useSyncExternalStore(subscribe, () => current, () => EMPTY)
}

export function isDeviceLive(activeAt: number | undefined, inFlight = false, now = Date.now()): boolean {
  if (!activeAt || activeAt <= 0) return false
  const age = now - activeAt
  if (inFlight && age <= DEVICE_INFLIGHT_STALE_MS) return true
  return age <= DEVICE_LIVE_WINDOW_MS
}

export function isConflictActive(conflict: DeviceConflictInfo | undefined, now = Date.now()): boolean {
  if (!conflict || !conflict.activeAt) return false
  return now - conflict.activeAt <= DEVICE_CONFLICT_WINDOW_MS
}

export function formatRelativeActiveAge(
  activeAt: number | undefined,
  t: (key: string, params?: Record<string, string | number>) => string,
  now = Date.now(),
): string {
  if (!activeAt || activeAt <= 0) return ''
  const sec = Math.max(0, Math.floor((now - activeAt) / 1000))
  if (sec < 5) return t('deviceScreen.justNow')
  if (sec < 60) return t('deviceScreen.secondsAgo', { n: sec })
  const min = Math.floor(sec / 60)
  if (min < 60) return t('deviceScreen.minutesAgo', { n: min })
  return t('deviceScreen.hoursAgo', { n: Math.floor(min / 60) })
}

export function useSessionDeviceActivity(sessionId: string | null | undefined) {
  const snap = useDeviceActivity()
  const [tick, setTick] = useState(() => Date.now())

  const summary = sessionId ? snap.bySession[sessionId] : undefined
  const browserRecords = sessionId
    ? snap.records.filter((r) => r.deviceKind === 'browser' && (r.lastSessionId === sessionId || r.ownerSessionId === sessionId))
    : []
  const phoneRecords = sessionId
    ? snap.records.filter((r) => r.deviceKind === 'phone' && (r.lastSessionId === sessionId || r.ownerSessionId === sessionId))
    : []

  const hasAny = browserRecords.length > 0 || phoneRecords.length > 0

  useEffect(() => {
    if (!hasAny) return
    const id = setInterval(() => {
      if (typeof document === 'undefined' || !document.hidden) setTick(Date.now())
    }, 5000)
    return () => clearInterval(id)
  }, [hasAny])

  return {
    now: tick,
    loaded: !!snap.loaded,
    summary,
    browserRecords,
    phoneRecords,
    browserLive: isDeviceLive(summary?.browserActiveAt, !!summary?.browserInFlight, tick),
    phoneLive: isDeviceLive(summary?.phoneActiveAt, !!summary?.phoneInFlight, tick),
  }
}

export function setDeviceActivitySnapshotForTest(snap: DeviceActivitySnapshot) {
  applySnapshot(snap)
}

export function resetDeviceActivityForTest() {
  closeStream()
  lastPayloadKey = ''
  current = EMPTY
  emit()
}
