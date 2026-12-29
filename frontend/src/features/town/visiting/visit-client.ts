import { api } from '../../../api'
import { nodeWs } from '../../../components/cluster/node-url'
import {
  applyCityDelta,
  normalizeCityDelta,
  normalizeVisitingConfig,
  sanitizePublicCitySummary,
  sanitizePublicSnapshot,
  type CityDeltaEvent,
  type PublicCitySnapshot,
  type PublicCitySummary,
  type VisitConnectionState,
  type VisitInboundMessage,
  type VisitingConfig,
  type VisitOutboundMessage,
  type VisitPresenceEvent,
  type VisitReactEvent,
  type VisitReactKind,
} from './protocol'

export interface WebSocketLike {
  readonly readyState: number
  send(data: string): void
  close(code?: number, reason?: string): void
  addEventListener(type: string, listener: (ev: any) => void): void
  removeEventListener(type: string, listener: (ev: any) => void): void
}

export type WebSocketFactory = (url: string) => WebSocketLike

export interface TownVisitClientCallbacks {
  onStateChange?: (state: VisitConnectionState, detail?: { code?: string; reason?: string; attempt?: number }) => void
  onSnapshot?: (snapshot: PublicCitySnapshot) => void
  onDelta?: (delta: CityDeltaEvent, nextSnapshot: PublicCitySnapshot) => void
  onReact?: (event: VisitReactEvent) => void
  onPresence?: (event: VisitPresenceEvent) => void
  onHostOffline?: (reason?: string) => void
  onError?: (code: string, message?: string) => void
}

export interface TownVisitClientOptions {
  cityId: string
  invite?: string
  relayBaseUrl?: string
  callbacks?: TownVisitClientCallbacks
  wsFactory?: WebSocketFactory
  reconnectBaseMs?: number
  reconnectMaxMs?: number
  maxReconnectAttempts?: number
  reactCooldownMs?: number
}

const WS_OPEN = 1
const FATAL_CLOSE_CODES = new Set([4001, 4003, 4004, 4010, 4029])

function unwrapData<T>(res: unknown): T {
  if (res && typeof res === 'object' && 'data' in res) {
    return (res as { data: T }).data
  }
  return res as T
}

/**
 * Builds the visitor WebSocket URL for `/api/city-relay/visit/:cityId?invite=...`.
 * Supports both same-origin host relay (`nodeWs`) and an explicit custom relay origin.
 */
export function buildVisitWsUrl(
  cityId: string,
  opts?: { invite?: string; relayBaseUrl?: string },
): string {
  const safeId = encodeURIComponent(cityId.trim())
  const invite = opts?.invite?.trim()
  const query = invite ? `?inviteCode=${encodeURIComponent(invite)}` : ''
  const custom = opts?.relayBaseUrl?.trim()

  if (custom) {
    const normalized = custom.replace(/\/+$/, '')
    const wsBase = normalized
      .replace(/^https:\/\//i, 'wss://')
      .replace(/^http:\/\//i, 'ws://')
    if (wsBase.endsWith('/api/city-relay')) {
      return `${wsBase}/visit/${safeId}${query}`
    }
    if (wsBase.endsWith('/city-relay')) {
      return `${wsBase}/visit/${safeId}${query}`
    }
    return `${wsBase}/api/city-relay/visit/${safeId}${query}`
  }

  return `${nodeWs(`/city-relay/visit/${safeId}`)}${query}`
}

function buildPlazaHttpUrl(relayBaseUrl: string): string {
  const normalized = relayBaseUrl.trim().replace(/\/+$/, '')
  const httpBase = normalized
    .replace(/^wss:\/\//i, 'https://')
    .replace(/^ws:\/\//i, 'http://')
  if (httpBase.endsWith('/api/city-relay') || httpBase.endsWith('/city-relay')) {
    return `${httpBase}/cities`
  }
  return `${httpBase}/api/city-relay/cities`
}

export function generateInviteCode(length = 8): string {
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789'
  const bytes = new Uint8Array(length)
  if (typeof globalThis.crypto !== 'undefined' && typeof globalThis.crypto.getRandomValues === 'function') {
    globalThis.crypto.getRandomValues(bytes)
  } else {
    for (let i = 0; i < length; i++) {
      bytes[i] = Math.floor(Math.random() * 256)
    }
  }
  let out = ''
  for (let i = 0; i < length; i++) {
    out += alphabet[bytes[i] % alphabet.length]
  }
  return out
}

export async function fetchVisitingConfig(signal?: AbortSignal): Promise<VisitingConfig> {
  const res = await api('GET', '/town/visiting', undefined, signal ? { signal } : undefined)
  return normalizeVisitingConfig(unwrapData(res))
}

export async function saveVisitingConfig(
  config: Pick<VisitingConfig, 'mode' | 'cityName' | 'handle' | 'relayUrl' | 'inviteCode' | 'maxVisitors'> & {
    version?: number
  },
  signal?: AbortSignal,
): Promise<VisitingConfig> {
  const payload: Record<string, unknown> = {
    mode: config.mode,
    cityName: config.cityName.trim() || 'Roami City',
    handle: config.handle.trim() || 'mayor',
    relayUrl: config.relayUrl.trim(),
    inviteCode: config.inviteCode.trim(),
    maxVisitors: Math.max(1, Math.min(100, Math.round(config.maxVisitors || 20))),
  }
  if (typeof config.version === 'number' && Number.isFinite(config.version)) {
    payload.version = Math.floor(config.version)
  }
  const res = await api('PUT', '/town/visiting', payload, signal ? { signal } : undefined)
  return normalizeVisitingConfig(unwrapData(res))
}

export async function fetchPublicCities(opts?: {
  relayBaseUrl?: string
  signal?: AbortSignal
}): Promise<PublicCitySummary[]> {
  let raw: unknown
  if (opts?.relayBaseUrl?.trim()) {
    const resp = await fetch(buildPlazaHttpUrl(opts.relayBaseUrl), {
      method: 'GET',
      cache: 'no-store',
      signal: opts.signal,
    })
    if (!resp.ok) {
      throw new Error(`HTTP ${resp.status}`)
    }
    raw = await resp.json()
  } else {
    raw = await api('GET', '/city-relay/cities', undefined, opts?.signal ? { signal: opts.signal } : undefined)
  }

  const payload = unwrapData<{ cities?: unknown[] } | unknown[]>(raw)
  const list = Array.isArray(payload)
    ? payload
    : Array.isArray((payload as { cities?: unknown[] })?.cities)
      ? (payload as { cities: unknown[] }).cities
      : []

  const out: PublicCitySummary[] = []
  for (const item of list) {
    const summary = sanitizePublicCitySummary(item)
    if (summary) out.push(summary)
  }
  return out
}

/**
 * Read-only visitor WebSocket client for Roami City Phase 7.
 * Connects to `/api/city-relay/visit/:cityId?invite=...`, maintains sanitized PublicCitySnapshot
 * + real-time city.delta merges, supports throttled `visit.react` reactions, exponential-backoff
 * reconnection, and full resource cleanup on `close()`.
 */
export class TownVisitClient {
  private readonly cityId: string
  private readonly invite?: string
  private readonly relayBaseUrl?: string
  private readonly callbacks: TownVisitClientCallbacks
  private readonly wsFactory: WebSocketFactory
  private readonly reconnectBaseMs: number
  private readonly reconnectMaxMs: number
  private readonly maxReconnectAttempts: number
  private readonly reactCooldownMs: number

  private ws: WebSocketLike | null = null
  private state: VisitConnectionState = 'idle'
  private snapshot: PublicCitySnapshot | null = null
  private closedExplicitly = false
  private reconnectAttempt = 0
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private lastReactAt = 0

  private boundOnOpen: (() => void) | null = null
  private boundOnMessage: ((ev: { data?: unknown }) => void) | null = null
  private boundOnError: (() => void) | null = null
  private boundOnClose: ((ev: { code?: number; reason?: string }) => void) | null = null

  constructor(options: TownVisitClientOptions) {
    this.cityId = options.cityId.trim()
    this.invite = options.invite?.trim() || undefined
    this.relayBaseUrl = options.relayBaseUrl?.trim() || undefined
    this.callbacks = options.callbacks ?? {}
    this.wsFactory = options.wsFactory ?? ((url) => new WebSocket(url))
    this.reconnectBaseMs = Math.max(100, options.reconnectBaseMs ?? 1000)
    this.reconnectMaxMs = Math.max(this.reconnectBaseMs, options.reconnectMaxMs ?? 30_000)
    this.maxReconnectAttempts = Math.max(0, options.maxReconnectAttempts ?? 8)
    this.reactCooldownMs = Math.max(0, options.reactCooldownMs ?? 1500)
  }

  public getState(): VisitConnectionState {
    return this.state
  }

  public getSnapshot(): PublicCitySnapshot | null {
    return this.snapshot
  }

  public getUrl(): string {
    return buildVisitWsUrl(this.cityId, {
      invite: this.invite,
      relayBaseUrl: this.relayBaseUrl,
    })
  }

  public connect(): void {
    this.closedExplicitly = false
    this.clearReconnectTimer()
    this.detachSocket(false)
    this.openSocket(false)
  }

  public reconnectNow(): void {
    this.reconnectAttempt = 0
    this.connect()
  }

  /**
   * Sends a lightweight ephemeral visitor reaction (`visit.react`).
   * Rate-limited client-side; returns false if disconnected or cooling down.
   */
  public sendReact(kind: VisitReactKind): boolean {
    if (!this.ws || this.ws.readyState !== WS_OPEN || this.closedExplicitly) {
      return false
    }
    const now = Date.now()
    if (this.reactCooldownMs > 0 && now - this.lastReactAt < this.reactCooldownMs) {
      return false
    }
    this.lastReactAt = now
    const payload: VisitOutboundMessage = {
      type: 'visit.react',
      cityId: this.cityId,
      kind,
      ts: now,
    }
    return this.sendMessage(payload)
  }

  public close(): void {
    if (this.closedExplicitly && this.state === 'closed') return
    this.closedExplicitly = true
    this.clearReconnectTimer()
    this.detachSocket(true)
    this.setState('closed')
  }

  private openSocket(isReconnect: boolean): void {
    if (this.closedExplicitly) return
    if (!this.cityId) {
      this.setState('error', { code: 'INVALID_CITY_ID' })
      this.callbacks.onError?.('INVALID_CITY_ID')
      return
    }

    this.setState(isReconnect ? 'reconnecting' : 'connecting', {
      attempt: this.reconnectAttempt,
    })

    let socket: WebSocketLike
    try {
      socket = this.wsFactory(this.getUrl())
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      this.setState('error', { code: 'WS_INIT_FAILED', reason: msg })
      this.callbacks.onError?.('WS_INIT_FAILED', msg)
      this.scheduleReconnect()
      return
    }

    this.ws = socket

    this.boundOnOpen = () => {
      if (this.ws !== socket || this.closedExplicitly) return
      this.reconnectAttempt = 0
      this.setState('connected')
      this.sendMessage({
        type: 'visit.join',
        cityId: this.cityId,
        ...(this.invite ? { inviteCode: this.invite } : {}),
      })
    }

    this.boundOnMessage = (ev: { data?: unknown }) => {
      if (this.ws !== socket || this.closedExplicitly) return
      this.handleRawMessage(ev.data)
    }

    this.boundOnError = () => {
      if (this.ws !== socket || this.closedExplicitly) return
      this.callbacks.onError?.('WS_ERROR')
    }

    this.boundOnClose = (ev: { code?: number; reason?: string }) => {
      if (this.ws !== socket) return
      this.detachSocket(false)
      if (this.closedExplicitly) {
        this.setState('closed')
        return
      }
      const code = typeof ev?.code === 'number' ? ev.code : 1006
      const reason = typeof ev?.reason === 'string' ? ev.reason : undefined

      if (FATAL_CLOSE_CODES.has(code)) {
        const errCode = this.mapFatalCloseCode(code)
        this.setState('error', { code: errCode, reason })
        this.callbacks.onError?.(errCode, reason)
        if (code === 4004) {
          this.callbacks.onHostOffline?.(reason)
        }
        return
      }

      this.scheduleReconnect(reason)
    }

    socket.addEventListener('open', this.boundOnOpen)
    socket.addEventListener('message', this.boundOnMessage)
    socket.addEventListener('error', this.boundOnError)
    socket.addEventListener('close', this.boundOnClose)
  }

  private mapFatalCloseCode(code: number): string {
    switch (code) {
      case 4001:
      case 4003:
        return 'INVITE_REJECTED'
      case 4004:
        return 'CITY_OFFLINE'
      case 4029:
        return 'CITY_FULL'
      default:
        return 'VISIT_REJECTED'
    }
  }

  private handleRawMessage(raw: unknown): void {
    if (typeof raw !== 'string') return
    let msg: VisitInboundMessage
    try {
      msg = JSON.parse(raw) as VisitInboundMessage
    } catch {
      return
    }
    if (!msg || typeof msg !== 'object' || typeof msg.type !== 'string') return

    switch (msg.type) {
      case 'city.snapshot': {
        const rawBody = msg.data ?? msg.snapshot ?? msg.payload ?? msg
        const bodyWithMeta =
          rawBody && typeof rawBody === 'object' && typeof msg.version === 'number'
            ? { ...(rawBody as Record<string, unknown>), version: (rawBody as Record<string, unknown>).version ?? msg.version }
            : rawBody
        const sanitized = sanitizePublicSnapshot(bodyWithMeta, this.cityId)
        this.snapshot = sanitized
        this.callbacks.onSnapshot?.(sanitized)
        return
      }
      case 'city.delta': {
        const body = msg.data ?? msg.delta ?? msg.payload ?? msg
        const delta = normalizeCityDelta(body)
        if (!delta) return
        const base = this.snapshot ?? sanitizePublicSnapshot({ cityId: this.cityId }, this.cityId)
        const next = applyCityDelta(base, delta)
        this.snapshot = next
        this.callbacks.onDelta?.(delta, next)
        return
      }
      case 'visit.react': {
        const body = (msg.data && typeof msg.data === 'object' ? msg.data : msg) as Record<string, unknown>
        const rawKind = body.kind === 'clap' || body.kind === 'like' ? 'applause' : body.kind
        if (rawKind !== 'applause' && rawKind !== 'sparkle' && rawKind !== 'heart' && rawKind !== 'firework') return
        this.callbacks.onReact?.({
          type: 'visit.react',
          cityId: this.cityId,
          kind: rawKind,
          from: typeof body.from === 'string' ? body.from : undefined,
          count: typeof body.count === 'number' ? body.count : undefined,
          ts: typeof body.ts === 'number' ? body.ts : Date.now(),
        })
        return
      }
      case 'visit.presence':
      case 'relay.joined':
      case 'relay.visitor_count': {
        const body = ('data' in msg && msg.data && typeof msg.data === 'object' ? msg.data : msg) as Record<string, unknown>
        const visitorCount = Math.max(0, Math.floor(Number(body.visitorCount) || 0))
        const maxVisitors = typeof body.maxVisitors === 'number' ? Math.max(1, Math.floor(body.maxVisitors)) : undefined
        if (this.snapshot) {
          this.snapshot = { ...this.snapshot, visitorCount }
          this.callbacks.onSnapshot?.(this.snapshot)
        }
        this.callbacks.onPresence?.({
          type: 'visit.presence',
          cityId: this.cityId,
          visitorCount,
          maxVisitors,
        })
        return
      }
      case 'host.offline':
      case 'relay.city_offline': {
        this.closedExplicitly = true
        this.clearReconnectTimer()
        this.detachSocket(true)
        this.setState('error', { code: 'CITY_OFFLINE', reason: msg.reason })
        this.callbacks.onHostOffline?.(msg.reason)
        return
      }
      case 'visit.error':
      case 'relay.error': {
        const code = msg.code || 'VISIT_ERROR'
        const detail = msg.message || ('error' in msg ? msg.error : undefined)
        this.callbacks.onError?.(code, detail)
        if (
          code === 'INVITE_REJECTED' ||
          code === 'INVALID_INVITE_CODE' ||
          code === 'CITY_OFFLINE' ||
          code === 'CITY_FULL' ||
          code === 'FORBIDDEN'
        ) {
          this.closedExplicitly = true
          this.clearReconnectTimer()
          this.detachSocket(true)
          this.setState('error', { code, reason: detail })
          if (code === 'CITY_OFFLINE') {
            this.callbacks.onHostOffline?.(detail)
          }
        }
        return
      }
      default:
        // Strictly ignore unknown message types (zero-trust read-only channel).
        return
    }
  }

  private sendMessage(payload: VisitOutboundMessage): boolean {
    if (!this.ws || this.ws.readyState !== WS_OPEN) return false
    try {
      this.ws.send(JSON.stringify(payload))
      return true
    } catch {
      return false
    }
  }

  private scheduleReconnect(reason?: string): void {
    if (this.closedExplicitly) return
    if (this.reconnectAttempt >= this.maxReconnectAttempts) {
      this.setState('error', { code: 'RECONNECT_EXHAUSTED', reason })
      this.callbacks.onError?.('RECONNECT_EXHAUSTED', reason)
      return
    }
    const delay = Math.min(
      this.reconnectMaxMs,
      this.reconnectBaseMs * Math.pow(2, this.reconnectAttempt),
    )
    this.reconnectAttempt += 1
    this.setState('reconnecting', { attempt: this.reconnectAttempt, reason })
    this.clearReconnectTimer()
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      if (!this.closedExplicitly) {
        this.openSocket(true)
      }
    }, delay)
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
  }

  private detachSocket(sendClose: boolean): void {
    const socket = this.ws
    if (!socket) return
    this.ws = null
    if (this.boundOnOpen) socket.removeEventListener('open', this.boundOnOpen)
    if (this.boundOnMessage) socket.removeEventListener('message', this.boundOnMessage)
    if (this.boundOnError) socket.removeEventListener('error', this.boundOnError)
    if (this.boundOnClose) socket.removeEventListener('close', this.boundOnClose)
    this.boundOnOpen = null
    this.boundOnMessage = null
    this.boundOnError = null
    this.boundOnClose = null
    if (sendClose) {
      try {
        socket.close(1000, 'visitor_closed')
      } catch {
        // Ignore already-closed sockets.
      }
    }
  }

  private setState(
    next: VisitConnectionState,
    detail?: { code?: string; reason?: string; attempt?: number },
  ): void {
    this.state = next
    this.callbacks.onStateChange?.(next, detail)
  }
}
