import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { STARTER_CHUNK_X, STARTER_CHUNK_Z, type TownState } from '../types'
import {
  extractWorldSnapshot,
  type ChunkCoord,
  type CityMetrics,
  type HeatmapLayer,
  type MacroTrafficStats,
  type OfflineCatchupReport,
  type SimCommand,
  type SimEvent,
  type SimSpeed,
  type WorldClockState,
} from './sim-protocol'
import { createRealtimeWorldClock, createWorldClock, getLocalRealHour } from './world-clock'

export interface TrafficFrameSnapshot {
  timestampMs: number
  count: number
  stride: 4
  buffer: Float32Array
}

export interface HeatmapSnapshot {
  layer: HeatmapLayer
  size: number
  data: Uint8Array
}

export interface UseTownSimulationOptions {
  state: TownState | null
  enabled?: boolean
  initialSpeed?: SimSpeed
  initialFocusChunk?: ChunkCoord
  /** Called at up to 20Hz with zero-copy Transferable vehicle buffer without triggering React re-renders. */
  onTrafficFrame?: (frame: TrafficFrameSnapshot) => void
  /** Optional custom Worker factory (primarily for unit tests). */
  createWorker?: () => Worker
}

export interface TownSimulationHandle {
  ready: boolean
  clock: WorldClockState | null
  metrics: CityMetrics | null
  macroStats: MacroTrafficStats | null
  stateHash: string | null
  offlineCatchup: OfflineCatchupReport | null
  heatmap: HeatmapSnapshot | null
  error: string | null
  /** Latest 20Hz vehicle buffer ref for direct Three.js interpolation loop reads. */
  trafficFrameRef: React.MutableRefObject<TrafficFrameSnapshot | null>
  setSpeed: (speed: SimSpeed) => void
  setFocusChunk: (cx: number, cz: number) => void
  pause: () => void
  resume: () => void
  requestHeatmap: (layer: HeatmapLayer) => void
}

function defaultWorkerFactory(): Worker {
  return new Worker(new URL('./sim.worker.ts', import.meta.url), { type: 'module' })
}

/**
 * Main-thread React hook for the Roami City Web Worker simulation.
 * - Pauses automatically on `document.visibilityState === 'hidden'`.
 * - Resumes with O(1) closed-form offline catch-up (capped at 48h) when visible again.
 * - Terminates the Worker cleanly on unmount (route leave).
 */
export function useTownSimulation(options: UseTownSimulationOptions): TownSimulationHandle {
  const {
    state,
    enabled = true,
    initialSpeed = 1,
    initialFocusChunk = { cx: STARTER_CHUNK_X, cz: STARTER_CHUNK_Z },
    onTrafficFrame,
    createWorker,
  } = options

  const [ready, setReady] = useState(false)
  const [workerClock, setWorkerClock] = useState<WorldClockState | null>(null)
  const [realtimeMode, setRealtimeMode] = useState(initialSpeed === 1)
  const [realtimeClock, setRealtimeClock] = useState<WorldClockState>(() => createRealtimeWorldClock(new Date()))
  const [localPaused, setLocalPaused] = useState(false)
  const [metrics, setMetrics] = useState<CityMetrics | null>(null)
  const [macroStats, setMacroStats] = useState<MacroTrafficStats | null>(null)
  const [stateHash, setStateHash] = useState<string | null>(null)
  const [offlineCatchup, setOfflineCatchup] = useState<OfflineCatchupReport | null>(null)
  const [heatmap, setHeatmap] = useState<HeatmapSnapshot | null>(null)
  const [error, setError] = useState<string | null>(null)

  const workerRef = useRef<Worker | null>(null)
  const trafficFrameRef = useRef<TrafficFrameSnapshot | null>(null)
  const onTrafficFrameRef = useRef(onTrafficFrame)
  onTrafficFrameRef.current = onTrafficFrame

  const manualPausedRef = useRef(false)
  const pausedByVisibilityRef = useRef(false)
  const realtimeModeRef = useRef(realtimeMode)
  realtimeModeRef.current = realtimeMode
  const workerClockRef = useRef<WorldClockState | null>(workerClock)
  workerClockRef.current = workerClock
  const initialStateRef = useRef(state)
  initialStateRef.current = state
  const createWorkerRef = useRef(createWorker)
  createWorkerRef.current = createWorker

  const post = useCallback((cmd: SimCommand) => {
    workerRef.current?.postMessage(cmd)
  }, [])

  // Keep 1× real-time clock aligned with the browser's local time (1 Hz while visible).
  useEffect(() => {
    if (!enabled || !realtimeMode || localPaused) return
    const syncNow = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
      setRealtimeClock(createRealtimeWorldClock(new Date(), { day: workerClockRef.current?.day ?? 1, paused: false }))
    }
    syncNow()
    const timer = window.setInterval(syncNow, 1000)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') syncNow()
    }
    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibility)
    }
    return () => {
      window.clearInterval(timer)
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibility)
      }
    }
  }, [enabled, realtimeMode, localPaused])

  useEffect(() => {
    if (!enabled) return
    const factory = createWorkerRef.current ?? (typeof Worker !== 'undefined' ? defaultWorkerFactory : null)
    if (!factory) return

    let worker: Worker
    try {
      worker = factory()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
      return
    }
    workerRef.current = worker

    worker.onmessage = (event: MessageEvent<SimEvent>) => {
      const msg = event.data
      switch (msg.type) {
        case 'ready':
          setReady(true)
          workerClockRef.current = msg.clock
          setWorkerClock(msg.clock)
          setError(null)
          break
        case 'tickSummary':
          workerClockRef.current = msg.clock
          setWorkerClock(msg.clock)
          setMetrics(msg.metrics)
          setMacroStats(msg.macroStats)
          setStateHash(msg.stateHash)
          if (msg.offlineCatchup) setOfflineCatchup(msg.offlineCatchup)
          break
        case 'heatmapFrame':
          setHeatmap({ layer: msg.layer, size: msg.size, data: msg.data })
          break
        case 'trafficFrame': {
          const frame: TrafficFrameSnapshot = {
            timestampMs: msg.timestampMs,
            count: msg.count,
            stride: msg.stride,
            buffer: msg.buffer,
          }
          trafficFrameRef.current = frame
          onTrafficFrameRef.current?.(frame)
          break
        }
        case 'error':
          setError(msg.message)
          break
      }
    }

    worker.onerror = (ev) => {
      setError(ev.message || 'Simulation worker error')
    }

    const snap = initialStateRef.current ? extractWorldSnapshot(initialStateRef.current) : undefined
    const initCmd: SimCommand = {
      type: 'init',
      seed: snap?.seed ?? 20261226,
      nowMs: Date.now(),
      focusChunk: initialFocusChunk,
      speed: initialSpeed,
      paused: typeof document !== 'undefined' && document.visibilityState === 'hidden',
      state: snap,
    }
    if (initCmd.paused) {
      pausedByVisibilityRef.current = true
    }
    worker.postMessage(initCmd)

    const onVisibilityChange = () => {
      if (typeof document === 'undefined') return
      if (document.visibilityState === 'hidden') {
        if (!manualPausedRef.current) {
          pausedByVisibilityRef.current = true
          worker.postMessage({ type: 'pause', nowMs: Date.now() } satisfies SimCommand)
        }
      } else if (document.visibilityState === 'visible') {
        if (pausedByVisibilityRef.current && !manualPausedRef.current) {
          pausedByVisibilityRef.current = false
          worker.postMessage({ type: 'resume', nowMs: Date.now(), catchUp: true } satisfies SimCommand)
        }
      }
    }

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', onVisibilityChange)
    }

    return () => {
      if (typeof document !== 'undefined') {
        document.removeEventListener('visibilitychange', onVisibilityChange)
      }
      worker.terminate()
      workerRef.current = null
      trafficFrameRef.current = null
      workerClockRef.current = null
      setReady(false)
      setWorkerClock(null)
      setMetrics(null)
      setMacroStats(null)
      setOfflineCatchup(null)
      setHeatmap(null)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled])

  // Sync updated TownState snapshots to the running Worker
  useEffect(() => {
    if (!enabled || !state || !workerRef.current) return
    post({
      type: 'syncState',
      state: extractWorldSnapshot(state),
      nowMs: Date.now(),
    })
  }, [enabled, state, post])

  const setSpeed = useCallback(
    (speed: SimSpeed) => {
      const now = new Date()
      const nowMs = now.getTime()
      manualPausedRef.current = false
      pausedByVisibilityRef.current = false
      setLocalPaused(false)

      if (speed === 1) {
        const localTod = getLocalRealHour(now) / 24
        realtimeModeRef.current = true
        setRealtimeMode(true)
        setRealtimeClock(createRealtimeWorldClock(now, { day: workerClockRef.current?.day ?? 1, paused: false }))
        post({ type: 'setSpeed', speed: 1, nowMs, timeOfDay: localTod })
        return
      }

      const wasRealtime = realtimeModeRef.current
      realtimeModeRef.current = false
      setRealtimeMode(false)

      if (wasRealtime) {
        const localTod = getLocalRealHour(now) / 24
        const seeded: WorldClockState = {
          ...createWorldClock({
            nowMs,
            day: workerClockRef.current?.day ?? 1,
            timeOfDay: localTod,
            speed,
            paused: false,
          }),
          realtime: false,
        }
        workerClockRef.current = seeded
        setWorkerClock(seeded)
        post({ type: 'setSpeed', speed, nowMs, timeOfDay: localTod })
      } else {
        setWorkerClock((prev) => (prev ? { ...prev, speed, paused: false, realtime: false } : prev))
        post({ type: 'setSpeed', speed, nowMs })
      }
    },
    [post],
  )

  const setFocusChunk = useCallback(
    (cx: number, cz: number) => {
      post({ type: 'setFocusChunk', cx, cz })
    },
    [post],
  )

  const pause = useCallback(() => {
    manualPausedRef.current = true
    pausedByVisibilityRef.current = false
    setLocalPaused(true)
    post({ type: 'pause', nowMs: Date.now() })
  }, [post])

  const resume = useCallback(() => {
    const now = new Date()
    manualPausedRef.current = false
    pausedByVisibilityRef.current = false
    setLocalPaused(false)
    if (realtimeModeRef.current) {
      setRealtimeClock(createRealtimeWorldClock(now, { day: workerClockRef.current?.day ?? 1, paused: false }))
    }
    post({ type: 'resume', nowMs: now.getTime(), catchUp: false })
  }, [post])

  const requestHeatmap = useCallback(
    (layer: HeatmapLayer) => {
      if (layer === 'none') {
        setHeatmap(null)
      }
      post({ type: 'requestHeatmap', layer })
    },
    [post],
  )

  const clock = useMemo<WorldClockState | null>(() => {
    if (!enabled) return null
    if (realtimeMode) {
      return {
        ...realtimeClock,
        day: workerClock?.day ?? realtimeClock.day,
        paused: localPaused,
        speed: 1,
        realtime: true,
      }
    }
    if (workerClock) {
      return {
        ...workerClock,
        paused: localPaused || workerClock.paused,
        realtime: false,
      }
    }
    return {
      ...realtimeClock,
      paused: localPaused,
      realtime: false,
    }
  }, [enabled, localPaused, realtimeClock, realtimeMode, workerClock])

  return {
    ready,
    clock,
    metrics,
    macroStats,
    stateHash,
    offlineCatchup,
    heatmap,
    error,
    trafficFrameRef,
    setSpeed,
    setFocusChunk,
    pause,
    resume,
    requestHeatmap,
  }
}
