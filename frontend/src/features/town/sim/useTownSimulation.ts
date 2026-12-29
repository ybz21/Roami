import { useCallback, useEffect, useRef, useState } from 'react'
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
  const [clock, setClock] = useState<WorldClockState | null>(null)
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
  const initialStateRef = useRef(state)
  initialStateRef.current = state
  const createWorkerRef = useRef(createWorker)
  createWorkerRef.current = createWorker

  const post = useCallback((cmd: SimCommand) => {
    workerRef.current?.postMessage(cmd)
  }, [])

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
          setClock(msg.clock)
          setError(null)
          break
        case 'tickSummary':
          setClock(msg.clock)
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
      setReady(false)
      setClock(null)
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
      post({ type: 'setSpeed', speed, nowMs: Date.now() })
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
    post({ type: 'pause', nowMs: Date.now() })
  }, [post])

  const resume = useCallback(() => {
    manualPausedRef.current = false
    pausedByVisibilityRef.current = false
    post({ type: 'resume', nowMs: Date.now(), catchUp: false })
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
